package caravan.rpc.internal.http;

import java.io.BufferedInputStream;
import java.io.BufferedOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.InetAddress;
import java.net.InetSocketAddress;
import java.net.ProtocolException;
import java.net.Proxy;
import java.net.Socket;
import java.net.SocketTimeoutException;
import java.util.concurrent.ScheduledFuture;
import java.util.concurrent.atomic.AtomicBoolean;
import javax.net.ssl.SSLParameters;
import javax.net.ssl.SSLSocket;

/**
 * One exchange: one connection, one request line, one body, one outcome.
 *
 * <p>Its outcome is decided by one compare-and-set from live to ended, won by the I/O thread
 * (the transfer ended), the timer (the deadline) or {@link #abort()}; only the winner closes the
 * connection for that reason and delivers. The timer does three things and no more: win, close
 * the plain socket underneath (never a TLS socket, whose close may wait for a blocked write), and
 * hand the delivery to a thread of its own. Every blocking step waits no longer than the time
 * left, rounded up, so the I/O thread never decides the deadline early either.
 */
final class Call implements Exchange, Runnable {
  /** The most interim ({@code 1xx}) heads read before the final one. */
  static final int MAX_INTERIM = 8;

  private final HttpTransport transport;
  private final PeerAddress peer;
  private final byte[] requestHead;
  private final byte[] body;
  private final long deadline;
  private final AttemptObserver observer;
  private final OutcomeListener listener;
  private final AtomicBoolean ended = new AtomicBoolean();
  private volatile Stage stage = Stage.QUEUED;
  private volatile Socket socket;
  private volatile ResponseHead responseHead;
  private volatile ScheduledFuture<?> timer;

  Call(HttpTransport transport, PeerAddress peer, byte[] requestHead, Request request, OutcomeListener listener) {
    this.transport = transport;
    this.peer = peer;
    this.requestHead = requestHead;
    this.body = request.body();
    this.deadline = request.deadlineNanos();
    this.observer = request.observer();
    this.listener = listener;
  }

  /** Keeps the deadline's timer task, so the exchange can cancel it when it ends first. */
  void arm(ScheduledFuture<?> task) {
    timer = task;
    if (ended.get()) {
      task.cancel(false);
    }
  }

  boolean isLive() {
    return !ended.get();
  }

  /**
   * Whether the I/O thread may take its next step: the exchange has not ended and its deadline
   * has not been reached. When the deadline has been reached the I/O thread stops and leaves the
   * outcome to the timer, which fires at that time.
   */
  private boolean mayProceed() {
    return !ended.get() && System.nanoTime() - deadline < 0;
  }

  @Override
  public boolean abort() {
    if (!ended.compareAndSet(false, true)) {
      return false;
    }
    Outcome outcome = new Outcome.Aborted(stage);
    closeSocket();
    cancelTimer();
    transport.admission().forget(this);
    deliver(outcome);
    return true;
  }

  /** The deadline, on the timer thread: win, close, hand on. */
  void expire() {
    if (!ended.compareAndSet(false, true)) {
      return;
    }
    Stage at = stage;
    Outcome outcome = new Outcome.Expired(at, at == Stage.BODY ? responseHead : null);
    closeSocket();
    transport.complete(
        () -> {
          transport.admission().forget(this);
          deliver(outcome);
        });
  }

  /** No thread could be had to run the exchange. */
  void notStarted(RuntimeException cause) {
    if (ended.compareAndSet(false, true)) {
      cancelTimer();
      Outcome outcome = new Outcome.NotSent(Stage.QUEUED, new IOException("no thread to run the call", cause));
      transport.complete(() -> deliver(outcome));
    }
  }

  @Override
  public void run() {
    transport.ioStarted();
    Outcome outcome = null;
    boolean decided = false;
    try {
      if (mayProceed()) {
        try {
          outcome = exchange();
        } catch (IOException e) {
          outcome = failure(e);
        } catch (RuntimeException | Error e) {
          outcome = failure(new IOException("unexpected failure in the transport", e));
        }
      }
      decided = outcome != null && ended.compareAndSet(false, true);
      closeSocket();
      if (decided) {
        cancelTimer(); // otherwise the timer is still to decide, or another way already has
      }
    } finally {
      transport.ioEnded();
      transport.admission().release();
    }
    if (decided) {
      deliver(outcome);
    }
  }

  /** The exchange itself; null when it finds that the deadline or an abort has decided. */
  private Outcome exchange() throws IOException {
    Socket s = new Socket(Proxy.NO_PROXY); // direct: the JVM's proxy selector is never asked
    socket = s;
    if (!mayProceed()) {
      return null;
    }
    stage = Stage.LOOKUP;
    InetAddress address = transport.settings().resolver().resolve(peer.host());
    if (!mayProceed()) {
      return null; // the deadline or an abort came during the lookup: no observer, no connection
    }
    InetSocketAddress to = new InetSocketAddress(address, peer.port());
    stage = Stage.CONNECT;
    if (observer != null) {
      try {
        observer.beforeConnect(to);
      } catch (RuntimeException e) {
        throw new IOException("the attempt observer failed", e);
      }
    }
    s.setTcpNoDelay(true);
    s.connect(to, millisLeft());
    Socket io = s;
    if (peer.https()) {
      stage = Stage.TLS;
      io = handshake(s);
    }
    stage = Stage.WRITE;
    IOException writeFailure = null;
    try {
      OutputStream out = new BufferedOutputStream(io.getOutputStream(), 16 * 1024);
      out.write(requestHead);
      out.write(body);
      out.flush();
    } catch (IOException e) {
      if (!isLive()) {
        return null;
      }
      writeFailure = e; // the provider may have answered early and closed: its answer is still read
    }
    stage = Stage.HEAD;
    InputStream in = new BufferedInputStream(new DeadlineInput(io), 8192);
    ResponseHead head;
    try {
      head = finalHead(in);
    } catch (IOException e) {
      if (writeFailure != null) {
        e.addSuppressed(writeFailure);
      }
      throw e;
    }
    responseHead = head;
    stage = Stage.BODY;
    byte[] reply = BodyReader.readResponse(in, head.status(), head.fields(), transport.settings().maxBodyBytes());
    return new Outcome.Reply(head, reply);
  }

  private SSLSocket handshake(Socket s) throws IOException {
    SSLSocket ssl = (SSLSocket) transport.tls().createSocket(s, peer.host(), peer.port(), true);
    SSLParameters parameters = ssl.getSSLParameters();
    parameters.setEndpointIdentificationAlgorithm("HTTPS");
    ssl.setSSLParameters(parameters);
    ssl.setSoTimeout(millisLeft());
    ssl.startHandshake();
    return ssl;
  }

  /** Reads heads until a final one: interim heads are skipped, at most {@link #MAX_INTERIM}. */
  private ResponseHead finalHead(InputStream in) throws IOException {
    int maxHead = transport.settings().maxHeadBytes();
    for (int interim = 0; ; interim++) {
      HeadReader.Head h = HeadReader.read(in, maxHead);
      String line = h.startLine();
      int status = status(line);
      if (status >= 200) {
        return new ResponseHead(status, line.length() > 13 ? line.substring(13) : "", h.fields());
      }
      if (status == 101) {
        throw new ProtocolException("101 Switching Protocols, which was not asked for");
      }
      if (interim + 1 > MAX_INTERIM) {
        throw new ProtocolException("more than " + MAX_INTERIM + " interim responses");
      }
    }
  }

  /** The status of {@code HTTP/1.x SSS[ reason]}, 100 to 999. */
  private static int status(String line) throws ProtocolException {
    boolean shape =
        line.length() >= 12
            && line.startsWith("HTTP/1.")
            && digit(line.charAt(7))
            && line.charAt(8) == ' '
            && (line.length() == 12 || line.charAt(12) == ' ');
    if (!shape || !digit(line.charAt(9)) || !digit(line.charAt(10)) || !digit(line.charAt(11)) || line.charAt(9) == '0') {
      throw new ProtocolException("invalid status line: \"" + (line.length() > 64 ? line.substring(0, 64) + "…" : line) + "\"");
    }
    return (line.charAt(9) - '0') * 100 + (line.charAt(10) - '0') * 10 + (line.charAt(11) - '0');
  }

  private static boolean digit(char c) {
    return c >= '0' && c <= '9';
  }

  /** How the transfer ended when it failed: at the deadline, short, before the write, or after it. */
  private Outcome failure(IOException e) {
    Stage at = stage;
    ResponseHead head = responseHead;
    if (System.nanoTime() - deadline >= 0) {
      return new Outcome.Expired(at, at == Stage.BODY ? head : null);
    }
    if (head != null) {
      return new Outcome.ShortReply(head, e);
    }
    if (!at.requestMayHaveArrived()) {
      return new Outcome.NotSent(at, e);
    }
    return new Outcome.Failed(at, e);
  }

  /** The milliseconds left, rounded up so no step ends before the deadline; none left throws. */
  private int millisLeft() throws SocketTimeoutException {
    long nanos = deadline - System.nanoTime();
    if (nanos <= 0) {
      throw new SocketTimeoutException("deadline reached");
    }
    return (int) Math.min((nanos + 999_999) / 1_000_000, Integer.MAX_VALUE);
  }

  private void closeSocket() {
    Socket s = socket;
    if (s != null) {
      try {
        s.close();
      } catch (IOException e) {
        // closing is all that is asked; a failure to close leaves nothing to do
      }
    }
  }

  private void cancelTimer() {
    ScheduledFuture<?> t = timer;
    if (t != null) {
      t.cancel(false);
    }
  }

  private void deliver(Outcome outcome) {
    try {
      listener.onOutcome(outcome);
    } catch (Throwable t) {
      Thread self = Thread.currentThread();
      self.getUncaughtExceptionHandler().uncaughtException(self, t);
    }
  }

  /** The socket's input, with the read timeout set to the time left before every read. */
  private final class DeadlineInput extends InputStream {
    private final Socket on;
    private final InputStream in;

    DeadlineInput(Socket on) throws IOException {
      this.on = on;
      this.in = on.getInputStream();
    }

    @Override
    public int read() throws IOException {
      byte[] one = new byte[1];
      int n = read(one, 0, 1);
      return n <= 0 ? -1 : one[0] & 0xff;
    }

    @Override
    public int read(byte[] b, int off, int len) throws IOException {
      on.setSoTimeout(millisLeft());
      return in.read(b, off, len);
    }
  }
}
