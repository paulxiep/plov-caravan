package caravan.rpc.internal.http;

import java.io.BufferedInputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.InetAddress;
import java.net.InetSocketAddress;
import java.net.ServerSocket;
import java.net.Socket;
import java.net.SocketTimeoutException;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;

/**
 * A peer that misbehaves on purpose and counts what reaches it: the connections it accepted and
 * the request lines it read, in total and by the call id each request carries ({@code X-Call-Id}).
 * Each connection runs a script of its own on a thread of its own.
 */
final class FaultPeer implements AutoCloseable {
  /** The header that carries a test's call id. */
  static final String CALL_ID = "X-Call-Id";

  /** What one connection does. */
  interface Script {
    void run(Conn c) throws Exception;
  }

  private final ServerSocket server;
  private final Script script;
  private final AtomicInteger accepted = new AtomicInteger();
  private final AtomicInteger requestLines = new AtomicInteger();
  private final Map<Long, AtomicInteger> linesByCall = new ConcurrentHashMap<>();
  private final List<Conn> conns = new CopyOnWriteArrayList<>();

  private FaultPeer(ServerSocket server, Script script) {
    this.server = server;
    this.script = script;
  }

  /** A peer on the IPv4 loopback address. */
  static FaultPeer start(Script script) throws IOException {
    return start(new InetSocketAddress(InetAddress.getByName("127.0.0.1"), 0), script);
  }

  /** A peer on {@code address}, with a large backlog. */
  static FaultPeer start(InetSocketAddress address, Script script) throws IOException {
    ServerSocket s = new ServerSocket();
    s.bind(address, 1024);
    return start(s, script);
  }

  /** A peer with a small receive buffer, so a large request blocks the caller's write. */
  static FaultPeer startSmallBuffer(Script script) throws IOException {
    ServerSocket s = new ServerSocket();
    s.setReceiveBufferSize(4096);
    s.bind(new InetSocketAddress(InetAddress.getByName("127.0.0.1"), 0), 1024);
    return start(s, script);
  }

  /** A peer on a bound server socket of the test's (a TLS one, say). */
  static FaultPeer start(ServerSocket bound, Script script) {
    FaultPeer p = new FaultPeer(bound, script);
    Thread t = new Thread(p::acceptLoop, "fault-peer-accept-" + bound.getLocalPort());
    t.setDaemon(true);
    t.start();
    return p;
  }

  private void acceptLoop() {
    while (!server.isClosed()) {
      Socket s;
      try {
        s = server.accept();
      } catch (IOException e) {
        continue;
      }
      accepted.incrementAndGet();
      Conn c;
      try {
        c = new Conn(s, conns.size());
      } catch (IOException e) {
        closeQuietly(s);
        continue;
      }
      conns.add(c);
      Thread t =
          new Thread(
              () -> {
                try {
                  script.run(c);
                } catch (Exception e) {
                  c.note("script ended: " + e);
                } finally {
                  c.finished.countDown();
                }
              },
              "fault-peer-conn-" + c.index);
      t.setDaemon(true);
      t.start();
    }
  }

  int port() {
    return server.getLocalPort();
  }

  /** {@code http://127.0.0.1:<port>}. */
  URI uri() {
    return uri("http", "127.0.0.1");
  }

  URI uri(String scheme, String host) {
    return URI.create(scheme + "://" + host + ":" + port());
  }

  int accepted() {
    return accepted.get();
  }

  int requestLines() {
    return requestLines.get();
  }

  int lines(long callId) {
    AtomicInteger n = linesByCall.get(callId);
    return n == null ? 0 : n.get();
  }

  List<Conn> conns() {
    return conns;
  }

  /** Connection {@code i}, once it has been accepted. */
  Conn conn(int i) throws InterruptedException {
    long until = System.nanoTime() + TimeUnit.SECONDS.toNanos(5);
    while (conns.size() <= i) {
      if (System.nanoTime() > until) {
        throw new AssertionError("the peer accepted no connection " + i);
      }
      Thread.sleep(2);
    }
    return conns.get(i);
  }

  /** Stops listening: a new connection is refused; open connections stay. */
  void stopListening() {
    closeQuietly(server);
  }

  @Override
  public void close() {
    closeQuietly(server);
    for (Conn c : conns) {
      c.release.countDown();
      closeQuietly(c.socket);
    }
  }

  static void closeQuietly(AutoCloseable c) {
    try {
      c.close();
    } catch (Exception e) {
      // nothing to do: the test is done with it
    }
  }

  /** A request head as the peer read it. */
  record Head(String line, List<HttpField> fields, long callId, int contentLength) {
    String value(String name) {
      List<String> v = HttpField.values(fields, name);
      return v.isEmpty() ? null : v.get(0);
    }
  }

  /** One accepted connection, as its script sees it. */
  final class Conn {
    final Socket socket;
    final int index;
    final InputStream in;
    final OutputStream out;
    final CountDownLatch release = new CountDownLatch(1);
    final CountDownLatch firstByte = new CountDownLatch(1);
    final CountDownLatch finished = new CountDownLatch(1);
    final CountDownLatch ended = new CountDownLatch(1);
    final List<String> notes = new CopyOnWriteArrayList<>();
    volatile long endedAt;
    volatile String endKind = "open";
    volatile long drained;

    Conn(Socket socket, int index) throws IOException {
      this.socket = socket;
      this.index = index;
      socket.setSoTimeout(15_000);
      this.in = new BufferedInputStream(socket.getInputStream());
      this.out = socket.getOutputStream();
    }

    void note(String s) {
      notes.add(s);
    }

    private String line() throws IOException {
      StringBuilder b = new StringBuilder();
      int c;
      while ((c = in.read()) >= 0) {
        firstByte.countDown();
        if (c == '\n') {
          int n = b.length();
          if (n > 0 && b.charAt(n - 1) == '\r') {
            b.setLength(n - 1);
          }
          return b.toString();
        }
        b.append((char) c);
        if (b.length() > 65536) {
          throw new IOException("line too long");
        }
      }
      return null;
    }

    /** Reads a request head; its request line is counted as soon as it is whole. Null at end of stream. */
    Head head() throws IOException {
      String l = line();
      if (l == null) {
        return null;
      }
      requestLines.incrementAndGet();
      List<HttpField> fields = new ArrayList<>();
      long id = -1;
      int length = 0;
      try {
        String f;
        while ((f = line()) != null && !f.isEmpty()) {
          int colon = f.indexOf(':');
          if (colon < 0) {
            continue;
          }
          String name = f.substring(0, colon);
          String value = f.substring(colon + 1).trim();
          fields.add(new HttpField(name, value));
          String lower = name.toLowerCase(Locale.ROOT);
          if (lower.equals("x-call-id")) {
            id = Long.parseLong(value);
          } else if (lower.equals("content-length")) {
            length = Integer.parseInt(value);
          }
        }
      } finally {
        linesByCall.computeIfAbsent(id, k -> new AtomicInteger()).incrementAndGet();
      }
      return new Head(l, fields, id, length);
    }

    /** Reads the body the head declares; false when the stream ends first. */
    boolean body(Head h) throws IOException {
      return in.readNBytes(h.contentLength()).length == h.contentLength();
    }

    /** Reads one whole request. */
    Head request() throws IOException {
      Head h = head();
      if (h != null) {
        body(h);
      }
      return h;
    }

    void send(String text) throws IOException {
      out.write(text.getBytes(StandardCharsets.ISO_8859_1));
      out.flush();
    }

    /** Reads one byte, then waits until the test releases it, then reads to the end and records when that came. */
    void holdAfterFirstByte() throws IOException, InterruptedException {
      int b = in.read();
      firstByte.countDown();
      if (b < 0) {
        ended("eof-before-data");
        return;
      }
      release.await();
      drain(5000);
    }

    /** Waits for the caller's end of stream or reset, for at most {@code ms}, and records when it came. */
    void drain(int ms) {
      byte[] buf = new byte[65536];
      try {
        socket.setSoTimeout(ms);
        int n;
        while ((n = in.read(buf)) >= 0) {
          drained += n;
        }
        ended("eof");
      } catch (SocketTimeoutException e) {
        endKind = "still-open";
        ended.countDown();
      } catch (IOException e) {
        ended("reset");
      }
    }

    private void ended(String kind) {
      endedAt = System.nanoTime();
      endKind = kind;
      ended.countDown();
    }

    /** Waits up to {@code ms} for the end recorded by {@link #drain}; 0 when none came. */
    long awaitEnd(long ms) throws InterruptedException {
      ended.await(ms, TimeUnit.MILLISECONDS);
      return endedAt;
    }

    void close() {
      closeQuietly(socket);
    }

    /** Closes with a reset rather than an orderly end. */
    void reset() {
      try {
        socket.setSoLinger(true, 0);
      } catch (IOException e) {
        // closing below is what matters
      }
      closeQuietly(socket);
    }
  }
}
