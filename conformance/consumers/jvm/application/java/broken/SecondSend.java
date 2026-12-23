package broken;

import billing.Billing;
import caravan.rpc.CallContext;
import caravan.rpc.RpcTransportError;
import java.util.function.Function;

/**
 * Calls again, under the same trace, when the reply was lost: the request had been written, no head of an answer came,
 * and the deadline had not passed. The answer is the expected 502, but Billing has run twice.
 */
public final class SecondSend {
  private SecondSend() {}

  public static void main(String[] args) throws Exception {
    Wrong.run(Resending::new);
  }

  private static final class Resending extends Around {
    private final Billing.Blocking right;

    Resending(Billing.Blocking right) {
      this.right = right;
    }

    @Override
    <T> T around(CallContext context, Function<Billing.Blocking, T> call) {
      try {
        return call.apply(right);
      } catch (RpcTransportError failure) {
        if (failure.requestWritten() && failure.status() == 0 && !failure.timedOut()) {
          return call.apply(right);
        }
        throw failure;
      }
    }
  }
}
