package refused;

import billing.Billing;
import caravan.rpc.Caravan;
import caravan.rpc.ServeOptions;

/** Compiled, never run: Billing served. It compiles over a provider's binding, and must not over a caller's. */
final class Serve {
  private Serve() {}

  static void serve() {
    Caravan.create().serve(ServeOptions.defaults().withWagons(Billing.WAGON));
  }
}
