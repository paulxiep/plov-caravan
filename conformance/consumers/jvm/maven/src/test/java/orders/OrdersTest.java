package orders;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertThrows;

import caravan.rpc.CallContext;
import caravan.rpc.Caravan;
import org.junit.jupiter.api.Test;

class OrdersTest {
  private static Caravan rpc() {
    Caravan rpc = Caravan.inProcess();
    rpc.provide(Billing.WAGON, new LedgerBilling());
    return rpc;
  }

  @Test
  void chargesThroughTheGeneratedCallerView() {
    assertEquals("r1 250 EUR, 0 signature bytes, from Java", new Orders(rpc()).charge("c1"));
  }

  @Test
  void aDeclaredErrorKeepsItsDetails() {
    Billing.Blocking blocking = rpc().blocking(Billing.WAGON);
    Billing.CardDeclined declined =
        assertThrows(Billing.CardDeclined.class, () -> blocking.charge(CallContext.background(), Billing.ChargeArgs.of("declined", 1)));
    assertEquals("insufficient funds", declined.details().reason());
  }

  @Test
  void aRefundOfAnUnknownReceiptFailsAsDeclared() {
    Billing.Blocking blocking = rpc().blocking(Billing.WAGON);
    assertThrows(Billing.NotFound.class, () -> blocking.refund(CallContext.background(), Billing.RefundArgs.of("nope")));
  }
}
