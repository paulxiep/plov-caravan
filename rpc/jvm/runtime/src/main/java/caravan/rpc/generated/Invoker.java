package caravan.rpc.generated;

import caravan.rpc.CallContext;
import java.util.concurrent.CompletableFuture;

/**
 * What a generated caller view calls for each method: the runtime decides, at each call, where the
 * call goes. Implemented by the runtime only.
 */
public interface Invoker {
  /**
   * Makes one call of the method {@code method} (its name on the wire).
   *
   * @param local how to call a provider in this process; {@code null} in a caller binding, which
   *     has no provider interface
   */
  <P, A, R> CompletableFuture<R> call(String method, CallContext ctx, A args, LocalCall<P, A, R> local);
}
