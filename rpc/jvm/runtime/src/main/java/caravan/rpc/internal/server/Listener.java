package caravan.rpc.internal.server;

import caravan.rpc.internal.dispatch.Dispatcher;
import java.io.IOException;
import java.net.InetSocketAddress;
import java.net.ServerSocket;
import java.net.Socket;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Objects;
import java.util.Set;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.function.BiConsumer;
import java.util.function.BooleanSupplier;

/**
 * The SDK's own HTTP/1.1 listener for standalone serving ({@code wire/startup-v2.md} §9.1): it
 * binds, answers as starting until {@link #serve()}, then as ready, and drains on {@link #drain()}.
 * It knows nothing of signals, settings or {@code main}.
 *
 * <p><b>Bounds.</b> Each phase of a connection has an absolute deadline ({@link ListenerLimits}),
 * and the connection's timer closes its socket when it passes, so a blocked write ends too. A
 * deadline counts only while it is in force: what ends its phase (the request admitted or refused,
 * the body read, the answer written, the next phase begun) and its expiry are steps under one lock,
 * and the first of them stands. A request is admitted only before its head deadline, also when the
 * timer is late, and an expiry that comes after that changes nothing, however long ago it began.
 *
 * <p><b>Connections and workers.</b> Every accepted connection has a thread of its own that reads
 * its heads (a virtual thread where the JVM has them), so a connection that sends nothing holds no
 * worker. At most {@link ListenerLimits#maxConnections()} connections are open at once: one more
 * makes the listener close the oldest connection that has sent nothing (one that has sent nothing
 * since it was accepted, or since its last answer) to make room, which may still be there for a moment
 * beside the new one; when every open connection has a request in progress the new one is closed
 * unanswered. Workers bound the requests being served, from their admission to the answer written
 * ({@link ListenerLimits#workers()}). A connection idle between requests is closed when a drain
 * begins.
 *
 * <p><b>Admission and drain.</b> A request is admitted when a worker is given to it, which is when
 * its head is whole and a worker is free: a whole head that finds every worker busy waits for one,
 * first come first served, with its head deadline still running, and is not admitted yet. An
 * admitted request is served and answered whatever begins afterwards, except {@link #close()}. One
 * lock covers admission, the deadlines and the beginning of the drain, and in one step under it the
 * drain begins and every whole head still waiting for a worker is refused, so nothing is admitted
 * afterwards. A refused request is answered at once, on its connection's own thread: it takes no
 * worker and needs none free, none of its body is read, health answers {@code 503}, and a call
 * {@code 503} after authentication, on connections that then close. The connection cap alone bounds
 * how many refusals are written at once.
 *
 * <p>When the drain has begun and the last admitted request is answered, the listener stops
 * accepting and closes at once every connection with no request in progress (one that has sent
 * nothing, one idle between requests); one with a request in progress (part of a head, a refusal
 * being written, the discard after one) has {@link ListenerLimits#closeWait()} and is then closed.
 * The drain is over when the listening socket is closed, no connection is left and no connection's
 * thread runs, so it waits for a provider that is still running; the head deadline plays no part in
 * how long it takes.
 *
 * <p><b>Close.</b> {@link #close()} waits for no provider, whatever a provider does with the
 * connection's thread: the end is then when the listening socket and every connection are closed. A
 * close during a drain ends that drain too. What a provider returns later is dropped.
 *
 * <p><b>Ending a connection.</b> Every end (its caller gone, a deadline, a drain, a close, room made
 * at the cap) first changes the state, in one step ({@link #leave}), and closes the socket after
 * that, outside the lock. No socket is written, read or closed under the lock, and no provider, host
 * or ownership code runs under it.
 */
public final class Listener implements Serving, AutoCloseable {
  private static final int BACKLOG = 128;

  private final ListenerLimits limits;
  private final ServerSocket server;
  private final InetSocketAddress address;
  private final Dispatcher serving;
  private final Dispatcher refusing;
  private final BooleanSupplier hostReady;
  private final Dispatcher.Reporter reporter;
  /** What ends the ownership, once it has begun; nothing is accepted before. */
  private final CompletableFuture<Runnable> release = new CompletableFuture<>();
  private final DeadlineTimer timer;
  private final AtomicBoolean released = new AtomicBoolean();
  private final CompletableFuture<Void> closed = new CompletableFuture<>();
  private volatile boolean started;

  private final Object lock = new Object();
  // Guarded by lock.
  private final Set<Connection> connections = new LinkedHashSet<>();
  /** Connections whose head is whole and waits for a worker, first come first served; empty once draining. */
  private final ArrayDeque<Connection> waiting = new ArrayDeque<>();
  private boolean draining;
  /** Closed from code: the end waits for no connection's thread, as one may be in a provider that does not return. */
  private boolean closing;
  /** Nothing more is accepted; set once the drain has no admitted request left, or by a close. */
  private boolean shutdown;
  private boolean acceptEnded;
  private boolean finishing;
  /** Requests admitted and not yet answered: what the drain waits for. */
  private int held;
  /** Connection threads running. */
  private int running;
  /** Workers taken: requests admitted whose worker is not yet released. */
  private int busy;
  /** Sockets accepted so far, for tests. */
  private long accepted;

  private Listener(ServerSocket server, Dispatcher.Options options, ListenerLimits limits, DeadlineTimer timer) {
    this.server = server;
    this.address = (InetSocketAddress) server.getLocalSocketAddress();
    this.limits = limits;
    this.timer = timer;
    this.reporter = options.reporter();
    this.hostReady = options.ready();
    this.serving = dispatcher(options, () -> started && hostReady.getAsBoolean());
    this.refusing = dispatcher(options, () -> false);
  }

  /**
   * Binds {@code address}, takes the ownership and accepts, answering as starting until {@link
   * #serve()}. The ownership is taken last, when nothing in this start can fail any more, and before
   * anything is accepted: a start that fails has owned nothing and leaves nothing open.
   *
   * @param address where to listen (port 0 for any free port)
   * @param options what the dispatcher serves; its {@code ready} is ANDed with the listener's own
   *     state
   * @param limits the listener's bounds
   * @param ownership what is owned while the listener serves: taken here, given back when the
   *     listener is closed
   * @return the listener, bound and accepting
   * @throws IOException when the address cannot be bound
   */
  public static Listener start(InetSocketAddress address, Dispatcher.Options options, ListenerLimits limits, Ownership ownership)
      throws IOException {
    return start(address, options, limits, ownership, DeadlineTimer.JVM);
  }

  /** {@link #start(InetSocketAddress, Dispatcher.Options, ListenerLimits, Ownership)} with the deadlines on {@code timer}. */
  static Listener start(InetSocketAddress address, Dispatcher.Options options, ListenerLimits limits, Ownership ownership, DeadlineTimer timer)
      throws IOException {
    return start(address, options, limits, ownership, timer, ServerThreads::startPlatform);
  }

  /** The same, with {@code threads} to start the accept thread, by its name: another in tests, which make it fail. */
  static Listener start(InetSocketAddress address, Dispatcher.Options options, ListenerLimits limits, Ownership ownership, DeadlineTimer timer,
      BiConsumer<String, Runnable> threads) throws IOException {
    Objects.requireNonNull(address, "address");
    Objects.requireNonNull(options, "options");
    Objects.requireNonNull(limits, "limits");
    Objects.requireNonNull(ownership, "ownership");
    // Refusals of the options come before anything is bound.
    dispatcher(options, () -> false);
    ServerSocket server = new ServerSocket();
    try {
      server.bind(address, BACKLOG);
      Listener listener = new Listener(server, options, limits, timer);
      threads.accept("accept-" + listener.address.getPort(), listener::acceptLoop);
      listener.own(ownership);
      return listener;
    } catch (Throwable e) {
      // Any: the caller's own thread class has a say in making a thread, and can throw what it does not declare.
      closeQuietly(server);
      throw e;
    }
  }

  private static Dispatcher dispatcher(Dispatcher.Options o, BooleanSupplier ready) {
    return new Dispatcher(o.withReady(ready));
  }

  /** Takes the ownership, which lets the accept thread go on. */
  private void own(Ownership ownership) {
    try {
      release.complete(Objects.requireNonNull(ownership.own(), "the ownership's end"));
    } catch (Throwable e) {
      // Its thread has then nothing to accept from.
      closeQuietly(server);
      release.complete(() -> {});
      throw e;
    }
  }

  /**
   * The bound address, with the real port when port 0 was asked for.
   *
   * @return the address
   */
  public InetSocketAddress address() {
    return address;
  }

  /** Ends the starting state: calls are served from now on, unless the drain has begun. */
  public void serve() {
    synchronized (lock) {
      if (!draining) {
        started = true;
      }
    }
  }

  @Override
  public boolean ready() {
    synchronized (lock) {
      if (draining || !started) {
        return false;
      }
    }
    return hostReady.getAsBoolean();
  }

  @Override
  public boolean draining() {
    synchronized (lock) {
      return draining;
    }
  }

  /**
   * Begins the drain (see the class's description).
   *
   * @return a future that completes, on a thread of its own, when the drain is over, or cut short by
   *     {@link #close()}: the same as {@link #closed()}
   */
  @Override
  public CompletableFuture<Void> drain() {
    List<Connection> idle = new ArrayList<>();
    boolean now;
    synchronized (lock) {
      beginDraining();
      for (Connection c : connections) {
        if (c.phase == Connection.Phase.IDLE) {
          leave(c);
          idle.add(c);
        }
      }
      now = held == 0;
    }
    for (Connection c : idle) {
      closeLeft(c, false);
    }
    if (now) {
      shutdown(false);
    }
    return closed();
  }

  /**
   * The end of the listener: its socket closed, no connection left, the ownership given back; and,
   * unless {@link #close()} was called, no connection thread running, so no provider either.
   *
   * @return a future of the caller's own that completes then, on a thread of its own, or is done
   *     already: what one caller attached to its future holds up no other; completing it from outside
   *     changes nothing
   */
  public CompletableFuture<Void> closed() {
    return closed.isDone() ? CompletableFuture.completedFuture(null) : closed.thenRunAsync(() -> {}, this::onItsOwnThread);
  }

  /** Waits, without bound, until {@link #closed()} would be done. An interrupt does not end the wait, and stays. */
  public void awaitClosed() {
    closed.join();
  }

  /**
   * Closes the socket and every connection now, during a drain as well: calls in flight lose their
   * answers, and neither this nor {@link #closed()} waits for their providers.
   */
  @Override
  public void close() {
    shutdown(true);
  }

  // ----- accepting and connection threads -----

  private void acceptLoop() {
    release.join();
    try {
      while (true) {
        Socket socket;
        try {
          socket = server.accept();
        } catch (IOException e) {
          if (server.isClosed()) {
            return;
          }
          report(e);
          pause();
          continue;
        }
        accepted(socket);
      }
    } finally {
      synchronized (lock) {
        acceptEnded = true;
      }
      maybeFinish();
    }
  }

  private static void pause() {
    try {
      Thread.sleep(10);
    } catch (InterruptedException e) {
      Thread.currentThread().interrupt();
    }
  }

  private void accepted(Socket socket) {
    Connection c;
    try {
      socket.setTcpNoDelay(true);
      c = new Connection(socket, lock, timer, this::expire);
      // The head deadline runs from the accept.
      c.arm("head", limits.head());
    } catch (IOException e) {
      closeQuietly(socket);
      return;
    }
    boolean refused;
    Connection victim = null;
    synchronized (lock) {
      accepted++;
      refused = shutdown || c.phase == Connection.Phase.ENDED;
      if (!refused && connections.size() >= limits.maxConnections()) {
        victim = silentVictim();
        refused = victim == null;
      }
      if (!refused) {
        connections.add(c);
        running++;
      }
    }
    if (refused) {
      // Late, or at the cap with a request in progress on every open connection: closed unanswered.
      end(c);
      return;
    }
    if (victim != null) {
      closeLeft(victim, false);
    }
    startConnection(c);
  }

  /** The oldest open connection that has sent nothing (since its accept or its last answer), ended here so that no one else takes it; or null. Under lock. */
  private Connection silentVictim() {
    for (Connection c : connections) {
      if (silent(c)) {
        leave(c);
        return c;
      }
    }
    return null;
  }

  /** Whether {@code c} has no request in progress; under lock. */
  private static boolean silent(Connection c) {
    return c.phase == Connection.Phase.FRESH || c.phase == Connection.Phase.IDLE;
  }

  private void startConnection(Connection c) {
    try {
      ServerThreads.startConnection(() -> serve(c));
    } catch (RuntimeException | OutOfMemoryError e) {
      synchronized (lock) {
        running--;
      }
      end(c);
      report(e);
    }
  }

  /** A connection's own thread: reads its heads and serves its requests until it ends. */
  private void serve(Connection c) {
    try {
      new ConnectionLoop(this, c).run();
    } finally {
      synchronized (lock) {
        running--;
      }
      maybeFinish();
    }
  }

  // ----- what a connection reports (ConnectionLoop) -----

  ListenerLimits limits() {
    return limits;
  }

  Dispatcher dispatcher(boolean admitted) {
    return admitted ? serving : refusing;
  }

  /** The first byte of a head is here: false when the connection is to end (it was closed, or the listener has shut down). */
  boolean enterHead(Connection c) {
    synchronized (lock) {
      if (shutdown || c.phase == Connection.Phase.ENDED) {
        return false;
      }
      c.phase = Connection.Phase.HEAD;
      return true;
    }
  }

  /** After a whole answer: false when the connection is to end instead of waiting for another request (a drain, or it was closed). */
  boolean enterIdle(Connection c) {
    synchronized (lock) {
      if (draining || c.phase == Connection.Phase.ENDED) {
        return false;
      }
      c.phase = Connection.Phase.IDLE;
      return true;
    }
  }

  /**
   * The head is whole: decides what becomes of the request (see the class's description), waiting for
   * a worker while every worker is busy and no drain has begun; the head deadline still runs. The
   * request is served when it gets a worker, refused when a drain has begun or begins as it waits,
   * and dropped when its connection ends or its head deadline passes first. {@link #releaseWorker}
   * once its answer is written.
   */
  Admission admit(Connection c) {
    CompletableFuture<Admission> decision;
    synchronized (lock) {
      if (draining) {
        return settle(c, Admission.REFUSE);
      }
      if (busy < limits.workers() && waiting.isEmpty()) {
        Admission settled = settle(c, Admission.SERVE);
        if (settled == Admission.SERVE) {
          busy++;
        }
        return settled;
      }
      if (c.phase == Connection.Phase.ENDED) {
        return Admission.ENDED;
      }
      decision = new CompletableFuture<>();
      c.decision = decision;
      waiting.add(c);
    }
    // Decided by whoever takes it out of the queue: a worker released, a drain begun, or its end.
    Admission decided = decision.join();
    synchronized (lock) {
      if (c.phase != Connection.Phase.ENDED) {
        return decided;
      }
    }
    // It ended just after it was decided: a worker it was given goes to the next.
    releaseWorker(c);
    return Admission.ENDED;
  }

  /**
   * The one step that settles a whole head, under lock: {@code wanted}, with its head deadline
   * retired, when the connection is there and that deadline has not passed; otherwise the connection
   * has ended, and its own thread closes it. Served, a worker is {@code c}'s and the drain waits for
   * its answer; refused, it is a request in progress.
   */
  private Admission settle(Connection c, Admission wanted) {
    if (c.overdue()) {
      leave(c);
    }
    if (c.phase == Connection.Phase.ENDED) {
      return Admission.ENDED;
    }
    c.retire();
    if (wanted == Admission.SERVE) {
      c.working = true;
      c.phase = Connection.Phase.ADMITTED;
      held++;
    } else {
      c.phase = Connection.Phase.CLOSING;
    }
    return wanted;
  }

  /**
   * The request is over: a worker it held goes to the first request waiting for one that is still in
   * time, which is admitted by that, or is free. Without one, nothing.
   */
  void releaseWorker(Connection c) {
    synchronized (lock) {
      if (!c.working) {
        return;
      }
      c.working = false;
      for (Connection next = waiting.poll(); next != null; next = waiting.poll()) {
        Admission settled = settle(next, Admission.SERVE);
        next.decision.complete(settled);
        if (settled == Admission.SERVE) {
          return;
        }
      }
      busy--;
    }
  }

  /** Begins the drain, under lock: from here on nothing is admitted, and every whole head waiting for a worker is refused. */
  private void beginDraining() {
    draining = true;
    for (Connection c = waiting.poll(); c != null; c = waiting.poll()) {
      c.decision.complete(settle(c, Admission.REFUSE));
    }
  }

  /** The HTTP layer refuses the head: its answer and the discard after it are a request in progress. False when the connection is to end instead. */
  boolean refuse(Connection c) {
    synchronized (lock) {
      return settle(c, Admission.REFUSE) != Admission.ENDED;
    }
  }

  /** The answer is written. An admitted request is released; the last one released while draining shuts the listener down. */
  void answered(Connection c, boolean keepAlive) {
    boolean last;
    synchronized (lock) {
      if (c.phase == Connection.Phase.ENDED) {
        return;
      }
      c.retire();
      boolean wasAdmitted = c.phase == Connection.Phase.ADMITTED;
      c.phase = keepAlive ? Connection.Phase.IDLE : Connection.Phase.CLOSING;
      if (!wasAdmitted) {
        return;
      }
      held--;
      last = held == 0 && draining;
    }
    if (last) {
      shutdown(false);
    }
  }

  /** Ends {@code c}, once, whatever it is doing, and closes it. */
  void end(Connection c) {
    boolean last;
    synchronized (lock) {
      last = leave(c);
    }
    closeLeft(c, last);
  }

  /** A deadline of {@code c} has passed, its timer says: it ends the connection only if it is still the one in force. */
  private void expire(Connection c, Connection.Deadline deadline) {
    boolean last;
    synchronized (lock) {
      if (!c.expired(deadline)) {
        return;
      }
      last = leave(c);
    }
    closeLeft(c, last);
  }

  /**
   * The one step of every end, under lock: no deadline is in force any more, a wait for a worker is
   * over, and an admitted request is released. Its socket is still to be closed ({@link #closeLeft}),
   * by whoever ended it, or by its own thread when that is told of the end.
   *
   * @return whether the drain waited for this request and for no other: the listener is to shut down
   */
  private boolean leave(Connection c) {
    if (c.phase == Connection.Phase.ENDED) {
      return false;
    }
    boolean admitted = c.phase == Connection.Phase.ADMITTED;
    c.phase = Connection.Phase.ENDED;
    c.retire();
    if (waiting.remove(c)) {
      c.decision.complete(Admission.ENDED);
    }
    if (!admitted) {
      return false;
    }
    held--;
    return held == 0 && draining;
  }

  /** After {@link #leave}, outside the lock: closes the socket, once, and what that brings about. */
  private void closeLeft(Connection c, boolean last) {
    if (c.close()) {
      synchronized (lock) {
        connections.remove(c);
      }
    }
    if (last) {
      shutdown(false);
    }
    maybeFinish();
  }

  void report(Throwable error) {
    try {
      reporter.report(error);
    } catch (Throwable ignored) {
      // What a report does is the host's; it never changes how a connection is served.
    }
  }

  // ----- the listener's end -----

  /**
   * Stops accepting. After a drain's last admitted request: closes every connection with no request
   * in progress and bounds the rest by the close wait. From a {@link #close()}, also one that comes
   * during that wait: closes every connection.
   */
  private void shutdown(boolean everything) {
    boolean first;
    List<Connection> now = new ArrayList<>();
    List<Connection> later = new ArrayList<>();
    synchronized (lock) {
      beginDraining();
      closing |= everything;
      first = !shutdown;
      shutdown = true;
      if (first || everything) {
        for (Connection c : connections) {
          if (everything || silent(c)) {
            leave(c);
            now.add(c);
          } else if (c.phase != Connection.Phase.ENDED) {
            later.add(c);
          }
        }
      }
    }
    if (first) {
      closeQuietly(server);
    }
    for (Connection c : now) {
      closeLeft(c, false);
    }
    // Nothing is admitted or kept alive any more, so this bound is each connection's last and is never obsolete.
    long wait = limits.closeWait().toNanos();
    for (Connection c : later) {
      if (wait == 0) {
        end(c);
      } else {
        timer.schedule(() -> end(c), wait);
      }
    }
    maybeFinish();
  }

  private void maybeFinish() {
    synchronized (lock) {
      if (!shutdown || !acceptEnded || !connections.isEmpty() || running > 0 && !closing || finishing) {
        return;
      }
      finishing = true;
    }
    onItsOwnThread(() -> {
      if (released.compareAndSet(false, true)) {
        try {
          release.join().run();
        } catch (RuntimeException | Error e) {
          report(e);
        }
      }
      closed.complete(null);
    });
  }

  /**
   * Runs a part of the listener's end, so that neither the ownership's end nor what waits for the
   * listener runs on a connection thread, on the timer or after something else that waits. Where no
   * thread can be started it runs here: the end always comes.
   */
  private void onItsOwnThread(Runnable end) {
    try {
      ServerThreads.startPlatform("closed-" + address.getPort(), end);
    } catch (OutOfMemoryError noThread) {
      end.run();
    }
  }

  private static void closeQuietly(AutoCloseable c) {
    try {
      c.close();
    } catch (Exception ignored) {
      // Nothing more can be done with a socket that fails to close.
    }
  }

  // ----- for tests -----

  /** Connections open now. */
  int connectionCount() {
    synchronized (lock) {
      return connections.size();
    }
  }

  /** Connection threads running now. */
  int threadsRunning() {
    synchronized (lock) {
      return running;
    }
  }

  /** Workers serving a request now. */
  int workersBusy() {
    synchronized (lock) {
      return busy;
    }
  }

  /** Requests with a whole head waiting for a worker now. */
  int waitingCount() {
    synchronized (lock) {
      return waiting.size();
    }
  }

  /** Sockets accepted so far, those closed at once included. */
  long acceptedCount() {
    synchronized (lock) {
      return accepted;
    }
  }

  /** Open connections in {@code phase} now. */
  int countIn(Connection.Phase phase) {
    synchronized (lock) {
      int n = 0;
      for (Connection c : connections) {
        if (c.phase == phase) {
          n++;
        }
      }
      return n;
    }
  }

  /** Admitted requests not yet answered. */
  int heldCount() {
    synchronized (lock) {
      return held;
    }
  }

  /** Whether the listening socket is closed. */
  boolean socketClosed() {
    return server.isClosed();
  }
}
