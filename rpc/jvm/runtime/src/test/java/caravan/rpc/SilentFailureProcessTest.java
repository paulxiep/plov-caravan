package caravan.rpc;

import static caravan.rpc.ChildServer.freePort;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.io.IOException;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.concurrent.TimeUnit;
import org.junit.jupiter.api.Test;

/**
 * An application's exceptions that do not answer, and a standard error that takes nothing ({@code
 * wire/startup-v2.md} §9.2), under the real launcher with real signals ({@link SilentFailureMain}):
 * neither holds up a stop, and neither changes what main's end means.
 */
class SilentFailureProcessTest {
  private static final int WAIT = 30;
  private static final String FAILED = "caravan-rpc: main failed: caravan.rpc.SilentFailureMain$Silent";

  private static ChildJvm start(List<String> options, Object... words) throws IOException {
    List<String> args = new ArrayList<>();
    for (Object word : words) {
      args.add(word.toString());
    }
    return ChildJvm.start(options, SilentFailureMain.class, args, Map.of());
  }

  /** The exit's status, within the time a stop has in all once there is nothing to wait for; {@code since} is before that. */
  private static int exitInTime(ChildJvm child, String what, long since) throws InterruptedException {
    int status = child.exit(WAIT);
    long ms = TimeUnit.NANOSECONDS.toMillis(System.nanoTime() - since);
    System.out.println("SILENT-PROCESS " + what + ": exit " + status + " after " + ms + " ms (1000 ms in all; bound 2500 ms) " + child.err);
    assertTrue(ms < 2500, what + " took " + ms + " ms");
    return status;
  }

  /** Runs {@code mode} until it is stopped by {@code TERM}, or by main on the word {@code throw}. */
  private static ChildJvm stopped(String mode, boolean byMain, int status) throws Exception {
    try (ChildJvm child = start(List.of(), mode, freePort())) {
      child.await("running"::equals, WAIT);
      long since = System.nanoTime();
      if (byMain) {
        child.send("throw");
      } else {
        child.signal("TERM");
      }
      assertEquals(status, exitInTime(child, mode, since), child.out + " " + child.err);
      return child;
    }
  }

  @Test
  void aMessageThatNeverComesHoldsUpNoStop() throws Exception {
    assertTrue(stopped("callback", false, 0).out.contains("next callback"), "the next callback did not run");
    stopped("main", true, 1);
    stopped("waited", false, 1);
  }

  @Test
  void aCauseThatNeverComesIsAFailureOfMainAndOneRecord() throws Exception {
    assertEquals(List.of(FAILED), stopped("waited-cause", false, 1).err);
  }

  @Test
  void aSignalAfterMainThrewMakesNoSuccessOfIt() throws Exception {
    try (ChildJvm child = start(List.of(), "outcome", freePort())) {
      child.await("running"::equals, WAIT);
      child.await("admitted"::equals, WAIT);
      child.send("throw");
      child.await("asked for its cause"::equals, WAIT);
      child.signal("TERM");
      child.await("TERM delivered"::equals, WAIT);
      // The drain has begun, and waits for the held call; the exception has not answered yet.
      child.await("callback draining=true"::equals, WAIT);
      child.send("answer");
      long until = System.nanoTime() + TimeUnit.SECONDS.toNanos(WAIT);
      while (child.err.stream().noneMatch((FAILED + ": silent")::equals) && System.nanoTime() < until) {
        Thread.sleep(5);
      }
      child.send("release-held");
      assertEquals(1, child.exit(WAIT), child.out + " " + child.err);
      assertEquals(1, child.err.stream().filter(l -> l.startsWith("caravan-rpc: ")).count(), child.err.toString());
      assertTrue(child.err.contains(FAILED + ": silent"), child.err.toString());
    }
  }

  @Test
  void aFloodOfReportsOnAStuckStandardErrorIsBoundedAndHoldsUpNoStop() throws Exception {
    int calls = 2000;
    // The reports of all the calls would take 200 MB.
    try (ChildJvm child = start(List.of("-Xmx96m"), "flood", freePort(), calls)) {
      assertEquals("answered " + calls, child.await(l -> l.startsWith("answered "), 60));
      long since = System.nanoTime();
      child.signal("TERM");
      assertEquals(0, exitInTime(child, "flood", since), child.out.toString());
    }
  }
}
