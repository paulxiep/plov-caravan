package caravan.rpc.internal.server;

import static org.junit.jupiter.api.Assertions.assertTrue;

/**
 * Timing bounds, each stated, printed with its measured value, and asserted: an event due at {@code
 * d} is on time when it is observed in {@code [d, d + 200 ms]} on a monotonic clock; an event that
 * should be prompt is observed within 200 ms.
 */
final class Timing {
  /** The tolerance of every timing bound. */
  static final long TOLERANCE_MS = 200;

  private Timing() {}

  /** Asserts {@code low <= measured <= high} and prints the line. */
  static void within(String name, long measured, long low, long high, String more) {
    System.out.println("TIMING case=" + name + " jdk=" + Fixture.jdk() + " boundMs=[" + low + "," + high + "] measuredMs=" + measured
        + (more.isEmpty() ? "" : " " + more));
    assertTrue(measured >= low && measured <= high, name + ": " + measured + " ms is outside [" + low + ", " + high + "] " + more);
  }

  /** An event due at {@code dueMs}: on time in {@code [dueMs, dueMs + 200]}. */
  static void due(String name, long measured, long dueMs, String more) {
    within(name, measured, dueMs, dueMs + TOLERANCE_MS, more);
  }

  /** A prompt event: within {@code [0, 200]}. */
  static void prompt(String name, long measured, String more) {
    within(name, measured, 0, TOLERANCE_MS, more);
  }
}
