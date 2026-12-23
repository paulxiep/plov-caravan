package caravan.rpc.internal.report;

import java.util.ArrayDeque;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.Executor;
import java.util.function.Consumer;
import java.util.function.LongConsumer;

/**
 * Where reports wait to be made, off the path that has them: one daemon thread, {@code
 * caravan-rpc-reporter}, started at the first report and gone when idle, running reports in the
 * order they came. Whoever ends the process on purpose first waits, for a bounded time, until they
 * are {@link #written()}, so a report queued just before the exit is not lost with the daemon thread.
 *
 * <p><b>Bounds.</b> At most {@link #MOST_WAITING} reports wait. One more is lost at once: whoever has
 * it neither waits nor hears of it, and nothing of it is kept but the count. Reports lost one after
 * another are one overflow, told once, in their place in the order. What must not be lost behind a
 * flood of reports is {@linkplain #executeKept kept} {@value #KEPT_PLACES} places more. Where no
 * thread can be started the report is lost, and the next one tries again.
 */
public final class ReportQueue implements Executor {
  /** How many reports wait at most, the one being made not counted. */
  public static final int MOST_WAITING = 256;

  /** How many more may wait when the ones over the bound are {@linkplain #executeKept kept}. */
  public static final int KEPT_PLACES = 64;

  /** How long the thread stays with nothing to do. */
  private static final long IDLE_MS = 1000;

  /** A report, or, with none, how many were lost in this place. */
  private static final class Entry {
    final Runnable report;
    long lost;
    /** Done once this is over; null until someone asks. */
    CompletableFuture<Void> over;

    Entry(Runnable report) {
      this.report = report;
    }
  }

  private final LongConsumer lost;
  private final Consumer<Thread> starter;
  // Guarded by this. An entry that waits has a thread that will come to it.
  private final ArrayDeque<Entry> entries = new ArrayDeque<>();
  /** The reports among {@link #entries}; the overflows take no place, and are never next to each other. */
  private int waiting;
  private Entry running;
  private boolean started;

  /**
   * @param lost told, on the queue's thread and in the order of the reports, how many were lost in an
   *     overflow
   */
  public ReportQueue(LongConsumer lost) {
    this(lost, Thread::start);
  }

  /** With {@code starter} to start the thread: another in tests, which make it fail. */
  ReportQueue(LongConsumer lost, Consumer<Thread> starter) {
    this.lost = lost;
    this.starter = starter;
  }

  /** Queues {@code report}, or loses it when {@link #MOST_WAITING} wait. It neither waits nor throws. */
  @Override
  public void execute(Runnable report) {
    add(report, MOST_WAITING);
  }

  /** {@link #execute}, with {@link #KEPT_PLACES} places more, which no report given to that takes. */
  public void executeKept(Runnable report) {
    add(report, MOST_WAITING + KEPT_PLACES);
  }

  private synchronized void add(Runnable report, int most) {
    if (waiting >= most) {
      if (entries.getLast().report != null) {
        entries.add(new Entry(null));
      }
      entries.getLast().lost++;
      return;
    }
    entries.add(new Entry(report));
    waiting++;
    if (started) {
      notifyAll();
      return;
    }
    try {
      starter.accept(thread());
      started = true;
    } catch (RuntimeException | Error noThread) {
      // Nothing else waited, or there would be a thread.
      entries.clear();
      waiting = 0;
    }
  }

  private Thread thread() {
    // It inherits nothing from the thread that happened to have the first report.
    Thread thread = new Thread(null, this::work, "caravan-rpc-reporter", 0, false);
    thread.setDaemon(true);
    thread.setContextClassLoader(ReportQueue.class.getClassLoader());
    return thread;
  }

  /**
   * A future that is done once everything accepted before this call has run, the overflows before it
   * told. It takes no place in the queue, and asking waits for nothing. Those who ask at the same
   * place share the future.
   */
  public synchronized CompletableFuture<Void> written() {
    Entry last = entries.isEmpty() ? running : entries.getLast();
    if (last == null) {
      return CompletableFuture.completedFuture(null);
    }
    if (last.over == null) {
      last.over = new CompletableFuture<>();
    }
    return last.over;
  }

  // ----- the queue's thread -----

  private void work() {
    for (Entry next = next(); next != null; next = next()) {
      try {
        if (next.report != null) {
          next.report.run();
        } else {
          lost.accept(next.lost);
        }
      } catch (Throwable failed) {
        // A report that fails is lost, and the next one follows.
      }
      over();
    }
  }

  /** The next entry, which is no longer in the queue, or null when none came for a while: the thread is to end. */
  private synchronized Entry next() {
    if (entries.isEmpty()) {
      try {
        wait(IDLE_MS);
      } catch (InterruptedException e) {
        // What a report left behind; it only ends the idle time.
      }
    }
    running = entries.poll();
    if (running == null) {
      started = false;
    } else if (running.report != null) {
      waiting--;
    }
    return running;
  }

  /** The entry that ran is over: whoever waits for it goes on. */
  private void over() {
    CompletableFuture<Void> over;
    synchronized (this) {
      over = running.over;
      running = null;
    }
    if (over != null) {
      over.complete(null);
    }
  }
}
