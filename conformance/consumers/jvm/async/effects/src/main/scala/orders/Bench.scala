package orders

import caravan.rpc.{Caravan, ServingHandle}
import cats.effect.{IO, Resource}
import checks.Loopback
import java.util.concurrent.atomic.AtomicInteger

/** What calls have done so far: attempts the SDK told of, connections the peer accepted, runs of the provider. */
final case class Calls(attempts: Int, connections: Int, runs: Int):
  def since(before: Calls): Calls =
    Calls(attempts - before.attempts, connections - before.connections, runs - before.runs)

/** One ledger, called in this process by `local` and over HTTP, through the relay, by `remote`. */
final class Bench private (val ledger: Ledger, val server: ServingHandle, val relay: Relay, val localView: Billing, val remoteView: Billing, attempts: AtomicInteger):
  val local: BillingCalls = BillingCalls(localView)
  val remote: BillingCalls = BillingCalls(remoteView)

  def calls: IO[Calls] =
    for
      connections <- relay.connections
      runs <- ledger.runs
    yield Calls(attempts.get, connections, runs)

object Bench:
  def open(stages: IoStages): Resource[IO, Bench] =
    for
      ledger <- Resource.eval(Ledger.empty)
      provider = BillingIO.provider(ledger, stages)
      server <- Resource.make(IO.blocking(Loopback.serve(Billing.WAGON, provider)))(server => IO.blocking(server.close()))
      relay <- Relay.to(server.port())
      attempts = AtomicInteger()
      local <- Resource.eval(IO(Caravan.inProcess()))
      _ <- Resource.eval(IO(local.provide(Billing.WAGON, provider)))
      options = Loopback.client(relay.port).withAttemptObserver(_ => attempts.incrementAndGet())
    yield Bench(ledger, server, relay, local.client(Billing.WAGON), Caravan.inProcess().client(Billing.WAGON, options), attempts)
