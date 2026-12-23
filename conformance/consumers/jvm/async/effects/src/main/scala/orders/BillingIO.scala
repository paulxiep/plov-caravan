package orders

import caravan.rpc.CallContext
import cats.effect.IO
import java.util.concurrent.CompletionStage

/** Billing in effects, as this application writes and calls it: one trait for its provider and for its caller. */
trait BillingIO:
  def charge(ctx: CallContext, args: Billing.ChargeInput): IO[Billing.Receipt]
  def refund(ctx: CallContext, args: Billing.RefundInput): IO[Unit]

object BillingIO:
  /** The generated provider interface over an implementation in effects. */
  def provider(billing: BillingIO, stages: IoStages): Billing.Provider = new Billing.Provider:
    override def charge(ctx: CallContext, args: Billing.ChargeInput): CompletionStage[Billing.Receipt] =
      stages(billing.charge(ctx, args))
    override def refund(ctx: CallContext, args: Billing.RefundInput): CompletionStage[Void] =
      stages(billing.refund(ctx, args).as[Void](null))

/**
 * The generated caller view in effects. A call is made when the caller view's method is called, so that happens inside
 * the effect: `IO(...)` holds it back until the effect runs, and makes it again each time it runs. Cancelling the
 * effect cancels the future.
 */
final class BillingCalls(billing: Billing):
  def charge(ctx: CallContext, args: Billing.ChargeArgs): IO[Billing.Receipt] =
    IO.fromCompletableFuture(IO(billing.charge(ctx, args)))
  def refund(ctx: CallContext, args: Billing.RefundArgs): IO[Unit] =
    IO.fromCompletableFuture(IO(billing.refund(ctx, args))).void
