package conformance.driver;

import caravan.rpc.Caravan;
import caravan.rpc.ClientOptions;
import caravan.rpc.ServeOptions;
import conformance.generated.provider_1_2_0.Conformance;

/**
 * The JVM SDK's conformance server for the described {@code Conformance} at 1.2.0 ({@code
 * wire/wire-v2.md} §6), served through the SDK's own serving path, started directly as {@code java
 * -cp <classes> conformance.driver.Server}. Where it listens, its credential and its role are the
 * start-up contract's settings; the onward call of {@code echo_trace} goes where {@code
 * CARAVAN_CONFORMANCE_DOWNSTREAM_URL} says. Its before-ready hook writes the {@code listening} line
 * ({@code conformance/startup-driver.md}, "Server commands").
 */
public final class Server {
  private Server() {}

  public static void main(String[] argv) {
    try {
      Caravan rpc = Caravan.create();
      String url = System.getenv("CARAVAN_CONFORMANCE_DOWNSTREAM_URL");
      String token = System.getenv("CARAVAN_RPC_SHARED_SECRET");
      Conformance downstream = null;
      if (url != null && !url.isEmpty()) {
        ClientOptions options = ClientOptions.defaults().withUrl(url);
        downstream = rpc.client(Conformance.WAGON, token == null || token.isEmpty() ? options : options.withToken(token));
      }
      Conformance onward = downstream;
      rpc.provide(Conformance.WAGON, new Reference(() -> onward));
      rpc.serve(ServeOptions.defaults().withWagons(Conformance.WAGON).withBeforeReady(Events::listening));
    } catch (Exception | Error e) {
      e.printStackTrace();
      System.exit(1);
    }
  }
}
