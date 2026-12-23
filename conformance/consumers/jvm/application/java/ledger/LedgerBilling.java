package ledger;

import billing.Billing;
import caravan.rpc.CallContext;
import java.util.Set;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CompletionStage;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.atomic.AtomicInteger;
import trace.TraceLog;

/** The Billing service, in memory: the same code whether its callers are in this process or in another one. */
public final class LedgerBilling implements Billing.Provider {
  private static final long LIMIT_CENTS = 10_000;

  private final Set<String> receipts = ConcurrentHashMap.newKeySet();
  private final AtomicInteger issued = new AtomicInteger();

  @Override
  public CompletionStage<Billing.Receipt> charge(CallContext context, Billing.ChargeInput input) {
    TraceLog.print("billing: charge", context.traceparent());
    if (input.amountCents() > LIMIT_CENTS) {
      return CompletableFuture.failedFuture(
          new Billing.CardDeclined("the card was declined", new Billing.Decline(input.customerId() + " may spend " + LIMIT_CENTS + " cents")));
    }
    String id = input.currency() + "-" + issued.incrementAndGet();
    receipts.add(id);
    // A signed charge gives a document to keep: here, a copy of the signature, since the array is the caller's in one process.
    byte[] document = input.signature().length == 0 ? null : input.signature().clone();
    return CompletableFuture.completedFuture(new Billing.Receipt(input.amountCents(), document, id, null));
  }

  @Override
  public CompletionStage<Void> refund(CallContext context, Billing.RefundInput input) {
    TraceLog.print("billing: refund", context.traceparent());
    return receipts.remove(input.receiptId())
        ? CompletableFuture.completedFuture(null)
        : CompletableFuture.failedFuture(new Billing.NotFound("no such receipt"));
  }
}
