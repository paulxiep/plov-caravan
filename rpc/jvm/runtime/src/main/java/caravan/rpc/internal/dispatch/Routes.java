package caravan.rpc.internal.dispatch;

import caravan.rpc.Caravan;
import caravan.rpc.Wagon;
import java.util.Objects;
import java.util.function.BiFunction;

/**
 * The runtime's route of a wagon, for the SDK's own servers and their tests: what {@link
 * Dispatcher.Served} takes. The route belongs to {@link Caravan}, which gives it here once, when its
 * class is initialized; no application code needs it, and the package is internal.
 */
public final class Routes {
  private static volatile BiFunction<Caravan, Wagon<?, ?, ?>, Dispatcher.Route> source;

  private Routes() {}

  /**
   * Called once, by {@link Caravan}'s class initialization.
   *
   * @throws IllegalStateException when a source was given already
   */
  public static synchronized void install(BiFunction<Caravan, Wagon<?, ?, ?>, Dispatcher.Route> routes) {
    if (source != null) {
      throw new IllegalStateException("caravan-rpc: the routes were given already");
    }
    source = Objects.requireNonNull(routes, "routes");
  }

  /**
   * The route of {@code wagon} in {@code runtime}: its codec, whether it has a provider now, and a
   * call to the provider registered when each call is made.
   */
  public static Dispatcher.Route of(Caravan runtime, Wagon<?, ?, ?> wagon) {
    Objects.requireNonNull(runtime, "runtime");
    Objects.requireNonNull(wagon, "wagon");
    // Holding a Caravan means its class is initialized, so the source is there.
    return source.apply(runtime, wagon);
  }
}
