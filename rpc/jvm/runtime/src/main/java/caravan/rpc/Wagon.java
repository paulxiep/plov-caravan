package caravan.rpc;

import caravan.rpc.generated.Invoker;
import java.util.Objects;
import java.util.function.Function;
import java.util.function.Supplier;

/**
 * The typed handle of a described interface that code can call and provide: what the {@code
 * WAGON} field of a generated provider binding holds, such as {@code Billing.WAGON}. The three type
 * parameters let {@link Caravan#provide}, {@link Caravan#client} and {@link Caravan#blocking} each
 * take and give their static type with no cast.
 *
 * @param <C> the caller view, the generated interface itself
 * @param <P> the generated provider interface, {@code <Interface>.Provider}
 * @param <B> the generated blocking view, {@code <Interface>.Blocking}
 */
public final class Wagon<C, P, B> extends Caller<C, B> {
  private final Class<P> providerType;

  Wagon(String[] marker, Class<P> providerType, Supplier<String> description, Function<Invoker, C> callerView, Function<C, B> blockingView,
      java.lang.invoke.MethodHandles.Lookup lookup, Class<?>[] classes) {
    super(marker, description, callerView, blockingView, lookup, classes);
    this.providerType = Objects.requireNonNull(providerType, "providerType");
  }

  /** The generated provider interface. */
  public Class<P> providerType() {
    return providerType;
  }
}
