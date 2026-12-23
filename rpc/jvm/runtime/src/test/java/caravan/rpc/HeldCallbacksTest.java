package caravan.rpc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;

/**
 * A remote call's own future completes within 200 ms of its deadline while the application's
 * functions hold every thread that runs them, and on Java 21 and later every carrier computes: with
 * the functions attached to combined futures, to the calls themselves, or both. Threads that wait for
 * a call go on in the same time. Every function runs once, on neither the timer nor the thread that
 * ends calls. Each case is one of {@link HeldCallbacksMain}, in a JVM of its own.
 */
class HeldCallbacksTest {
  private static final int BOUND_MS = 200;

  private static int number(Map<String, String> facts, String name) {
    return Integer.parseInt(facts.get(name));
  }

  private static void onTime(Map<String, String> facts, String name) {
    int ms = number(facts, name);
    assertTrue(ms <= BOUND_MS, name + ": " + ms + " ms after the deadline: " + facts);
  }

  /** The functions ran on neither of the threads that serve every call, nor on one that waits for a call. */
  private static void keptOff(Map<String, String> facts) {
    for (String thread : facts.get("threads").split(",")) {
      assertFalse(List.of("caravan-rpc-http-timer", "caravan-rpc-http-ending", "waiter").contains(thread), "a function ran on " + thread + ": " + facts);
    }
  }

  /** The calls' deadlines are kept although at most half of the functions have begun. */
  private static void deadlinesAreKept(String mode, int functions) throws Exception {
    Map<String, String> facts = HeldCalls.facts(HeldCallbacksMain.class, mode);
    assertEquals("true", facts.get("madeInTime"), "the calls were made too slowly for this case: " + facts);
    assertEquals(functions, number(facts, "functions"));
    onTime(facts, "latest");
    onTime(facts, "latestWaiter");
    assertTrue(number(facts, "earliest") >= 0, facts.toString());
    assertEquals("true", facts.get("timeouts"), facts.toString());
    assertTrue(number(facts, "begunByThen") <= functions / 2, "too few functions waited: " + facts);
    assertTrue(number(facts, "heldAtRelease") >= 64, facts.toString());
    assertEquals("true", facts.get("eachRanOnce"), facts.toString());
    keptOff(facts);
  }

  @Test
  void deadlinesAreKeptBesideFunctionsHeldOnCombinedFutures() throws Exception {
    deadlinesAreKept("combined", 200);
  }

  @Test
  void deadlinesAreKeptBesideFunctionsHeldOnTheCalls() throws Exception {
    deadlinesAreKept("callbacks", 200);
  }

  @Test
  void deadlinesAreKeptBesideBothKindsAndCallsWithNone() throws Exception {
    deadlinesAreKept("mixed", 400);
  }

  private static void theTimeoutShows(Map<String, String> facts) {
    assertEquals("true", facts.get("madeInTime"), "the calls were made too slowly for this case: " + facts);
    onTime(facts, "latest");
    assertEquals("10", facts.get("asked"));
    assertEquals("[]", facts.get("wrong"), facts.toString());
    onTime(facts, "askedByMs");
    assertEquals("true", facts.get("eachRanOnce"), facts.toString());
  }

  private static void theTimeoutShowsInStagesAttachedBefore(Map<String, String> facts) {
    for (String stage : facts.get("before").split(",")) {
      String ms = stage.substring(stage.indexOf(':') + 1);
      assertTrue(ms.matches("\\d+") && Integer.parseInt(ms) <= BOUND_MS, "attached before the timeout, " + stage + ": " + facts);
    }
  }

  /** With 64 functions of each kind held, and none waiting for a thread. */
  @Test
  void everythingAskedOfAnEndedCallShowsTheTimeoutWhileThreadsAreHeld() throws Exception {
    Map<String, String> facts = HeldCalls.facts(HeldCallbacksMain.class, "state");
    assertEquals("0", facts.get("waitingFunctions"), facts.toString());
    theTimeoutShows(facts);
    theTimeoutShowsInStagesAttachedBefore(facts);
  }

  /**
   * With 300 functions of each kind, most of them waiting for a thread. The call and all that is asked of it afterwards is on
   * time. A stage attached before is one more function that waits, as nothing tells it from the application's: it ends once
   * there are threads.
   */
  @Test
  void everythingAskedOfAnEndedCallShowsTheTimeoutWhileFunctionsWait() throws Exception {
    Map<String, String> facts = HeldCalls.facts(HeldCallbacksMain.class, "state-waiting");
    assertTrue(number(facts, "waitingFunctions") > 300, facts.toString());
    theTimeoutShows(facts);
    for (String stage : facts.get("beforeAfterRelease").split(",")) {
      assertTrue(stage.matches("\\w+:\\d+"), "attached before the timeout, " + stage + ": " + facts);
    }
  }

  @Test
  void oneFunctionHeldOnACombinedFutureDelaysNothingElseOfItsCall() throws Exception {
    Map<String, String> facts = HeldCalls.facts(HeldCallbacksMain.class, "one");
    for (String round : List.of("free", "freeLateWaiter", "computing", "computingLateWaiter")) {
      assertEquals("1", facts.get(round + "Held"), facts.toString());
      onTime(facts, round + "Latest");
      assertFalse(facts.get(round).contains("wrong"), facts.toString());
    }
    keptOff(facts);
  }

  /** One after another, each would keep the next from beginning until it is helped; so ever more threads help. */
  @Test
  void manyFunctionsHeldOnOneCallAllBeginSoon() throws Exception {
    Map<String, String> facts = HeldCalls.facts(HeldCallbacksMain.class, "many-on-one");
    onTime(facts, "latest");
    assertEquals("60", facts.get("begun"), facts.toString());
    assertTrue(number(facts, "copy") <= 1000, facts.toString());
    assertEquals("true", facts.get("eachRanOnce"), facts.toString());
  }

  @Test
  void functionsThatCallAgainAndWaitAllEnd() throws Exception {
    Map<String, String> facts = HeldCalls.facts(HeldCallbacksMain.class, "again");
    assertEquals("true", facts.get("eachRanOnce"), facts.toString());
    assertEquals("100", facts.get("ended"));
    assertEquals("100", facts.get("timedOut"), facts.toString());
    keptOff(facts);
  }

  /** As before, on combined futures: while they hold every thread and more wait, the calls they make are refused. */
  @Test
  void functionsOnCombinedFuturesThatCallAgainAndWaitAllEnd() throws Exception {
    Map<String, String> facts = HeldCalls.facts(HeldCallbacksMain.class, "again-combined");
    assertEquals("true", facts.get("eachRanOnce"), facts.toString());
    assertEquals("100", facts.get("ended"));
    assertEquals(100, number(facts, "timedOut") + number(facts, "refused"), facts.toString());
    keptOff(facts);
  }
}
