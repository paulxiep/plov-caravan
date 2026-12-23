package caravan.rpc;

import static org.junit.jupiter.api.Assertions.assertEquals;

import caravan.rpc.internal.http.ReadyMain;
import java.util.Map;
import org.junit.jupiter.api.Test;

/** The first remote calls of a JVM may come together on virtual threads: none of them holds up the one that starts the SDK's threads. */
class FirstCallsTogetherTest {
  @Test
  void callsOnMoreVirtualThreadsThanThereAreCarriersAllGoOn() throws Exception {
    Map<String, String> facts = HeldCalls.facts(ReadyMain.class, "ready");
    boolean virtual = Runtime.version().feature() >= 21;
    assertEquals(Boolean.toString(virtual), facts.get("virtual"));
    if (virtual) {
      assertEquals("true", facts.get("all"), facts.toString());
    }
  }
}
