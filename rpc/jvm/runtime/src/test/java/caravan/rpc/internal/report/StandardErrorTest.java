package caravan.rpc.internal.report;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.io.ByteArrayOutputStream;
import java.io.PrintStream;
import java.nio.charset.StandardCharsets;
import java.util.List;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.stream.Collectors;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;

/** Text for standard error: whoever writes goes on at once, and a stream that is stuck or throws ends nothing. */
class StandardErrorTest {
  private final PrintStream original = System.err;
  private final ByteArrayOutputStream taken = new ByteArrayOutputStream();
  /** Standard error is at the text {@code stuck}, and stays there until {@link #held} is opened. */
  private final CountDownLatch reached = new CountDownLatch(1);
  private final CountDownLatch held = new CountDownLatch(1);

  @BeforeEach
  void aStandardErrorOfItsOwn() throws Exception {
    StandardError.written().get(10, TimeUnit.SECONDS);
    System.setErr(new PrintStream(taken, true, StandardCharsets.UTF_8) {
      @Override
      public void print(String text) {
        if (text.equals("stuck\n")) {
          reached.countDown();
          try {
            held.await();
          } catch (InterruptedException e) {
            throw new AssertionError(e);
          }
        }
        if (text.equals("refused\n")) {
          throw new IllegalStateException("the log is closed");
        }
        super.print(text);
      }
    });
  }

  @AfterEach
  void theOriginalStandardError() throws Exception {
    held.countDown();
    StandardError.written().get(10, TimeUnit.SECONDS);
    System.setErr(original);
  }

  @Test
  void textIsWrittenInOrderWhateverTheStreamDoesMeanwhile() throws Exception {
    StandardError.write(() -> "stuck\n");
    StandardError.write(() -> "refused\n");
    StandardError.write(() -> "last\n");
    CompletableFuture<Void> written = StandardError.written();
    assertFalse(written.isDone(), "done with text still to be written");
    held.countDown();
    written.get(10, TimeUnit.SECONDS);
    assertEquals("stuck\nlast\n", taken.toString(StandardCharsets.UTF_8));
  }

  @Test
  void whatAStuckStreamLosesIsOneLineInItsPlace() throws Exception {
    StandardError.write(() -> "stuck\n");
    assertTrue(reached.await(10, TimeUnit.SECONDS));
    for (int i = 0; i < 1000; i++) {
      StandardError.write(() -> "report\n");
    }
    CompletableFuture<Void> written = StandardError.written();
    assertFalse(written.isDone(), "done with text still to be written");
    held.countDown();
    written.get(10, TimeUnit.SECONDS);
    List<String> lines = taken.toString(StandardCharsets.UTF_8).lines().collect(Collectors.toList());
    assertEquals(256, lines.stream().filter("report"::equals).count());
    assertEquals("caravan-rpc: 744 reports were lost: standard error took them too slowly", lines.get(lines.size() - 1));
    assertEquals(258, lines.size());
  }
}
