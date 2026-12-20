package caravan.rpc.generated;

import caravan.rpc.CallContext;
import java.util.concurrent.CompletionStage;

/**
 * One method of a provider, as generated code calls it in process: the caller's arguments turned
 * into the provider's input, defaults applied, and the provider's method called.
 *
 * @param <P> the generated provider interface
 * @param <A> the method's generated {@code <Method>Args}
 * @param <R> the method's result, boxed; {@link Void} for a method that returns nothing
 */
@FunctionalInterface
public interface LocalCall<P, A, R> {
  /** Calls {@code provider}'s method with {@code args}, and returns the stage it gives. */
  CompletionStage<R> call(P provider, CallContext ctx, A args);
}
