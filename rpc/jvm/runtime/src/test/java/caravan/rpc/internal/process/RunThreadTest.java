package caravan.rpc.internal.process;

import static org.junit.jupiter.api.Assertions.assertDoesNotThrow;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.util.concurrent.CompletableFuture;
import java.util.concurrent.TimeUnit;
import org.junit.jupiter.api.Test;

/** A thread is inside a run while it runs that run's {@code main} or hook, and no other thread is. */
class RunThreadTest {
  @Test
  void aThreadIsInsideOnlyWhileTheBodyRuns() throws Exception {
    RunThread.requireOutside();
    RunThread.inside(() -> {
      IllegalStateException refused = assertThrows(IllegalStateException.class, RunThread::requireOutside);
      assertTrue(refused.getMessage().contains("Start the second run on a thread of its own"), refused.getMessage());
      CompletableFuture.runAsync(RunThread::requireOutside, work -> new Thread(work).start()).get(10, TimeUnit.SECONDS);
    });
    assertDoesNotThrow(RunThread::requireOutside);
  }

  @Test
  void aBodyThatFailsIsLeftToo() {
    assertThrows(java.io.IOException.class, () -> RunThread.inside(() -> {
      throw new java.io.IOException("main failed");
    }));
    assertDoesNotThrow(RunThread::requireOutside);
  }
}
