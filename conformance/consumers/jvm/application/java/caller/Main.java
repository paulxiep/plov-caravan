package caller;

import caravan.rpc.Caravan;
import caravan.rpc.ClientOptions;
import orders.ObservedClients;
import orders.OrdersProgram;

/**
 * The Orders application in a build of its own, which holds no Billing code: its binding was generated with
 * {@code --caller}, and CARAVAN_RPC_PEER_BILLING says where Billing is.
 */
public final class Main {
  private Main() {}

  public static void main(String[] args) throws Exception {
    Caravan rpc = Caravan.create();
    OrdersProgram.run(rpc, new ObservedClients(rpc, ClientOptions.defaults()));
  }
}
