package orders

import caravan.rpc.CallContext
import java.util.concurrent.{CompletableFuture, CompletionStage, ConcurrentHashMap}
import java.util.concurrent.atomic.AtomicInteger

/** A Scala provider of Billing@2.0.0 that keeps its receipts in memory. */
final class LedgerBilling extends Billing.Provider:
  private val receipts = new ConcurrentHashMap[String, Billing.Receipt]()
  private val next = new AtomicInteger()

  override def charge(ctx: CallContext, args: Billing.ChargeInput): CompletionStage[Billing.Receipt] =
    if args.customerId() == "declined" then
      CompletableFuture.failedFuture(new Billing.CardDeclined("card declined", new Billing.Decline("insufficient funds")))
    else
      val id = s"r${next.incrementAndGet()}"
      val receipt = new Billing.Receipt(args.amountCents(), null, id, s"${args.currency()}, ${args.signature().length} signature bytes, from Scala")
      receipts.put(id, receipt)
      CompletableFuture.completedFuture(receipt)

  override def refund(ctx: CallContext, args: Billing.RefundInput): CompletionStage[Void] =
    if receipts.remove(args.receiptId()) == null then
      CompletableFuture.failedFuture(new Billing.NotFound(s"no receipt ${args.receiptId()}"))
    else CompletableFuture.completedFuture(null)
