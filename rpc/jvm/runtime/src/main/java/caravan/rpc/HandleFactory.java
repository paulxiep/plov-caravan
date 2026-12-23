package caravan.rpc;

import caravan.rpc.generated.Handles;
import caravan.rpc.generated.Invoker;
import java.lang.invoke.MethodHandles;
import java.util.function.Function;
import java.util.function.Supplier;

/** The one maker of handles, reached by generated code through its plumbing. */
final class HandleFactory implements Handles {
  static final HandleFactory INSTANCE = new HandleFactory();

  private HandleFactory() {}

  @Override
  public <C, P, B> Wagon<C, P, B> wagon(String[] marker, Class<P> provider, Supplier<String> description, Function<Invoker, C> caller,
      Function<C, B> blocking, MethodHandles.Lookup lookup, Class<?>[] classes) {
    return new Wagon<>(marker, provider, description, caller, blocking, lookup, classes);
  }

  @Override
  public <C, B> Caller<C, B> caller(String[] marker, Supplier<String> description, Function<Invoker, C> caller, Function<C, B> blocking,
      MethodHandles.Lookup lookup, Class<?>[] classes) {
    return new Caller<>(marker, description, caller, blocking, lookup, classes);
  }
}
