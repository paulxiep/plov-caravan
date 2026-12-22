package application;

import billing.Billing;
import caravan.rpc.Caravan;
import caravan.rpc.ClientOptions;
import ledger.LedgerBilling;
import orders.ObservedClients;
import orders.OrdersProgram;

/**
 * The Orders application and the Billing service it uses, in one program.
 *
 * <p>With no settings, one process does everything. The same program started twice is two services: one with
 * CARAVAN_RPC_ROLE=serve:Billing, one with CARAVAN_RPC_PEER_BILLING set to the address of the first, both with the same
 * CARAVAN_RPC_SHARED_SECRET. LedgerBilling is written in Java and in Scala; the build decides which one this is.
 */
public final class Main {
  private Main() {}

  public static void main(String[] args) throws Exception {
    Caravan rpc = Caravan.create();
    rpc.provide(Billing.WAGON, new LedgerBilling());
    OrdersProgram.run(rpc, new ObservedClients(rpc, ClientOptions.defaults()));
  }
}
