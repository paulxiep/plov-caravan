package orders

import caravan.rpc.{CallContext, RpcTransportError}
import cats.effect.std.Dispatcher
import cats.effect.{IO, Ref, Resource}
import checks.{Checks, Seen}
import java.net.URI
import java.net.http.{HttpClient, HttpRequest, HttpResponse}

/**
 * The end of an application whose provider is an effect. The server drains first, which waits for the effects of the
 * calls in flight; only then does the dispatcher that runs them close. Nesting the server's `Resource` inside the
 * dispatcher's gives that order. The other way round, closing the dispatcher would cancel the calls being answered.
 */
object Draining:
  private val ctx = CallContext.background()

  /** The dispatcher as a resource that notes, in `order`, when it has closed. */
  def dispatcher(order: Ref[IO, Vector[String]]): Resource[IO, Dispatcher[IO]] =
    Resource.onFinalize(order.update(_ :+ "the dispatcher closed")).flatMap(_ => Dispatcher.parallel[IO])

  def check(checks: Checks, bench: Bench, order: Ref[IO, Vector[String]]): IO[Unit] =
    for
      hold <- bench.ledger.hold("drained")
      held <- bench.remote.charge(ctx, Billing.ChargeArgs.of("drained", 700)).start
      _ <- hold.arrived.get.soon("the call to hold reaches its provider")
      healthy <- health(bench)
      drained <- IO(bench.server.drain())
      draining <- health(bench)
      refused <- bench.remote.charge(ctx, Billing.ChargeArgs.of("new", 1)).attempt
      runs <- bench.ledger.runs
      waits <- IO(drained.isDone)
      _ <- IO(checks.proved("while a call is held the drain waits for it, and health and a new call get 503")(
        Seen("health before the drain", healthy, 200),
        Seen("health during the drain", draining, 503),
        Seen("a new call during the drain", refusal(refused), "503 unavailable"),
        Seen("the drain is over while a call is held", waits, false)
      ))
      _ <- hold.release.complete(())
      receipt <- held.joinWithNever.soon("the held call is answered")
      _ <- order.update(_ :+ "the held call was answered")
      _ <- IO.fromCompletableFuture(IO(drained)).soon("the drain ends")
      _ <- order.update(_ :+ "the drain ended")
      after <- bench.ledger.runs
      _ <- IO(checks.proved("released, the held call is answered whole, and then the drain ends")(
        Seen("the held call's answer", receipt, Ledger.receipt("drained", 700)),
        Seen("runs of the provider since the drain began", after - runs, 0)
      ))
    yield ()

  def closedLast(checks: Checks, order: Ref[IO, Vector[String]], dispatcher: Dispatcher[IO]): IO[Unit] =
    for
      seen <- order.get
      late <- IO(dispatcher.unsafeRunAndForget(IO.unit)).attempt
      _ <- IO(checks.proved("the dispatcher closes after the drain has ended, and takes no effect any more")(
        Seen("the order of the end", seen, Vector("the held call was answered", "the drain ended", "the dispatcher closed")),
        Seen("an effect given to the closed dispatcher", late.left.map(_.getClass), Left(classOf[IllegalStateException]))
      ))
    yield ()

  private def health(bench: Bench): IO[Int] = IO.blocking {
    val request = HttpRequest.newBuilder(URI.create(s"http://127.0.0.1:${bench.server.port()}/_caravan/health")).build()
    HttpClient.newHttpClient().send(request, HttpResponse.BodyHandlers.discarding()).statusCode()
  }

  private def refusal(result: Either[Throwable, Billing.Receipt]): String = result match
    case Left(e: RpcTransportError) => s"${e.status()} ${e.code()}"
    case other => other.toString
