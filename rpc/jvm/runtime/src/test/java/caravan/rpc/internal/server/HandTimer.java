package caravan.rpc.internal.server;

import java.time.Duration;
import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.concurrent.atomic.AtomicLong;

/**
 * A listener's timer worked by the test. Time runs as the JVM's, plus what the test adds. Nothing
 * expires by itself: an expiry goes off when the test runs it, which may be long after its time (a
 * late timer), and also after it was cancelled, which is what a timer's callback does that had
 * already begun when the cancelling came.
 */
final class HandTimer implements DeadlineTimer {
  /** One expiry asked for. */
  static final class Expiry {
    final long delayNanos;
    volatile boolean cancelled;
    private final Runnable task;

    private Expiry(long delayNanos, Runnable task) {
      this.delayNanos = delayNanos;
      this.task = task;
    }

    /** The timer's callback goes on, on this thread, to its end. */
    void goOff() {
      task.run();
    }
  }

  private final AtomicLong added = new AtomicLong();
  private final List<Expiry> expiries = new CopyOnWriteArrayList<>();

  @Override
  public long now() {
    return System.nanoTime() + added.get();
  }

  @Override
  public Runnable schedule(Runnable task, long delayNanos) {
    Expiry expiry = new Expiry(delayNanos, task);
    expiries.add(expiry);
    return () -> expiry.cancelled = true;
  }

  /** Time passes at once. */
  void pass(Duration time) {
    added.addAndGet(time.toNanos());
  }

  /** Every expiry asked for so far with {@code delay}, oldest first: with limits that all differ, those of one kind of phase. */
  List<Expiry> of(Duration delay) {
    List<Expiry> out = new ArrayList<>();
    for (Expiry e : expiries) {
      if (e.delayNanos == delay.toNanos()) {
        out.add(e);
      }
    }
    return out;
  }

  /** Every expiry cancelled so far. */
  List<Expiry> cancelled() {
    List<Expiry> out = new ArrayList<>();
    for (Expiry e : expiries) {
      if (e.cancelled) {
        out.add(e);
      }
    }
    return out;
  }
}
