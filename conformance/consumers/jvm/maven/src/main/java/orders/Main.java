package orders;

import caravan.rpc.Caravan;

/** Provides Billing in this process, has Orders call it, and prints one line for the scenario to check. */
public final class Main {
  private Main() {}

  public static void main(String[] args) {
    Caravan rpc = Caravan.inProcess();
    rpc.provide(Billing.WAGON, new LedgerBilling());
    Orders orders = new Orders(rpc);
    String line = orders.charge("c1");
    orders.refund("r1");
    System.out.println("maven consumer: Orders called Billing: charge answered " + line + "; refunded r1");
  }
}
