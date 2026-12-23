package caravan.rpc.internal.http;

import java.util.TreeSet;
import java.util.concurrent.ConcurrentLinkedQueue;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicLong;
import java.util.concurrent.atomic.AtomicReference;
import java.util.concurrent.locks.LockSupport;

/**
 * One thread that runs tasks at their time. It shares no lock with anyone: other threads hand
 * tasks over through queues without locks, and the thread alone keeps them in order. A virtual
 * thread waiting for a lock may get no carrier while callbacks compute, and whoever waited behind
 * it (the JDK's scheduled executor, whose cancel takes its queue's lock) would wait as long.
 *
 * <p>New tasks never hold up a due one: the thread takes over a bounded number at a time and looks
 * for due tasks in between. Tasks due within a second have a queue of their own, so one does not
 * wait behind a crowd of later ones either.
 *
 * <p>The thread never ends. A task that runs out of heap is run again a little later, so a task must
 * bear being run again.
 */
final class Timer {
  /** A task given to the timer. Cancelling lets go of its work at once. */
  final class Task {
    private final long at;
    private final long order = orders.incrementAndGet();
    private final AtomicReference<Runnable> work;

    private Task(Runnable work, long at) {
      this.work = new AtomicReference<>(work);
      this.at = at;
    }

    void cancel() {
      if (work.getAndSet(null) != null) {
        later.add(this); // taken out when the thread next wakes
      }
    }
  }

  /** The most tasks taken over from one queue, and the most run, before the other is looked at. */
  private static final int BATCH = 256;

  private static final long SOON_NANOS = TimeUnit.SECONDS.toNanos(1);
  private static final long AGAIN_NANOS = TimeUnit.MILLISECONDS.toNanos(5);

  private final String name;
  private final AtomicLong orders = new AtomicLong();
  private final ConcurrentLinkedQueue<Task> soon = new ConcurrentLinkedQueue<>();
  private final ConcurrentLinkedQueue<Task> later = new ConcurrentLinkedQueue<>(); // and the cancelled ones
  private volatile Thread thread;

  Timer(String name) {
    this.name = name;
  }

  /** Starts the thread unless it runs; one caller at a time. Throws what the JVM throws when it cannot. */
  void begin() {
    if (thread != null) {
      return;
    }
    Thread t = new Thread(null, this::run, name, 0, false);
    t.setDaemon(true);
    t.setContextClassLoader(Timer.class.getClassLoader());
    t.start();
    thread = t;
  }

  Task schedule(Runnable work, long delay, TimeUnit unit) {
    long nanos = Math.min(Math.max(0, unit.toNanos(delay)), Long.MAX_VALUE / 4);
    Task task = new Task(work, System.nanoTime() + nanos);
    (nanos < SOON_NANOS ? soon : later).add(task);
    LockSupport.unpark(thread);
    return task;
  }

  /** Whether tasks wait to be taken over. */
  boolean hasNew() {
    return !soon.isEmpty() || !later.isEmpty();
  }

  private void run() {
    TreeSet<Task> due =
        new TreeSet<>((a, b) -> a.at != b.at ? (a.at - b.at < 0 ? -1 : 1) : Long.compare(a.order, b.order));
    while (true) {
      try {
        step(due);
      } catch (OutOfMemoryError noHeap) {
        LockSupport.parkNanos(this, AGAIN_NANOS); // nothing was taken: the same step again
      } catch (Throwable e) {
        // the next task's time comes all the same
      }
    }
  }

  private void step(TreeSet<Task> due) {
    takeOver(soon, due);
    takeOver(later, due);
    long left = runDue(due);
    if (left == 0 || hasNew()) {
      return;
    }
    if (due.isEmpty()) {
      LockSupport.park(this);
    } else {
      LockSupport.parkNanos(this, left);
    }
  }

  private static void takeOver(ConcurrentLinkedQueue<Task> from, TreeSet<Task> due) {
    Task t;
    for (int i = 0; i < BATCH && (t = from.peek()) != null; i++) {
      if (t.work.get() == null) {
        due.remove(t);
      } else {
        due.add(t);
      }
      from.poll();
    }
  }

  /** Runs what is due, at most a batch: the time to the next task, 0 when it may be due, or -1 for none. */
  private static long runDue(TreeSet<Task> due) {
    for (int i = 0; i < BATCH; i++) {
      if (due.isEmpty()) {
        return -1;
      }
      Task first = due.first();
      long left = first.at - System.nanoTime();
      if (left > 0) {
        return left;
      }
      Runnable work = first.work.get();
      try {
        if (work != null) {
          work.run();
        }
      } catch (OutOfMemoryError noHeap) {
        throw noHeap; // it stays first
      } catch (Throwable e) {
        // done all the same
      }
      first.work.set(null);
      due.pollFirst();
    }
    return 0;
  }
}
