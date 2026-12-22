package ledger

import billing.Billing
import caravan.rpc.CallContext
import java.util.concurrent.CompletionStage
import java.util.concurrent.atomic.AtomicReference
import scala.concurrent.Future
import scala.jdk.FutureConverters.*
import trace.TraceLog

/** The Billing service, in memory: the same code whether its callers are in this process or in another one. */
final class LedgerBilling extends Billing.Provider:
  import LedgerBilling.*

  private val books = AtomicReference(Books(issued = 0, receipts = Set.empty))

  override def charge(context: CallContext, input: Billing.ChargeInput): CompletionStage[Billing.Receipt] =
    TraceLog.print("billing: charge", context.traceparent)
    val answer =
      if input.amountCents > LimitCents then
        Future.failed(Billing.CardDeclined("the card was declined", Billing.Decline(s"${input.customerId} may spend $LimitCents cents")))
      else
        val id = issue(input.currency)
        // A signed charge gives a document to keep: here, a copy of the signature, since the array is the caller's in one process.
        val document = Option(input.signature).filter(_.nonEmpty).map(_.clone())
        Future.successful(Billing.Receipt(input.amountCents, document.orNull, id, null))
    answer.asJava

  override def refund(context: CallContext, input: Billing.RefundInput): CompletionStage[Void] =
    TraceLog.print("billing: refund", context.traceparent)
    val before = books.getAndUpdate(now => now.copy(receipts = now.receipts - input.receiptId))
    val answer =
      if before.receipts(input.receiptId) then Future.successful[Void](null)
      else Future.failed(Billing.NotFound("no such receipt"))
    answer.asJava

  private def issue(currency: String): String =
    val after = books.updateAndGet(now => Books(now.issued + 1, now.receipts + s"$currency-${now.issued + 1}"))
    s"$currency-${after.issued}"

object LedgerBilling:
  private val LimitCents = 10_000L

  /** How many receipts were issued, and those not refunded: one value, changed as a whole. */
  private final case class Books(issued: Int, receipts: Set[String])
