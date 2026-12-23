package caravan.rpc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import org.junit.jupiter.api.Test;

/** A call refused at overload was never sent, so an error that says both cannot be made. */
class RpcTransportErrorTest {
  @Test
  void anOverloadedCallHasNoStatusNoCodeNothingWrittenAndNoTimeout() {
    RpcTransportError refused = new RpcTransportError("overloaded: not sent", 0, "", false, false, true, null);
    assertTrue(refused.overloaded());
    assertEquals(0, refused.status());
    assertEquals("", refused.code());
    assertFalse(refused.requestWritten());
    assertFalse(refused.timedOut());
    assertThrows(IllegalArgumentException.class, () -> new RpcTransportError("m", 503, "", false, false, true, null));
    assertThrows(IllegalArgumentException.class, () -> new RpcTransportError("m", 0, "busy", false, false, true, null));
    assertThrows(IllegalArgumentException.class, () -> new RpcTransportError("m", 0, "", true, false, true, null));
    assertThrows(IllegalArgumentException.class, () -> new RpcTransportError("m", 0, "", false, true, true, null));
  }

  @Test
  void anyOtherErrorKeepsWhatItIsGiven() {
    for (RpcTransportError error : new RpcTransportError[] {
        new RpcTransportError("m", 503, "busy", true, true, null), new RpcTransportError("m", 503, "busy", true, true, false, null)}) {
      assertFalse(error.overloaded());
      assertEquals(503, error.status());
      assertEquals("busy", error.code());
      assertTrue(error.requestWritten());
      assertTrue(error.timedOut());
    }
  }
}
