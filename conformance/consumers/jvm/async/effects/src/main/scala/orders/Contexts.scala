package orders

import caravan.rpc.{CallContext, RpcTransportError}
import cats.effect.IO
import checks.{Checks, Seen}
import java.time.{Duration, Instant}

/** What of a caller's context reaches the provider, and what a deadline does to a remote call. */
object Contexts:
  private val trace = ("00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01", "orders=1")
  private val traced = CallContext.background().withTrace(trace._1, trace._2)

  def check(checks: Checks, bench: Bench): IO[Unit] =
    received(checks, bench) *> passed(checks, bench) *> expires(checks, bench)

  private def received(checks: Checks, bench: Bench): IO[Unit] =
    val deadline = Instant.now().plusSeconds(20)
    val ctx = traced.withDeadline(deadline)
    val args = Billing.ChargeArgs.of("traced", 1)
    for
      remote <- bench.remote.charge(ctx, args) *> bench.ledger.lastContext
      local <- bench.local.charge(ctx, args) *> bench.ledger.lastContext
      _ <- IO(checks.proved("over HTTP the provider receives the caller's trace context and no deadline: Wire 2 carries none, the caller keeps it")(
        Seen("the trace context over HTTP", (remote.traceparent(), remote.tracestate()), trace),
        Seen("the deadline over HTTP", remote.deadline(), java.util.Optional.empty())
      ))
      _ <- IO(checks.proved("in this process the provider receives the caller's context as it is, deadline included")(
        Seen("the trace context in process", (local.traceparent(), local.tracestate()), trace),
        Seen("the deadline in process", local.deadline(), java.util.Optional.of(deadline))
      ))
    yield ()

  private def passed(checks: Checks, bench: Bench): IO[Unit] =
    val late = traced.withDeadline(Instant.now().minusSeconds(1))
    for
      before <- bench.calls
      result <- bench.remote.charge(late, Billing.ChargeArgs.of("late", 1)).attempt
      after <- bench.calls
      _ <- IO(checks.proved("a call made after its deadline fails as RpcTransportError, timed out, and nothing is sent")(
        Seen("the late call", failure(result), "timedOut=true status=0 requestWritten=false"),
        Seen("what the late call did", after.since(before), Calls(0, 0, 0))
      ))
    yield ()

  private def expires(checks: Checks, bench: Bench): IO[Unit] =
    for
      hold <- bench.ledger.hold("expires")
      result <- IO.defer(bench.remote.charge(traced.withTimeout(Duration.ofSeconds(2)), Billing.ChargeArgs.of("expires", 1))).attempt
      _ <- hold.arrived.get.soon("the call that expires reaches its provider")
      connection <- bench.relay.last
      _ <- connection.leftAt.soon("the peer sees the expired call's connection close")
      _ <- hold.release.complete(())
      _ <- IO(checks.proved("a call whose deadline passes while the provider works fails the same way, its request written, and its connection closes")(
        Seen("the expired call", failure(result), "timedOut=true status=0 requestWritten=true")
      ))
    yield ()

  private def failure(result: Either[Throwable, Billing.Receipt]): String = result match
    case Left(e: RpcTransportError) => s"timedOut=${e.timedOut()} status=${e.status()} requestWritten=${e.requestWritten()}"
    case Left(other) => other.toString
    case Right(receipt) => s"answered ${receipt.id()}"
