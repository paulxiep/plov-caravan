package caravan.rpc.generated;

import java.util.function.Function;
import java.util.function.Supplier;

/**
 * Makes the typed handles a generated file's {@code WAGON} holds. Only {@link Plumbing} obtains
 * one; the runtime implements it.
 */
public interface Handles {
  /** The handle of a provider binding. */
  <C, P, B> caravan.rpc.Wagon<C, P, B> wagon(
      String[] marker, Class<P> provider, Supplier<String> description, Function<Invoker, C> caller, Function<C, B> blocking,
      java.lang.invoke.MethodHandles.Lookup lookup, Class<?>[] classes);

  /** The handle of a caller binding. */
  <C, B> caravan.rpc.Caller<C, B> caller(
      String[] marker, Supplier<String> description, Function<Invoker, C> caller, Function<C, B> blocking, java.lang.invoke.MethodHandles.Lookup lookup,
      Class<?>[] classes);
}
