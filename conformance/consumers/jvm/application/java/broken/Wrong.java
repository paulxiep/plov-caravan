package broken;

import billing.Billing;
import caravan.rpc.Caravan;
import caravan.rpc.ClientOptions;
import java.util.function.Function;
import java.util.function.UnaryOperator;
import ledger.LedgerBilling;
import orders.BillingClients;
import orders.ObservedClients;
import orders.OrdersProgram;

/**
 * The application of {@code application.Main} with one thing wrong, for the controls of arrangements.sh: each program
 * beside this class is one that a check of the arrangements must refuse, and for that reason only.
 */
final class Wrong {
  private Wrong() {}

  /** Runs the application with the clients {@code clients} makes. */
  static void runWith(Function<Caravan, BillingClients> clients) throws Exception {
    Caravan rpc = Caravan.create();
    rpc.provide(Billing.WAGON, new LedgerBilling());
    OrdersProgram.run(rpc, clients.apply(rpc));
  }

  /** Runs the application with {@code fault} around each of the right clients. */
  static void run(UnaryOperator<Billing.Blocking> fault) throws Exception {
    runWith(rpc -> {
      BillingClients right = right(rpc);
      return traceparent -> fault.apply(right.forRequest(traceparent));
    });
  }

  /** The clients of the right application. */
  static BillingClients right(Caravan rpc) {
    return new ObservedClients(rpc, ClientOptions.defaults());
  }
}
