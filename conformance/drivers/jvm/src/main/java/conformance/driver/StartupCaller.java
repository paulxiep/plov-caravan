package conformance.driver;

import caravan.rpc.CallContext;
import caravan.rpc.Caravan;
import caravan.rpc.StartupRefusal;
import caravan.rpc.json.JsonValue;
import conformance.generated.caller_1_2_0.Conformance;
import java.io.PrintStream;
import java.nio.charset.StandardCharsets;

/**
 * The JVM SDK's start-up pair caller ({@code conformance/startup-driver.md}, "Pair cases"), started
 * directly as {@code java -cp <classes> conformance.driver.StartupCaller}. It reaches {@code
 * Conformance} the way an application does, with {@code client(Conformance.WAGON)} and no address or
 * token in code, so both come from the settings. It makes one {@code async_echo} call and writes one
 * outcome line. Exit 0 once the line is written; 2 when the settings are unusable: no peer address,
 * or a refusal. Anything else a call can throw ends the process as a crash does.
 */
public final class StartupCaller {
  private static final String PEER = "CARAVAN_RPC_PEER_CONFORMANCE";

  private StartupCaller() {}

  /** The one call. A refusal of the settings is no outcome of a call, and is thrown on. */
  private static JsonValue call() {
    try {
      return Outcome.ok(Caravan.create().client(Conformance.WAGON).asyncEcho(CallContext.background(), Conformance.AsyncEchoArgs.of("pong")).join());
    } catch (StartupRefusal refusal) {
      throw refusal;
    } catch (RuntimeException e) {
      return Outcome.failed(e);
    }
  }

  private static void unusable(String problem) {
    System.err.println(problem);
    System.exit(2);
  }

  public static void main(String[] argv) {
    String peer = System.getenv(PEER);
    if (peer == null || peer.isEmpty()) {
      unusable(PEER + " is not set");
    }
    try {
      PrintStream out = new PrintStream(System.out, false, StandardCharsets.UTF_8);
      out.print(Json.write(call()) + "\n");
      out.flush();
    } catch (StartupRefusal refusal) {
      unusable(refusal.line());
    }
  }
}
