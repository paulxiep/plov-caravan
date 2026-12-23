package caravan.rpc.internal.http;

import java.util.concurrent.TimeUnit;
import java.util.function.BooleanSupplier;

/** Waits for something another thread brings about, and fails when it has not come after ten seconds. */
final class Until {
  private static final long LONGEST_NANOS = TimeUnit.SECONDS.toNanos(10);

  private Until() {}

  static void holds(String what, BooleanSupplier condition) throws InterruptedException {
    long from = System.nanoTime();
    while (!condition.getAsBoolean()) {
      if (System.nanoTime() - from > LONGEST_NANOS) {
        throw new AssertionError("not after 10 s: " + what);
      }
      Thread.sleep(1);
    }
  }
}
