package caravan.rpc.internal.server;

import java.time.Duration;
import java.util.List;
import java.util.concurrent.CopyOnWriteArrayList;

/**
 * The JVM's own timer, noting for each deadline when it was armed, when it went off, and when what
 * it does was done: for a deadline in force, when it had closed its connection's socket.
 */
final class WatchedTimer implements DeadlineTimer {
  /** One deadline asked for; a time is 0 until it has come. */
  static final class Deadline {
    final long delayNanos;
    final long armedNanos = System.nanoTime();
    volatile long wentOffNanos;
    volatile long endedNanos;

    private Deadline(long delayNanos) {
      this.delayNanos = delayNanos;
    }
  }

  private final List<Deadline> deadlines = new CopyOnWriteArrayList<>();

  @Override
  public long now() {
    return JVM.now();
  }

  @Override
  public Runnable schedule(Runnable task, long delayNanos) {
    Deadline deadline = new Deadline(delayNanos);
    deadlines.add(deadline);
    return JVM.schedule(() -> {
      deadline.wentOffNanos = System.nanoTime();
      task.run();
      deadline.endedNanos = System.nanoTime();
    }, delayNanos);
  }

  /** The deadlines asked for with {@code delay}, oldest first: with limits that differ, those of one kind of phase. */
  List<Deadline> of(Duration delay) {
    return deadlines.stream().filter(d -> d.delayNanos == delay.toNanos()).toList();
  }
}
