package orders

import cats.effect.{ExitCode, IO, IOApp, Ref}
import checks.{Checks, ClassPath, Seen}

/** A Cats Effect application over the SDK's futures: one dispatcher for the provider's effects, held to the very end. */
object Main extends IOApp:
  private val checks = Checks("effects")

  override def run(args: List[String]): IO[ExitCode] =
    program.as(ExitCode.Success).handleErrorWith(why => IO(checks.failed(why)).as(ExitCode.Error))

  private def program: IO[Unit] =
    for
      _ <- IO(checks.proved("Cats Effect is on this program's class path")(
        Seen("effect libraries", ClassPath.effectLibraries(ClassPath.own).filter(_.startsWith("cats-effect_3")), List("cats-effect_3-3.7.1"))
      ))
      order <- IO.ref(Vector.empty[String])
      dispatcher <- Draining.dispatcher(order).use(dispatcher =>
        Bench.open(IoStages(dispatcher)).use(bench => scenarios(bench, order)).as(dispatcher)
      )
      _ <- Draining.closedLast(checks, order, dispatcher)
    yield ()

  /** Each scenario is built only once the one before it has ended (`>>`, not `*>`), so no call of a later one can be counted earlier. */
  private def scenarios(bench: Bench, order: Ref[IO, Vector[String]]): IO[Unit] =
    SendsNothing.check(checks, bench) >> Failures.check(checks, bench) >> Contexts.check(checks, bench) >>
      Endings.check(checks, bench) >> Draining.check(checks, bench, order)
