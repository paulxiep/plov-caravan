package broken;

import caravan.rpc.ClientOptions;
import java.time.Duration;
import orders.ObservedClients;

/** Waits twice as long as topology.ts sets for a frozen Billing: an option given in code wins over the settings. */
public final class DoubledDeadline {
  private DoubledDeadline() {}

  public static void main(String[] args) throws Exception {
    Wrong.runWith(rpc -> new ObservedClients(rpc, ClientOptions.defaults().withTimeout(Duration.ofSeconds(2))));
  }
}
