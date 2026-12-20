package caravan.rpc;

import caravan.rpc.generated.LocalCall;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CompletionStage;
import java.util.concurrent.Future;

/**
 * A call to a provider in this process. The provider's method runs on the caller's thread and
 * gives a stage; the caller receives a future of the SDK's own, completed when that stage
 * completes. The stage is only ever given a completion callback: it is never asked for {@code
 * toCompletableFuture()}, which a foreign stage may refuse. The provider's result and error reach
 * the caller as they are, with no layer around the error.
 */
final class LocalCalls {
  private LocalCalls() {}

  static <P, A, R> CompletableFuture<R> invoke(String what, P provider, CallContext ctx, A args, LocalCall<P, A, R> local) {
    CallFuture<R> out = new CallFuture<>();
    CompletionStage<R> stage;
    try {
      stage = local.call(provider, ctx, args);
    } catch (Throwable failure) {
      out.settle(null, RpcError.unwrap(failure));
      return out;
    }
    if (stage == null) {
      out.settle(null, new IllegalStateException("caravan-rpc: " + what + ": the provider returned null, not a CompletionStage"));
      return out;
    }
    out.follow(stage);
    stage.whenComplete((result, failure) -> out.settle(result, failure == null ? null : RpcError.unwrap(failure)));
    return out;
  }

  /**
   * The future a caller receives. Completed by the provider's stage; completed in any other way
   * first (by {@code cancel}, {@code complete} or {@code completeExceptionally}), it cancels that
   * stage when the stage is a {@link Future}, best effort: a provider that ignores it runs on. A
   * stage derived from this future is a plain {@code CompletableFuture}: cancelling it stops nothing.
   */
  static final class CallFuture<R> extends CompletableFuture<R> {
    private volatile boolean byProvider;

    void follow(CompletionStage<R> stage) {
      whenComplete((result, failure) -> {
        if (!byProvider && stage instanceof Future) {
          ((Future<?>) stage).cancel(true);
        }
      });
    }

    void settle(R result, Throwable failure) {
      byProvider = true;
      if (failure == null) {
        complete(result);
      } else {
        completeExceptionally(failure);
      }
    }

    @Override
    public <U> CompletableFuture<U> newIncompleteFuture() {
      return new CompletableFuture<>();
    }
  }
}
