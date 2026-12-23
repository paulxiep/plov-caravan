package caravan.rpc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.util.Map;
import org.junit.jupiter.api.Test;

/**
 * Many calls that wait for one slot and share one deadline, in a JVM of its own with four processors,
 * each with a function on the call and one on {@code allOf} of it. When a future is done is read by a
 * platform thread that has nothing attached, on {@link System#nanoTime()}.
 *
 * <p>128, 512 and 1,000 calls: every future is done within 200 ms of the deadline. 5,000 calls whose
 * functions on combined futures hold their threads are a load beyond that bound: how late they end is
 * printed, and what is asked of them is that every call ends with the timeout while the functions are still
 * held, and that every function runs, once.
 */
class BurstTest {
  private static Map<String, String> burst(String mode, int calls) throws Exception {
    Map<String, String> facts = HeldCalls.facts(HeldCallbacksMain.class, mode, 4);
    System.out.println(mode + ": " + facts);
    assertEquals("true", facts.get("madeInTime"), "the calls were made too slowly for this case: " + facts);
    assertEquals("true", facts.get("timeouts"), "a call did not end, or not with the timeout: " + facts);
    assertTrue(Integer.parseInt(facts.get("earliest")) >= 0, facts.toString());
    assertEquals(String.valueOf(2 * calls), facts.get("functions"));
    assertEquals("true", facts.get("eachRanOnce"), facts.toString());
    return facts;
  }

  private static void onTime(int calls) throws Exception {
    Map<String, String> facts = burst("burst-" + calls, calls);
    assertTrue(Integer.parseInt(facts.get("latest")) <= 200, facts.get("latest") + " ms after the deadline: " + facts);
  }

  @Test
  void aHundredAndTwentyEightCallsThatEndTogetherAreOnTime() throws Exception {
    onTime(128);
  }

  @Test
  void fiveHundredAndTwelveCallsThatEndTogetherAreOnTime() throws Exception {
    onTime(512);
  }

  @Test
  void aThousandCallsThatEndTogetherAreOnTime() throws Exception {
    onTime(1000);
  }

  @Test
  void fiveThousandCallsWithHeldFunctionsAllEndAndEachFunctionRunsOnce() throws Exception {
    Map<String, String> facts = burst("stress-5000", 5000);
    assertTrue(Integer.parseInt(facts.get("heldThen")) >= 64, "the functions were not held: " + facts);
  }
}
