package broken;

import billing.Billing;
import caravan.rpc.ClientOptions;

/** SelfCall, and it does not say so: no line for the attempt. */
public final class HiddenSelfCall {
  private HiddenSelfCall() {}

  public static void main(String[] args) throws Exception {
    String own = System.getenv("CARAVAN_RPC_BIND_ADDR");
    Wrong.runWith(rpc -> own == null ? Wrong.right(rpc) : traceparent -> rpc.blocking(Billing.WAGON, ClientOptions.defaults().withUrl("http://" + own)));
  }
}
