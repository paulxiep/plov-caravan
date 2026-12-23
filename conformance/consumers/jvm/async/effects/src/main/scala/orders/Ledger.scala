package orders

import caravan.rpc.CallContext
import cats.effect.{Deferred, IO, Ref}

/** How the effect of a held call ended. */
enum Ending:
  case Finished, Cancelled

/** One call the ledger keeps waiting: whoever holds it sees it arrive, lets it go on, and sees how it ended. */
final class Hold(val arrived: Deferred[IO, Unit], val release: Deferred[IO, Unit], val ended: Deferred[IO, Ending]):
  def pass: IO[Unit] =
    (arrived.complete(()) *> release.get).onCancel(ended.complete(Ending.Cancelled).void) *> ended.complete(Ending.Finished).void

/** A provider of Billing in effects. It counts its runs, keeps the context of the last one, and holds the calls it is told to. */
final class Ledger private (receipts: Ref[IO, Set[String]], holds: Ref[IO, Map[String, Hold]], count: Ref[IO, Int], last: Ref[IO, CallContext])
    extends BillingIO:
  override def charge(ctx: CallContext, args: Billing.ChargeInput): IO[Billing.Receipt] =
    for
      _ <- count.update(_ + 1) *> last.set(ctx)
      _ <- IO.raiseWhen(args.customerId() == "declined")(Billing.CardDeclined("card declined", Billing.Decline("insufficient funds")))
      held <- holds.get.map(_.get(args.customerId()))
      _ <- held.fold(IO.unit)(_.pass)
      receipt = Ledger.receipt(args.customerId(), args.amountCents())
      _ <- receipts.update(_ + receipt.id())
    yield receipt

  override def refund(ctx: CallContext, args: Billing.RefundInput): IO[Unit] =
    receipts.modify(known => (known - args.receiptId(), known(args.receiptId())))
      .flatMap(IO.raiseUnless(_)(Billing.NotFound(s"no receipt ${args.receiptId()}")))

  def runs: IO[Int] = count.get
  def lastContext: IO[CallContext] = last.get

  /** Holds the calls of `customer` from now on. */
  def hold(customer: String): IO[Hold] =
    for
      arrived <- IO.deferred[Unit]
      release <- IO.deferred[Unit]
      ended <- IO.deferred[Ending]
      hold = Hold(arrived, release, ended)
      _ <- holds.update(_ + (customer -> hold))
    yield hold

object Ledger:
  def empty: IO[Ledger] =
    for
      receipts <- IO.ref(Set.empty[String])
      holds <- IO.ref(Map.empty[String, Hold])
      count <- IO.ref(0)
      last <- IO.ref(CallContext.background())
    yield Ledger(receipts, holds, count, last)

  /** The receipt of a charge. Its document is larger than one network write, so an answer cut short would show. */
  def receipt(customer: String, amountCents: Long): Billing.Receipt =
    Billing.Receipt(amountCents, Array.tabulate[Byte](300_000)(_.toByte), s"r-$customer", null)
