package broken;

import billing.Billing;
import caravan.rpc.CallContext;
import caravan.rpc.RpcTransportError;
import java.util.function.Function;

/** Takes a 503 for Billing declining the card, though the 503 is a proxy's and Billing was never asked. */
public final class TrustsProxy {
  private TrustsProxy() {}

  public static void main(String[] args) throws Exception {
    Wrong.run(Trusting::new);
  }

  private static final class Trusting extends Around {
    private final Billing.Blocking right;

    Trusting(Billing.Blocking right) {
      this.right = right;
    }

    @Override
    <T> T around(CallContext context, Function<Billing.Blocking, T> call) {
      try {
        return call.apply(right);
      } catch (RpcTransportError failure) {
        if (failure.status() == 503) {
          throw new Billing.CardDeclined("the card was declined", new Billing.Decline("the answer said 503"));
        }
        throw failure;
      }
    }
  }
}
