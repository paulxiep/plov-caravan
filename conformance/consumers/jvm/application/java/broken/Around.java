package broken;

import billing.Billing;
import caravan.rpc.CallContext;
import java.util.function.Function;

/** A Billing that does something around each call; what, is the fault. */
abstract class Around implements Billing.Blocking {
  /** Makes {@code call}, on whichever client, or does not. */
  abstract <T> T around(CallContext context, Function<Billing.Blocking, T> call);

  @Override
  public final Billing.Receipt charge(CallContext context, Billing.ChargeArgs args) {
    return around(context, billing -> billing.charge(context, args));
  }

  @Override
  public final void refund(CallContext context, Billing.RefundArgs args) {
    around(context, billing -> {
      billing.refund(context, args);
      return null;
    });
  }
}
