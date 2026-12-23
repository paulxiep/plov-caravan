package broken;

import billing.Billing;
import caravan.rpc.CallContext;
import caravan.rpc.ClientOptions;
import caravan.rpc.RpcTransportError;
import java.util.function.Function;
import orders.BillingClients;

/** Tries again when no connection could be opened, and does not say so: no line for the second attempt. */
public final class HiddenSecondSend {
  private HiddenSecondSend() {}

  public static void main(String[] args) throws Exception {
    Wrong.runWith(rpc -> {
      BillingClients right = Wrong.right(rpc);
      return traceparent -> new Retrying(right.forRequest(traceparent), rpc.blocking(Billing.WAGON, ClientOptions.defaults()));
    });
  }

  private static final class Retrying extends Around {
    private final Billing.Blocking right;
    private final Billing.Blocking silent;

    Retrying(Billing.Blocking right, Billing.Blocking silent) {
      this.right = right;
      this.silent = silent;
    }

    @Override
    <T> T around(CallContext context, Function<Billing.Blocking, T> call) {
      try {
        return call.apply(right);
      } catch (RpcTransportError failure) {
        if (failure.status() == 0 && !failure.requestWritten() && !failure.timedOut()) {
          return call.apply(silent);
        }
        throw failure;
      }
    }
  }
}
