package broken;

import caravan.rpc.ClientOptions;
import orders.ObservedClients;

/** Where it also serves Billing, calls it over HTTP at its own address: the answers are right, the arrangement is not. */
public final class SelfCall {
  private SelfCall() {}

  public static void main(String[] args) throws Exception {
    String own = System.getenv("CARAVAN_RPC_BIND_ADDR");
    Wrong.runWith(rpc -> own == null ? Wrong.right(rpc) : new ObservedClients(rpc, ClientOptions.defaults().withUrl("http://" + own)));
  }
}
