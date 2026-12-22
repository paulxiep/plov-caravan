package caravan.rpc.internal.server;

import java.io.IOException;
import java.io.OutputStream;
import java.net.Socket;
import java.time.Duration;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.function.BiConsumer;

/**
 * One accepted connection: its socket, its input, where it stands for admission and the drain
 * ({@link Phase}), and the {@link Deadline} it is under. Phase and deadline are one state, changed
 * only under the listener's lock: what ends a phase retires its deadline in the same step, and an
 * expiry ends the connection only when its own deadline is still the one in force. A timer that has
 * already begun for a phase or a request that is over therefore changes nothing.
 */
final class Connection {
  /** Where a connection stands, as admission and the drain see it. */
  enum Phase {
    /** Accepted, nothing received yet: no request in progress. */
    FRESH,
    /** Between requests, after a whole answer: no request in progress. */
    IDLE,
    /** Part of a head received, or a whole head waiting for a worker and so not admitted: a request in progress. */
    HEAD,
    /** Its request was admitted (a worker was given to it) and is not yet answered: held by the drain. */
    ADMITTED,
    /**
     * A request refused, by a drain (a whole head that was waiting for a worker as it began included)
     * or by the HTTP layer, being answered; or the bounded discard after an answer: a request in
     * progress.
     */
    CLOSING,
    /** Ended: whoever ended it closes its socket next. */
    ENDED
  }

  /** One armed deadline. Its identity is what says which phase of which request it belongs to. */
  static final class Deadline {
    private final long at;
    private Runnable cancel = () -> {};

    private Deadline(long at) {
      this.at = at;
    }
  }

  /** The connection had ended when its thread went on to another phase. */
  static final class EndedException extends IOException {
    private static final long serialVersionUID = 1L;

    EndedException() {
      super("the connection has ended");
    }
  }

  final Socket socket;
  final DeadlineInput in;
  final OutputStream out;
  /** Completes once, when the connection is closed: a connection waiting on a provider stops waiting. */
  final CompletableFuture<Void> ended = new CompletableFuture<>();

  /** Guarded by the listener's lock. */
  Phase phase = Phase.FRESH;
  /** Whether a worker is this connection's (from its admission to its answer written); guarded by the listener's lock. */
  boolean working;
  /** What becomes of its request, while it waits for a worker: completed once, by whoever takes it out of the queue; guarded by the listener's lock. */
  CompletableFuture<Admission> decision;
  /** The deadline in force, or null when none is: a provider's time is not the connection's. Guarded by the listener's lock. */
  private Deadline deadline;

  private final Object lock;
  private final DeadlineTimer timer;
  private final BiConsumer<Connection, Deadline> expiry;
  private final AtomicBoolean closed = new AtomicBoolean();

  /**
   * @param lock the listener's lock
   * @param expiry what a passed deadline calls, not under the lock: the listener's {@code expire},
   *     which decides whether it still counts
   */
  Connection(Socket socket, Object lock, DeadlineTimer timer, BiConsumer<Connection, Deadline> expiry) throws IOException {
    this.socket = socket;
    this.in = new DeadlineInput(socket, timer);
    this.out = socket.getOutputStream();
    this.lock = lock;
    this.timer = timer;
    this.expiry = expiry;
  }

  // ----- the connection's own thread -----

  /** Arms an absolute deadline {@code total} from now for {@code phase}, with no stall. */
  void arm(String phase, Duration total) throws EndedException {
    arm(phase, total, null);
  }

  /**
   * Arms an absolute deadline {@code total} from now for {@code name}, in place of the one before:
   * reads wait no longer than the time left or {@code stall}, and the connection ends when the
   * deadline passes in force.
   *
   * @throws EndedException when the connection has ended: nothing more is to be read or written
   */
  void arm(String name, Duration total, Duration stall) throws EndedException {
    long nanos = total.toNanos();
    Deadline next = new Deadline(timer.now() + nanos);
    in.limit(name, next.at, stall == null ? 0 : stall.toNanos());
    synchronized (lock) {
      if (phase == Phase.ENDED) {
        throw new EndedException();
      }
      retire();
      deadline = next;
      next.cancel = timer.schedule(() -> expiry.accept(this, next), nanos);
    }
  }

  /**
   * What the deadline in force was for is done, and no deadline follows.
   *
   * @return false when it was not done in time, or the connection had ended: the connection is over
   */
  boolean doneInTime() {
    Deadline passed;
    synchronized (lock) {
      if (phase == Phase.ENDED) {
        return false;
      }
      if (!overdue()) {
        retire();
        return true;
      }
      passed = deadline;
    }
    expiry.accept(this, passed);
    return false;
  }

  /** Writes {@code bytes} whole and flushes. */
  void write(byte[] bytes) throws IOException {
    out.write(bytes);
    out.flush();
  }

  // ----- steps of the listener, under its lock -----

  /** Whether the deadline in force has passed, whatever its timer has done so far. */
  boolean overdue() {
    return deadline != null && timer.now() - deadline.at >= 0;
  }

  /** Whether {@code of} has passed and is still the deadline in force: only then does its expiry count. */
  boolean expired(Deadline of) {
    return deadline == of && overdue();
  }

  /** No deadline is in force from here on. Cancelling its timer only saves the work of an expiry that no longer counts. */
  void retire() {
    if (deadline != null) {
      deadline.cancel.run();
      deadline = null;
    }
  }

  // ----- the socket -----

  /** Closes the socket, once; true for the call that closed it. The connection has ended before. */
  boolean close() {
    if (!closed.compareAndSet(false, true)) {
      return false;
    }
    try {
      socket.close();
    } catch (IOException ignored) {
      // Nothing more can be done with a socket that fails to close.
    }
    ended.complete(null);
    return true;
  }
}
