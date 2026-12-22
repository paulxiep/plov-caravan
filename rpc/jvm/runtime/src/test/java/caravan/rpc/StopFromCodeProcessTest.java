package caravan.rpc;

import static caravan.rpc.ChildServer.freePort;
import static caravan.rpc.ChildServer.noRefusalLine;
import static caravan.rpc.ChildServer.serving;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.io.IOException;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.TreeMap;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.Future;
import java.util.concurrent.TimeUnit;
import org.junit.jupiter.api.Test;

/**
 * What it means that the application ends the role's server itself ({@code wire/startup-v2.md}
 * §9.2), under the real launcher with real signals ({@link StopFromCodeMain}): beside {@code main}
 * the server alone ends, and without {@code main} the process does.
 */
class StopFromCodeProcessTest {
  private static final int WAIT = 30;
  /** How often a case whose steps run on several threads is repeated: before, one order in a few gave another outcome. */
  private static final int REPEATS = 30;
  private static final List<String> HOW = List.of("close", "drain");
  private static final String HOOK_FAILED = "caravan-rpc: the before-ready hook failed after its server had begun to stop: java.lang.IllegalStateException: the hook failed";
  private static final String MAIN_FAILED = "caravan-rpc: main failed: java.lang.IllegalStateException: clean-up failed";

  private static ChildJvm start(String role, String... words) throws IOException {
    return ChildJvm.start(List.of(), StopFromCodeMain.class, List.of(words), serving(role, freePort()));
  }

  /** Runs the case {@link #REPEATS} times, a few processes at once, and counts how each ended: its status and whether {@code logged} was written. */
  private static Map<String, Integer> outcomes(String logged, String role, String... words) throws Exception {
    Map<String, Integer> out = new TreeMap<>();
    ExecutorService several = Executors.newFixedThreadPool(4);
    try {
      List<Future<String>> each = new ArrayList<>();
      for (int i = 0; i < REPEATS; i++) {
        each.add(several.submit(() -> {
          try (ChildJvm child = start(role, words)) {
            return "exit " + child.exit(WAIT) + " logged=" + child.err.contains(logged);
          }
        }));
      }
      for (Future<String> one : each) {
        out.merge(one.get(WAIT * REPEATS, TimeUnit.SECONDS), 1, Integer::sum);
      }
    } finally {
      several.shutdownNow();
    }
    System.out.println("FROM-CODE " + role + " " + String.join(" ", words) + ": " + out);
    return out;
  }

  // ----- main+serve: the server alone ends -----

  /** {@code main} has ended its server, which stopped nothing else. */
  private static void goesOnWithoutItsServer(ChildJvm child) throws InterruptedException {
    assertEquals("server-ended stopping=false sdk-handles-term=true", child.await(l -> l.startsWith("server-ended "), WAIT));
    assertFalse(child.out.stream().anyMatch(l -> l.startsWith("callback ")), "a stop callback ran: " + child.out);
  }

  @Test
  void aSignalAfterTheServersEndIsTheFirstAndInterruptsMain() throws Exception {
    for (String how : HOW) {
      try (ChildJvm child = start("main+serve:", "main", how, "wait")) {
        goesOnWithoutItsServer(child);
        child.signal("TERM");
        assertEquals("interrupted stopping=true", child.await(l -> l.startsWith("interrupted "), WAIT));
        assertEquals(0, child.exit(WAIT), how + " " + child.out + " " + child.err);
        assertEquals(1, child.out.stream().filter("callback stopping=true"::equals).count(), how + " " + child.out);
        assertTrue(child.err.isEmpty(), child.err.toString());
      }
    }
  }

  @Test
  void aMainThatAskedIsStillWaitedForAfterTheServersEnd() throws Exception {
    for (String how : HOW) {
      try (ChildJvm child = start("main+serve:", "main", how, "asks")) {
        goesOnWithoutItsServer(child);
        child.signal("TERM");
        child.await("interrupted stopping=true"::equals, WAIT);
        child.await("callback stopping=true"::equals, WAIT);
        child.send("main-return");
        assertEquals(0, child.exit(WAIT), how + " " + child.out + " " + child.err);
        assertTrue(child.out.contains("main-finished"), how + " main was not waited for: " + child.out);
      }
    }
  }

  @Test
  void theSecondSignalAfterTheServersEndHalts() throws Exception {
    for (String how : HOW) {
      try (ChildJvm child = start("main+serve:", "main", how, "asks")) {
        goesOnWithoutItsServer(child);
        child.signal("TERM");
        child.await("interrupted stopping=true"::equals, WAIT);
        child.signal("TERM");
        assertEquals(143, child.exit(WAIT), how + " " + child.out + " " + child.err);
      }
    }
  }

  @Test
  void theOutcomeOfMainDecidesTheStatusAfterTheServersEnd() throws Exception {
    for (String how : HOW) {
      assertEquals(Map.of("exit 1 logged=true", REPEATS), outcomes(MAIN_FAILED, "main+serve:", "main", how, "throw"));
      try (ChildJvm child = start("main+serve:", "main", how, "return")) {
        assertEquals(0, child.exit(WAIT), how + " " + child.out + " " + child.err);
        noRefusalLine(child);
      }
    }
  }

  @Test
  void aHookThatEndsItsServerAndThrowsIsLoggedAndMainDecides() throws Exception {
    for (String how : HOW) {
      for (Map.Entry<String, Integer> end : Map.of("return", 0, "throw", 1).entrySet()) {
        try (ChildJvm child = start("main+serve:", "hook", how, end.getKey())) {
          child.await("main-entered"::equals, WAIT);
          child.await("main-goes-on stopping=false"::equals, WAIT);
          assertEquals(end.getValue(), child.exit(WAIT), how + " " + child.out + " " + child.err);
          assertTrue(child.err.contains(HOOK_FAILED), how + " " + child.err);
          assertEquals(end.getValue() == 1, child.err.contains(MAIN_FAILED), how + " " + child.err);
        }
      }
    }
  }

  @Test
  void theJvmGoesOnWithMainWhateverThreadItRunsOn() throws Exception {
    // Virtual threads are the JVM's from 21.
    for (String thread : Runtime.version().feature() >= 21 ? List.of("daemon", "virtual") : List.of("daemon")) {
      for (String how : HOW) {
        try (ChildJvm child = start("main+serve:", thread, how, "throw")) {
          child.await("server-ended"::equals, WAIT);
          assertFalse(child.process.waitFor(1, TimeUnit.SECONDS), thread + " " + how + ": the JVM ended with main still running");
          child.send("go-on");
          assertEquals(1, child.exit(WAIT), thread + " " + how + " " + child.out + " " + child.err);
          assertTrue(child.err.contains(MAIN_FAILED), child.err.toString());
        }
      }
    }
  }

  // ----- serve: the server is all the process does -----

  @Test
  void aHookThatEndsTheOnlyServerAndThrowsHasEndedTheProcessWithZero() throws Exception {
    for (String how : HOW) {
      assertEquals(Map.of("exit 0 logged=true", REPEATS), outcomes(HOOK_FAILED, "serve:", "hook", how, "return"));
    }
  }
}
