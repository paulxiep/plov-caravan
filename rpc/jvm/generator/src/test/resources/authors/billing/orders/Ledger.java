package orders;

import caravan.rpc.CallContext;
import java.util.Map;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CompletionStage;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.atomic.AtomicInteger;

/** A Java provider of Billing@2.0.0 that keeps its receipts in memory. */
public final class Ledger implements Billing.Provider {
  private final Map<String, Billing.Receipt> receipts = new ConcurrentHashMap<>();
  private final AtomicInteger next = new AtomicInteger();
  final AtomicInteger executions = new AtomicInteger();

  @Override
  public CompletionStage<Billing.Receipt> charge(CallContext ctx, Billing.ChargeInput args) {
    executions.incrementAndGet();
    if (args.customerId().equals("declined")) {
      return CompletableFuture.failedFuture(new Billing.CardDeclined("card declined", new Billing.Decline("insufficient funds")));
    }
    String id = "r" + next.incrementAndGet();
    byte[] document = args.signature().length == 0 ? null : args.signature();
    Billing.Receipt receipt = new Billing.Receipt(args.amountCents(), document, id, args.currency() + "/" + args.signature().length);
    receipts.put(id, receipt);
    return CompletableFuture.completedFuture(receipt);
  }

  @Override
  public CompletionStage<Void> refund(CallContext ctx, Billing.RefundInput args) {
    executions.incrementAndGet();
    if (receipts.remove(args.receiptId()) == null) {
      return CompletableFuture.failedFuture(new Billing.NotFound("no receipt " + args.receiptId()));
    }
    return CompletableFuture.completedFuture(null);
  }
}
