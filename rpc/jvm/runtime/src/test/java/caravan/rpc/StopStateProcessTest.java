package caravan.rpc;

import static caravan.rpc.ChildServer.freePort;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.io.IOException;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.concurrent.TimeUnit;
import org.junit.jupiter.api.Test;

/**
 * Several servers, runs and start-ups in one process ({@code wire/startup-v2.md} §9), under the real
 * launcher with real signals ({@link StopStateMain}): what belongs to one run stays with it, what is
 * announced is so, and the end waits a bounded time in all.
 */
class StopStateProcessTest {
  private static final int WAIT = 30;

  private static ChildJvm start(List<String> options, Object... words) throws IOException {
    List<String> args = new ArrayList<>();
    for (Object word : words) {
      args.add(word.toString());
    }
    return ChildJvm.start(options, StopStateMain.class, args, Map.of());
  }

  @Test
  void aRunThatFailedToStartLeavesNothingForTheNext() throws Exception {
    try (ChildJvm child = start(List.of(), "again", freePort(), freePort())) {
      child.await("first run threw not up yet"::equals, WAIT);
      child.await("second running"::equals, WAIT);
      child.signal("TERM");
      child.await("second interrupted"::equals, WAIT);
      // Only the first run asked to be waited for, and the second main never returns.
      assertEquals(0, child.exit(WAIT), child.out + " " + child.err);
      assertTrue(child.out.contains("callback of the second run"), child.out.toString());
      assertFalse(child.out.contains("callback of the first run"), child.out.toString());
    }
  }

  @Test
  void aStopDealsWithEveryRunThereIs() throws Exception {
    try (ChildJvm child = start(List.of(), "two-runs", freePort(), freePort())) {
      child.await("first running"::equals, WAIT);
      child.await("second running"::equals, WAIT);
      child.signal("TERM");
      for (String line : List.of("first interrupted", "second interrupted", "callback of the first run", "callback of the second run")) {
        child.await(line::equals, WAIT);
      }
      child.send("main-return");
      assertEquals(0, child.exit(WAIT), child.out + " " + child.err);
      assertTrue(child.out.contains("first finished"), "the run that asked was not waited for: " + child.out);
    }
  }

  @Test
  void stoppingIsTrueOnlyOnceEveryServerRefusesCalls() throws Exception {
    for (int idle : List.of(0, 400)) {
      try (ChildJvm child = start(List.of(), "stopping", freePort(), freePort(), idle)) {
        assertEquals("answers before [200, 200]", child.await(l -> l.startsWith("answers before "), WAIT));
        child.signal("TERM");
        String answers = child.await(l -> l.startsWith("answers once stopping "), WAIT);
        System.out.println("STOPPING with " + idle + " idle connections: " + answers);
        assertFalse(answers.contains("200"), "a server still served once stopping() was true: " + answers);
        assertEquals(0, child.exit(WAIT), child.out + " " + child.err);
      }
    }
  }

  @Test
  void aFailedStartIsThrownOnceItsPortIsFree() throws Exception {
    int times = 150;
    try (ChildJvm child = start(List.of(), "rebind", freePort(), times)) {
      assertEquals(0, child.exit(120), child.out + " " + child.err);
      System.out.println("REBIND " + child.out);
      assertEquals(List.of("free at once: in code " + times + ", by run " + times + " of " + times), child.out);
    }
  }

  @Test
  void aReportWhoseCausesGoRoundEndsAndTheNextFollows() throws Exception {
    try (ChildJvm child = start(List.of("-Xmx64m"), "cycle", freePort())) {
      child.await("answered cycle 200"::equals, WAIT);
      child.await("answered plain 200"::equals, WAIT);
      long until = System.nanoTime() + TimeUnit.SECONDS.toNanos(15);
      String last = "caravan-rpc: reported: java.lang.IllegalStateException: failed: plain";
      while (!child.err.contains(last) && System.nanoTime() < until) {
        Thread.sleep(5);
      }
      assertEquals(List.of("caravan-rpc: reported: java.lang.IllegalStateException: failed: cycle", "  caused by: java.lang.Exception: first of the cycle",
          "  caused by: java.lang.Exception: second of the cycle", last), child.err.stream().limit(10).collect(java.util.stream.Collectors.toList()));
      child.signal("TERM");
      assertEquals(0, child.exit(WAIT), child.out.toString());
    }
  }

  @Test
  void theReportsOfSeveralRuntimesHaveOneBoundAtTheExit() throws Exception {
    try (ChildJvm child = start(List.of(), "stuck", freePort(), freePort(), freePort())) {
      child.await("stuck"::equals, WAIT);
      long sent = System.nanoTime();
      child.signal("TERM");
      int status = child.exit(WAIT);
      long ms = TimeUnit.NANOSECONDS.toMillis(System.nanoTime() - sent);
      System.out.println("STUCK-REPORTS exit " + status + " after " + ms + " ms with three runtimes' reports stuck (the flush takes 1000 ms in all; bound 2500 ms)");
      assertEquals(0, status);
      assertTrue(ms >= 900 && ms < 2500, "took " + ms + " ms");
    }
  }

  @Test
  void aStandardErrorThatTakesNothingOrThrowsHoldsUpNoStop() throws Exception {
    for (String log : List.of("stuck-log", "throwing-log")) {
      try (ChildJvm child = start(List.of(), log, freePort())) {
        child.await("running"::equals, WAIT);
        long sent = System.nanoTime();
        child.signal("TERM");
        int status = child.exit(WAIT);
        long ms = TimeUnit.NANOSECONDS.toMillis(System.nanoTime() - sent);
        System.out.println("LOG " + log + " exit " + status + " after " + ms + " ms (what is still to be written has 1000 ms; bound 2500 ms)");
        assertEquals(1, status, "main was waited for and failed: " + child.out);
        assertTrue(ms < 2500, "took " + ms + " ms");
      }
    }
  }

  @Test
  void theReportOfAServerClosedBeforeTheStopIsWritten() throws Exception {
    try (ChildJvm child = start(List.of(), "closed-report", freePort(), freePort())) {
      assertEquals(0, child.exit(WAIT), child.out + " " + child.err);
      assertEquals(List.of("caravan-rpc: reported: java.lang.IllegalStateException: failed: plain"), child.err);
    }
  }

  @Test
  void aFailureThatCannotDescribeItselfIsOneLine() throws Exception {
    for (Map.Entry<String, String> how : Map.of("cause", ": speechless", "text", "").entrySet()) {
      try (ChildJvm child = start(List.of(), "speechless", freePort(), how.getKey())) {
        assertEquals(1, child.exit(WAIT), child.out + " " + child.err);
        assertEquals(List.of("caravan-rpc: main failed: caravan.rpc.StopStateMain$Speechless" + how.getValue()), child.err);
      }
    }
  }

  @Test
  void whatAnApplicationAttachedToTheEndHoldsUpNoStop() throws Exception {
    try (ChildJvm child = start(List.of(), "waiter", freePort())) {
      child.await("running"::equals, WAIT);
      child.signal("TERM");
      child.await("attached"::equals, WAIT);
      child.send("release-held");
      assertEquals(0, child.exit(WAIT), child.out + " " + child.err);
    }
  }

  @Test
  void theJvmGoesOnUntilMainHasEndedAfterAFailedStart() throws Exception {
    try (ChildJvm child = start(List.of(), "cleaning", freePort())) {
      child.await("main interrupted"::equals, WAIT);
      child.send("main-may-go");
      assertFalse(child.process.waitFor(1, TimeUnit.SECONDS), "the JVM ended with main still cleaning up");
      child.send("go-on");
      assertEquals(0, child.exit(WAIT), child.out + " " + child.err);
      assertTrue(child.out.contains("cleaned up"), child.out.toString());
    }
  }

  @Test
  void aStartWithoutItsThreadsLeavesNothingOpenOrHeld() throws Exception {
    try (ChildJvm child = start(List.of(), "no-thread", freePort())) {
      assertEquals(0, child.exit(WAIT), child.out + " " + child.err);
      String threw = "threw unable to create native thread port-free=true not held";
      assertEquals(List.of(threw, threw), child.out);
    }
  }

  @Test
  void aStopThatIsDecidedBeginsWhenNoThreadCanBeMadeAnyMore() throws Exception {
    for (Map.Entry<String, Integer> how : Map.of("return", 0, "throw", 1, "drain", 0).entrySet()) {
      try (ChildJvm child = start(List.of(), "last-thread", freePort(), how.getKey())) {
        assertEquals(how.getValue(), child.exit(WAIT), how + " " + child.out + " " + child.err);
        assertEquals(how.getKey().equals("drain") ? List.of() : List.of("callback"), child.out, how + " " + child.err);
        assertEquals(how.getValue() == 0, child.err.isEmpty(), how + " " + child.err);
      }
    }
  }

  @Test
  void theJvmStaysForTheStopThatAFailingMainOnADaemonThreadDecides() throws Exception {
    try (ChildJvm child = start(List.of(), "daemon", freePort())) {
      assertEquals(1, child.exit(WAIT), "the JVM ended before the stop: " + child.out + " " + child.err);
      assertEquals(List.of("callback"), child.out);
      assertTrue(child.err.contains("caravan-rpc: main failed: java.lang.IllegalStateException: main failed"), child.err.toString());
    }
  }
}
