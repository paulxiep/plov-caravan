package caravan.rpc.internal.server;

import java.util.concurrent.ScheduledFuture;
import java.util.concurrent.TimeUnit;

/**
 * The clock and the timer of a listener's deadlines. The timer only makes an expiry happen; whether
 * it takes effect is decided under the listener's lock ({@link Connection#expired}), because a task
 * that has begun cannot be called back.
 */
interface DeadlineTimer {
  /** The JVM's clock, and the one timer thread the listeners share. */
  DeadlineTimer JVM = new DeadlineTimer() {
    @Override
    public long now() {
      return System.nanoTime();
    }

    @Override
    public Runnable schedule(Runnable task, long delayNanos) {
      ScheduledFuture<?> scheduled = ServerThreads.TIMER.schedule(task, delayNanos, TimeUnit.NANOSECONDS);
      return () -> scheduled.cancel(false);
    }
  };

  /** The time now, in nanoseconds from an arbitrary origin, as {@link System#nanoTime()}. */
  long now();

  /**
   * Runs {@code task} once, no earlier than {@code delayNanos} from now, on a thread of the timer's.
   *
   * @return what asks for {@code task} not to run any more. It never blocks, and it may come too
   *     late: the task may be running, or about to
   */
  Runnable schedule(Runnable task, long delayNanos);
}
