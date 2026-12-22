package orders

import caravan.rpc.CallContext
import cats.effect.IO
import checks.{Checks, Seen}
import java.util.concurrent.TimeoutException
import scala.concurrent.duration.*

/**
 * A call its caller ends: by cancelling the fiber or by a timeout, over HTTP and in this process.
 *
 * In one process the caller's cancel reaches the effect. Over HTTP it closes the connection, and that is all the SDK
 * promises: Wire 2 has no message that takes a call back, and the server does not stop a provider that has begun. As
 * observed here the effect runs on to its end and its answer goes nowhere. Nothing is rolled back in either case: an
 * application that needs that writes it, in `onCancel` or as a refund.
 */
object Endings:
  private val ctx = CallContext.background()

  def check(checks: Checks, bench: Bench): IO[Unit] =
    cancelledFiber(checks, bench) *> timedOut(checks, bench) *> cancelledInProcess(checks, bench)

  private def cancelledFiber(checks: Checks, bench: Bench): IO[Unit] =
    for
      hold <- bench.ledger.hold("cancelled")
      fiber <- bench.remote.charge(ctx, Billing.ChargeArgs.of("cancelled", 1)).start
      _ <- hold.arrived.get.soon("the call to cancel reaches its provider")
      connection <- bench.relay.last
      gone <- connection.hasLeft
      from <- IO(System.nanoTime())
      _ <- fiber.cancel
      left <- connection.leftAt.soon("the peer sees the cancelled call's connection close")
      ending <- runsOn(hold)
      _ <- IO(checks.proved("cancelling the fiber of a remote call closes its connection, as the peer sees it")(
        Seen("the connection had closed before the cancel", gone, false)
      ))
      _ <- IO(checks.measured(s"the peer saw the connection close ${(left - from) / 1000} us after the cancel; the client's own timeout is 30 s"))
      _ <- IO(checks.proved("the remote provider, already running, was not cancelled: it ran on to its end and nobody received its answer")(ending*))
    yield ()

  private def timedOut(checks: Checks, bench: Bench): IO[Unit] =
    for
      hold <- bench.ledger.hold("timeout")
      from <- IO(System.nanoTime())
      result <- bench.remote.charge(ctx, Billing.ChargeArgs.of("timeout", 1)).timeout(2.seconds).attempt
      _ <- hold.arrived.get.soon("the call to time out reaches its provider")
      connection <- bench.relay.last
      left <- connection.leftAt.soon("the peer sees the timed-out call's connection close")
      ending <- runsOn(hold)
      took = (left - from).nanos
      _ <- IO(checks.proved("a timeout on the effect of a remote call closes its connection too, and the remote provider runs on")(
        Seen("the effect's result", result.left.map(_.getClass), Left(classOf[TimeoutException])) ::
          Seen("the connection closed no earlier than the timeout", took >= 2.seconds, true) :: ending*
      ))
      _ <- IO(checks.measured(s"the peer saw the connection close ${took.toMillis} ms after the call began, with a timeout of 2000 ms"))
    yield ()

  private def cancelledInProcess(checks: Checks, bench: Bench): IO[Unit] =
    for
      hold <- bench.ledger.hold("local")
      fiber <- bench.local.charge(ctx, Billing.ChargeArgs.of("local", 1)).start
      _ <- hold.arrived.get.soon("the local call to cancel reaches its provider")
      _ <- fiber.cancel
      ending <- hold.ended.get.soon("a local caller's cancel runs the provider's onCancel")
      _ <- IO(checks.proved("cancelling the fiber of a call in this process cancels the provider's effect: its onCancel ran")(
        Seen("the provider's ending", ending, Ending.Cancelled)
      ))
    yield ()

  /** A second after its caller has gone the provider is still held; let go, it ends as if the caller were there. */
  private def runsOn(hold: Hold): IO[List[Seen]] =
    for
      early <- IO.sleep(1.second) *> hold.ended.tryGet
      _ <- hold.release.complete(())
      ending <- hold.ended.get.soon("the released provider ends")
    yield List(Seen("the provider's ending a second after its caller left", early, None), Seen("the provider's ending", ending, Ending.Finished))
