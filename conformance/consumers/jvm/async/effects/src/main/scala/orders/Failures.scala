package orders

import caravan.rpc.CallContext
import cats.effect.IO
import checks.{Checks, Seen}

/** What a provider's effect raises is what the caller's effect raises, by type; and a method that returns nothing. */
object Failures:
  private val ctx = CallContext.background()

  def check(checks: Checks, bench: Bench): IO[Unit] =
    typed(checks, "in this process", bench.local) *> typed(checks, "over HTTP", bench.remote)

  private def typed(checks: Checks, where: String, billing: BillingCalls): IO[Unit] =
    for
      declined <- billing.charge(ctx, Billing.ChargeArgs.of("declined", 1)).map(_ => "charged").recover {
        case e: Billing.CardDeclined => s"${e.getMessage}: ${e.details().reason()}"
      }
      receipt <- billing.charge(ctx, Billing.ChargeArgs.of("refunded", 1))
      refunded <- billing.refund(ctx, Billing.RefundArgs.of(receipt.id()))
      again <- billing.refund(ctx, Billing.RefundArgs.of(receipt.id())).as("refunded").recover {
        case e: Billing.NotFound => e.getMessage
      }
      _ <- IO(checks.proved(s"$where a declared error raised in the provider's effect is raised in the caller's, by type and with its details")(
        Seen("the declined charge", declined, "card declined: insufficient funds"),
        Seen("the second refund", again, "no receipt r-refunded")
      ))
      _ <- IO(checks.proved(s"$where a void method is an IO of Unit, and took effect")(Seen("the refund", refunded, ())))
    yield ()
