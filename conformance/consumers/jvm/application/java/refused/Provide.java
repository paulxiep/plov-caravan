package refused;

import billing.Billing;
import caravan.rpc.Caravan;

/** Compiled, never run: Billing provided. It compiles over a provider's binding, and must not over a caller's. */
final class Provide {
  private Provide() {}

  static void provide() {
    Caravan.create().provide(Billing.WAGON, null);
  }
}
