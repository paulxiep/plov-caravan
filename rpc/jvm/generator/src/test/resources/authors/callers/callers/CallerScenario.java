package callers;

import caravan.rpc.CallContext;
import caravan.rpc.Caravan;
import caravan.rpc.RpcContractError;
import caravan.rpc.RpcError;
import java.util.concurrent.CompletionException;

/** A caller binding's handle: it cannot be provided (see ProvideCaller), and with no peer set its calls find no provider. */
public final class CallerScenario {
  private CallerScenario() {}

  public static String run() {
    Billing billing = Caravan.inProcess().client(Billing.WAGON);
    try {
      billing.charge(CallContext.background(), Billing.ChargeArgs.of("c1", 250)).join();
      return "answered";
    } catch (CompletionException e) {
      RpcContractError refused = (RpcContractError) RpcError.unwrap(e);
      return Billing.WAGON + ": " + refused.code() + " status " + refused.status() + ": " + refused.getMessage();
    }
  }
}
