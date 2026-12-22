package orders

import cats.effect.IO
import checks.Mismatch
import scala.concurrent.duration.*

extension [A](waiting: IO[A])
  /** Waits for something that is to happen soon; that it does not is a check that failed, not a program that hangs. */
  def soon(what: String): IO[A] =
    waiting.timeoutTo(10.seconds, IO.raiseError(Mismatch(s"$what: not within 10 s")))
