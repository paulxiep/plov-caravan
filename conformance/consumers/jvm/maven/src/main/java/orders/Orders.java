package orders;

import caravan.rpc.CallContext;
import caravan.rpc.Caravan;

/** The caller: Orders asks Billing for a charge and a refund, in this process. */
final class Orders {
  private final Billing billing;

  Orders(Caravan rpc) {
    this.billing = rpc.client(Billing.WAGON);
  }

  /** Charges 250 cents and gives the receipt's line. */
  String charge(String customer) {
    Billing.Receipt receipt = billing.charge(CallContext.background(), Billing.ChargeArgs.of(customer, 250)).join();
    return receipt.id() + " " + receipt.amountCents() + " " + receipt.note();
  }

  void refund(String receiptId) {
    billing.refund(CallContext.background(), Billing.RefundArgs.of(receiptId)).join();
  }
}
