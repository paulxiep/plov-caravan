package callers;

import caravan.rpc.Caravan;

/** A caller binding's handle: it cannot be provided (see ProvideCaller), and this version has no client for it. */
public final class CallerScenario {
  private CallerScenario() {}

  public static String run() {
    try {
      Caravan.inProcess().client(Billing.WAGON);
      return "client made";
    } catch (UnsupportedOperationException e) {
      return Billing.WAGON + ": " + e.getMessage();
    }
  }
}
