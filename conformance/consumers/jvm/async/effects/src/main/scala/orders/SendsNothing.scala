package orders

import caravan.rpc.CallContext
import cats.effect.IO
import checks.{Checks, Seen}
import scala.concurrent.duration.*

/** An effect that has not run has called nobody; each run is one call. */
object SendsNothing:
  private val ctx = CallContext.background()
  private val args = Billing.ChargeArgs.of("lazy", 1)

  def check(checks: Checks, bench: Bench): IO[Unit] =
    for
      remote <- counted(bench)(bench.remote.charge(ctx, args))
      _ <- IO(checks.proved("building a remote call makes no attempt, opens no connection and runs no provider; run once it does one of each, the same value run twice two")(
        remote.compared(Calls(1, 1, 1))*
      ))
      local <- counted(bench)(bench.local.charge(ctx, args))
      _ <- IO(checks.proved("building a call in this process runs no provider; run once it runs it once, the same value run twice twice, and nothing is sent")(
        local.compared(Calls(0, 0, 1))*
      ))
      // The mistake the bridge avoids: the future already exists when the effect is built from it.
      eager <- counted(bench) {
        val made = bench.remoteView.charge(ctx, args)
        IO.fromCompletableFuture(IO.pure(made))
      }
      _ <- IO(checks.refuted("a future created outside the effect is a call already made, and the same comparison refuses it")(
        "calls after building the effect: saw Calls(1,"
      )(checks.proved("unreachable")(eager.compared(Calls(1, 1, 1))*)))
    yield ()

  private final case class Counted(built: Calls, once: Calls, twice: Calls):
    def compared(one: Calls): List[Seen] = List(
      Seen("calls after building the effect", built, Calls(0, 0, 0)),
      Seen("calls after running it once", once, one),
      Seen("calls after running it twice", twice, Calls(2 * one.attempts, 2 * one.connections, 2 * one.runs))
    )

  /** Counts the calls since before `call` was built. A call made by building it has a second to arrive and be seen. */
  private def counted(bench: Bench)(call: => IO[Billing.Receipt]): IO[Counted] =
    for
      before <- bench.calls
      effect <- IO(call)
      built <- IO.sleep(1.second) *> bench.calls
      once <- effect *> bench.calls
      twice <- effect *> bench.calls
    yield Counted(built.since(before), once.since(before), twice.since(before))
