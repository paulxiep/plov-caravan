package refused;

import billing.Billing;
import caravan.rpc.Caravan;

/** Compiled, never run: Billing mounted. It compiles over a provider's binding, and must not over a caller's. */
final class Mount {
  private Mount() {}

  static void mount() {
    Caravan.create().mount(Billing.WAGON);
  }
}
