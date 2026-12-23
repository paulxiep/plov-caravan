package conformance.driver;

import caravan.rpc.CallContext;
import java.util.concurrent.CompletableFuture;

/** The typed calls of one generated caller: the method a vector names, called with the arguments it gives. */
interface Calls {
  /**
   * Calls {@code method} on the typed client this holds and gives its stage.
   *
   * @throws IllegalArgumentException when the caller has no such method, or an argument is not of its type
   */
  CompletableFuture<?> call(String method, Arguments args, CallContext ctx);
}
