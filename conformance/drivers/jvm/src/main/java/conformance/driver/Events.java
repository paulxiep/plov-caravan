package conformance.driver;

import caravan.rpc.ServingHandle;
import java.io.PrintStream;
import java.nio.charset.StandardCharsets;

/**
 * The JSON event lines a start-up fixture and a server write on standard output, one per line,
 * flushed at once ({@code conformance/startup-driver.md}, "Events" and "Server commands").
 */
final class Events {
  private static final PrintStream OUT = new PrintStream(new java.io.FileOutputStream(java.io.FileDescriptor.out), true, StandardCharsets.UTF_8);

  private Events() {}

  /** Writes one event line. */
  static synchronized void emit(String json) {
    OUT.print(json + "\n");
    OUT.flush();
  }

  /** The {@code listening} line: exactly {@code event}, {@code address} and {@code port}. */
  static void listening(ServingHandle handle) {
    emit("{\"event\":\"listening\",\"address\":" + Json.write(new caravan.rpc.json.JsonValue.StringValue(handle.address())) + ",\"port\":" + handle.port() + "}");
  }
}
