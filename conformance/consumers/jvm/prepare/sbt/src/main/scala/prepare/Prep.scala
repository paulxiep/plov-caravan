package prepare

import cats.effect.{IO, IOApp}

/** A stand-in for the code of a consumer; see build.sbt. */
object Prep extends IOApp.Simple:
  val run: IO[Unit] = IO.println("prepared")
