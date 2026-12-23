package caravan.rpc.internal.http;

import java.util.ArrayDeque;
import java.util.concurrent.TimeUnit;
import java.util.function.BooleanSupplier;
import java.util.function.Consumer;

/**
 * Platform threads that take deliveries in order. {@code keep} threads stay; the others leave
 * after a second idle. A thread is added when a delivery has waited {@code patience} and none is
 * idle, up to {@link #AT_ONCE}. Beyond that one is added every 20 ms, up to {@link #MOST}: threads
 * that wait for something only another delivery brings must not stop the rest for good. One that
 * cannot be started is tried again a little later; what waits stays queued.
 *
 * <p>Only platform threads take its lock (see {@link Timer}), but for the first call's, which begins it;
 * the questions any thread may ask read volatile fields.
 */
final class Crew {
  static final int AT_ONCE = 64;
  static final int MOST = 512;
  /** How many deliveries one thread may have open inside one another ({@link #serveUntil}). */
  static final int DEEPEST = 4096;

  private static final long GROW_NANOS = TimeUnit.MILLISECONDS.toNanos(20);
  private static final long RETRY_NANOS = TimeUnit.MILLISECONDS.toNanos(50);
  private static final long IDLE_NANOS = TimeUnit.SECONDS.toNanos(1);
  private static final long LOOK_NANOS = TimeUnit.MILLISECONDS.toNanos(5);

  private final String name;
  private final int keep;
  private final long patience;
  private final long stackBytes;
  private final Ender as;
  private final Consumer<Thread> starter;
  private final ArrayDeque<Delivery> waiting = new ArrayDeque<>();
  private final ThreadLocal<int[]> depth = ThreadLocal.withInitial(() -> new int[1]);
  private int threads;
  private int idle;
  private int starting; // threads that have not looked for work yet
  private boolean asked;
  private boolean refused; // the last thread asked for could not be started
  private long lastStart;

  private volatile int size;
  private volatile Delivery first;
  private volatile boolean full; // AT_ONCE threads or more, none idle
  private volatile boolean starved; // none idle, and no more to be had

  /** {@code as} is what its threads may do; {@code stackBytes} is their stack, 0 for the JVM's default. */
  Crew(String name, int keep, long patienceMs, long stackBytes, Ender as) {
    this(name, keep, patienceMs, stackBytes, as, Thread::start);
  }

  /** With {@code starter} to start a thread, or to throw as {@link Thread#start()} may. */
  Crew(String name, int keep, long patienceMs, long stackBytes, Ender as, Consumer<Thread> starter) {
    this.name = name;
    this.keep = keep;
    this.patience = TimeUnit.MILLISECONDS.toNanos(patienceMs);
    this.stackBytes = stackBytes;
    this.as = as;
    this.starter = starter;
  }

  /** Starts the threads that stay unless they run; one caller at a time. Throws what the JVM throws when it cannot. */
  void begin() {
    while (true) {
      synchronized (this) {
        if (threads >= keep) {
          return;
        }
        threads++;
        starting++;
      }
      start();
    }
  }

  void add(Delivery d) {
    synchronized (this) {
      waiting.add(d);
      note();
    }
    staff();
  }

  /** The deliveries that wait. Takes no lock. */
  int waiting() {
    return size;
  }

  /** Whether what waits first has waited this long. Takes no lock. */
  boolean firstHasWaited(long nanos) {
    Delivery head = first;
    return head != null && !head.isTaken() && System.nanoTime() - head.since >= nanos;
  }

  /** Whether something has waited this long while every thread is held and no more can be started, however few there are. Takes no lock. */
  boolean isStarved(long nanos) {
    return starved && firstHasWaited(nanos);
  }

  /** The same, or with {@link #AT_ONCE} threads or more held. Takes no lock. */
  boolean isHeld(long nanos) {
    return (full || starved) && firstHasWaited(nanos);
  }

  /**
   * On one of its threads, inside a delivery that must not go on before {@code over}: makes other
   * deliveries meanwhile. Gives up at {@link #DEEPEST}.
   */
  void serveUntil(BooleanSupplier over) {
    int[] open = depth.get();
    if (open[0] >= DEEPEST) {
      return;
    }
    open[0]++;
    try {
      while (!over.getAsBoolean()) {
        Delivery next = take(LOOK_NANOS, false);
        if (next != null) {
          make(next);
        }
      }
    } finally {
      open[0]--;
    }
  }

  private void note() {
    while (!waiting.isEmpty() && waiting.peek().isTaken()) {
      waiting.poll();
    }
    first = waiting.peek();
    size = waiting.size();
    full = idle == 0 && threads >= AT_ONCE;
    starved = idle == 0 && refused;
  }

  /** Wakes an idle thread for what waits, or asks the helper for one more. Starts nothing itself. */
  private void staff() {
    long later;
    synchronized (this) {
      later = asked ? -1 : wanted();
      if (later < 0) {
        return;
      }
      asked = true;
    }
    try {
      IoThreads.HELPER.schedule(this::grow, later, TimeUnit.NANOSECONDS);
    } catch (OutOfMemoryError noHeap) {
      synchronized (this) {
        asked = false;
      }
      throw noHeap;
    }
  }

  /** In how long one more thread is wanted, or -1 for none. */
  private long wanted() {
    note();
    if (first == null) {
      return -1;
    }
    if (idle > 0) {
      notify();
      return -1;
    }
    if (threads >= MOST || size <= starting) {
      return -1;
    }
    if (threads == 0) {
      return 0;
    }
    long now = System.nanoTime();
    long waited = now - first.since;
    return Math.max(0, threads < AT_ONCE ? patience - waited : GROW_NANOS - Math.min(waited, now - lastStart));
  }

  /** On the helper. */
  private void grow() {
    long later;
    synchronized (this) {
      later = wanted();
      asked = later > 0;
      if (later < 0) {
        return;
      }
      if (later == 0) {
        threads++;
        starting++;
        lastStart = System.nanoTime();
      }
    }
    if (later == 0) {
      try {
        start();
        staff();
        return;
      } catch (OutOfMemoryError noThread) {
        synchronized (this) {
          if (asked) {
            return;
          }
          asked = true;
        }
        later = RETRY_NANOS;
      }
    }
    IoThreads.HELPER.schedule(this::grow, later, TimeUnit.NANOSECONDS);
  }

  private void start() {
    boolean started = false;
    try {
      Thread t = new Thread(null, this::work, IoThreads.PREFIX + name, stackBytes, false);
      t.setDaemon(true);
      t.setContextClassLoader(Crew.class.getClassLoader());
      starter.accept(t);
      started = true;
    } finally {
      synchronized (this) {
        refused = !started;
        if (!started) {
          threads--;
          starting--;
        }
        note();
      }
    }
  }

  private void work() {
    synchronized (this) {
      starting--;
    }
    Delivery next;
    while ((next = take(IDLE_NANOS, true)) != null) {
      make(next);
    }
  }

  private void make(Delivery d) {
    Thread self = Thread.currentThread();
    ClassLoader loader = self.getContextClassLoader();
    try {
      staff();
    } catch (OutOfMemoryError noHeap) {
      // the next delivery asks again
    }
    try {
      d.run(as);
    } catch (Throwable t) {
      // A listener's failure has been reported where it was called; the thread goes on.
    }
    Thread.interrupted(); // whatever a callback left
    self.setContextClassLoader(loader);
  }

  /** The next delivery; null after {@code patient} without one, for a thread that is to {@code leave} only when it is not needed. */
  private synchronized Delivery take(long patient, boolean leave) {
    long since = System.nanoTime();
    while (true) {
      note();
      if (first != null) {
        Delivery next = waiting.poll();
        note();
        return next;
      }
      long left = patient - (System.nanoTime() - since);
      if (left <= 0 && !leave) {
        return null;
      }
      if (left <= 0 && threads > keep) {
        threads--;
        note();
        return null;
      }
      idle++;
      note();
      try {
        if (left <= 0) {
          wait();
        } else {
          TimeUnit.NANOSECONDS.timedWait(this, left);
        }
      } catch (InterruptedException e) {
        // nobody interrupts it on purpose
      } finally {
        idle--;
        note();
      }
    }
  }
}
