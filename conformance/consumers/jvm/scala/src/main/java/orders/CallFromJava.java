package orders;

import caravan.rpc.CallContext;
import caravan.rpc.Caravan;
import caravan.rpc.ClientOptions;

/** Java calls the Scala provider through the generated caller view, in process. */
public final class CallFromJava {
  private CallFromJava() {}

  public static void main(String[] args) {
    Caravan rpc = Caravan.inProcess();
    rpc.provide(Billing.WAGON, new LedgerBilling());
    Billing billing = rpc.client(Billing.WAGON);
    CallContext ctx = CallContext.background();
    Billing.Receipt receipt = billing.charge(ctx, Billing.ChargeArgs.of("c1", 250)).join();
    System.out.println("in-process call: " + Billing.WAGON + ", provider " + LedgerBilling.class.getName() + " (Scala " + scala.util.Properties.versionNumberString()
        + "), caller " + CallFromJava.class.getName() + " (Java " + Runtime.version().feature() + "): charge answered " + receipt.id() + " " + receipt.amountCents() + " "
        + receipt.note());
    try {
      rpc.blocking(Billing.WAGON).charge(ctx, Billing.ChargeArgs.of("declined", 1));
      System.out.println("in-process call: declined charge answered");
    } catch (Billing.CardDeclined e) {
      System.out.println("in-process call: declined charge threw " + e.code() + " (" + e.details().reason() + ")");
    }
    billing.refund(ctx, Billing.RefundArgs.of(receipt.id())).join();
    System.out.println("in-process call: refunded " + receipt.id() + "; from Scala: " + ScalaCaller.charge(rpc));
    try {
      rpc.blocking(Billing.WAGON, ClientOptions.defaults().withUrl("http://127.0.0.1:9")).charge(ctx, Billing.ChargeArgs.of("c1", 250));
      System.out.println("remote call: a peer that is not listening answered");
    } catch (caravan.rpc.RpcTransportError e) {
      System.out.println("remote call: a peer that is not listening gave status " + e.status() + ", request written " + e.requestWritten());
    }
  }
}
