package caravan.rpc.internal.report;

import java.util.concurrent.CompletableFuture;
import java.util.function.Supplier;

/**
 * Where the SDK writes its reports and logs: standard error, through one bounded queue for the whole
 * process ({@link ReportQueue}). Whoever has something to say goes on at once; only the queue's thread
 * makes the text and writes it. So a standard error that takes nothing, or that throws, and an
 * exception that never says what it is, hold up no caller, no server and no stop, and the end of the
 * process has one thing to wait for, {@link #written()}, whichever servers the text came from and
 * whether they still run.
 */
public final class StandardError {
  private static final ReportQueue QUEUE = new ReportQueue(StandardError::lost);

  private StandardError() {}

  /**
   * Queues {@code text}, made on the queue's thread and written in one piece after what was queued
   * before it. This neither waits nor throws. Text that cannot be made or written is lost, and so is
   * text that finds the queue full, which one line then says.
   */
  public static void write(Supplier<String> text) {
    QUEUE.execute(() -> print(text));
  }

  /** {@link #write}, for what is not to be lost behind a flood of reports: it has places of its own, which they never take. */
  public static void writeKept(Supplier<String> text) {
    QUEUE.executeKept(() -> print(text));
  }

  /** A future that is done once everything queued before this call was written or lost. This waits for nothing itself. */
  public static CompletableFuture<Void> written() {
    return QUEUE.written();
  }

  private static void lost(long reports) {
    print(() -> "caravan-rpc: " + reports + " reports were lost: standard error took them too slowly" + System.lineSeparator());
  }

  private static void print(Supplier<String> text) {
    try {
      System.err.print(text.get());
      System.err.flush();
    } catch (Throwable lost) {
      // The application's own stream may throw: that ends neither this queue nor what waits for it.
    }
  }
}
