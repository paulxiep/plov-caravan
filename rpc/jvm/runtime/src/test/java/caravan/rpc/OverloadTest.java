package caravan.rpc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.util.Map;
import org.junit.jupiter.api.Test;

/**
 * A new remote call is refused at once, by any {@link Caravan} of the JVM, when functions on combined
 * futures hold every thread there is for them and more wait, or when more than 10,000 callbacks have
 * waited over a second: {@link RpcTransportError#overloaded()}, nothing sent, no attempt, and no
 * provider of this process called instead. A call whose deadline has passed when it is made ends with
 * the timeout all the same. Threads held while nothing waits are no overload. Once the
 * functions end, each has run once and calls are taken again. Each case is one of {@link
 * OverloadMain}, in a JVM of its own.
 */
class OverloadTest {
  private static final String REFUSED = "overloaded:true,prefix:true,status:0,code:,written:false,timedOut:false";
  private static final String PAST = "overloaded:false,prefix:false,status:0,code:,written:false,timedOut:true";

  private static void refusedThenTaken(Map<String, String> facts, int fewestWaiting) {
    assertEquals(REFUSED, facts.get("same"), "a call of the same runtime: " + facts);
    assertEquals(PAST, facts.get("past"), "a call whose deadline had passed: " + facts);
    assertEquals(REFUSED, facts.get("other"), "a call of another runtime: " + facts);
    assertTrue(Integer.parseInt(facts.get("waiting")) >= fewestWaiting, "too few functions waited: " + facts);
    assertEquals("0", facts.get("attempts"), facts.toString());
    assertEquals("0", facts.get("connections"), facts.toString());
    assertEquals("0", facts.get("providerRuns"), facts.toString());
    assertEquals("true", facts.get("eachRanOnce"), facts.toString());
    assertEquals("answered", facts.get("afterwards"), facts.toString());
    assertEquals("1", facts.get("attemptsAfterwards"), facts.toString());
  }

  @Test
  void callsAreRefusedWhileFunctionsOnCombinedFuturesHoldEveryThread() throws Exception {
    Map<String, String> facts = HeldCalls.facts(OverloadMain.class, "combined");
    assertTrue(Integer.parseInt(facts.get("begun")) >= 64, facts.toString());
    refusedThenTaken(facts, 1);
  }

  @Test
  void callsAreRefusedWhileTenThousandCallbacksHaveWaitedOverASecond() throws Exception {
    Map<String, String> facts = HeldCalls.facts(OverloadMain.class, "callbacks");
    assertEquals("true", facts.get("madeInTime"), "the calls were made too slowly for this case: " + facts);
    refusedThenTaken(facts, 10_000);
  }

  @Test
  void threadsHeldWhileNothingWaitsAreNoOverload() throws Exception {
    Map<String, String> facts = HeldCalls.facts(OverloadMain.class, "none-waiting");
    assertEquals("64", facts.get("begun"), facts.toString());
    assertEquals("caravan-rpc-http-combined", facts.get("threads"), facts.toString());
    assertEquals("answered", facts.get("next"), facts.toString());
    assertEquals("1", facts.get("attempts"), facts.toString());
    assertEquals("64", facts.get("stillHeld"), facts.toString());
    assertEquals("true", facts.get("eachRanOnce"), facts.toString());
  }
}
