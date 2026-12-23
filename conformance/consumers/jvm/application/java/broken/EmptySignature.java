package broken;

import billing.Billing;
import caravan.rpc.CallContext;

/** Sends the signature as empty when there is none, where the right application leaves it to Billing's default. */
public final class EmptySignature {
  private EmptySignature() {}

  public static void main(String[] args) throws Exception {
    Wrong.run(Explicit::new);
  }

  private record Explicit(Billing.Blocking right) implements Billing.Blocking {
    @Override
    public Billing.Receipt charge(CallContext context, Billing.ChargeArgs args) {
      return right.charge(context, args.signature().isPresent() ? args : args.withSignature(new byte[0]));
    }

    @Override
    public void refund(CallContext context, Billing.RefundArgs args) {
      right.refund(context, args);
    }
  }
}
