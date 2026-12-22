package orders

import cats.effect.IO
import cats.effect.std.Dispatcher
import java.util.concurrent.{CompletableFuture, CompletionStage}
import scala.concurrent.{ExecutionContext, Future}
import scala.util.{Failure, Success}

/**
 * The bridge from an effect to the stage a generated provider interface returns. It belongs to the application: the
 * SDK knows only `CompletionStage`, and one dispatcher, held as a `Resource`, runs every call's effect.
 *
 * The SDK cancels a provider's stage when a caller in the same process cancels its call. So the stage is a
 * `CompletableFuture` whose `cancel` also cancels the effect. `Dispatcher.unsafeToCompletableFuture` gives a stage
 * whose `cancel` leaves the effect running; `unsafeToFutureCancelable` gives the cancel to join to it.
 */
final class IoStages(dispatcher: Dispatcher[IO]):
  def apply[A](effect: IO[A]): CompletionStage[A] =
    val (outcome, cancelEffect) = dispatcher.unsafeToFutureCancelable(effect)
    val stage = IoStages.Cancelling[A](cancelEffect)
    outcome.onComplete {
      case Success(value) => stage.complete(value)
      case Failure(error) => stage.completeExceptionally(error)
    }(using ExecutionContext.parasitic)
    stage

object IoStages:
  private final class Cancelling[A](cancelEffect: () => Future[Unit]) extends CompletableFuture[A]:
    override def cancel(mayInterruptIfRunning: Boolean): Boolean =
      val cancelled = super.cancel(mayInterruptIfRunning)
      if cancelled then cancelEffect()
      cancelled
