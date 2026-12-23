package conformance.driver;

import caravan.rpc.CallContext;
import caravan.rpc.Caravan;
import caravan.rpc.ClientOptions;
import caravan.rpc.json.JsonValue;
import java.io.PrintStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Duration;
import java.util.Map;

/**
 * The conformance client driver of the JVM SDK (wire/wire-v2.md §7), as an author uses the SDK: a caller
 * generated from a description, called by method name with typed arguments.
 *
 * <pre>
 * java conformance.driver.Main --caller-version 1.2.0 --target-url URL --vectors FILE [--skip-faults] [--skip-forward]
 * </pre>
 *
 * Each caller version has a driver of its own ({@code Calls110}, {@code Calls120}, {@code Calls130}), each
 * over the binding generated from that version's description, whose identity is built into it. Only the
 * chosen one is used in a process: two bindings of one interface are two wagons.
 */
public final class Main {
  private Main() {}

  private static Calls calls(String version, Caravan rpc, ClientOptions options) {
    return switch (version) {
      case "1.1.0" -> new Calls110(rpc, options);
      case "1.2.0" -> new Calls120(rpc, options);
      case "1.3.0" -> new Calls130(rpc, options);
      default -> throw new IllegalArgumentException("no generated caller for " + version);
    };
  }

  public static void main(String[] args) throws Exception {
    String version = null;
    String url = null;
    String vectors = null;
    boolean skipFaults = false;
    boolean skipForward = false;
    for (int i = 0; i < args.length; i++) {
      switch (args[i]) {
        case "--caller-version" -> version = args[++i];
        case "--target-url" -> url = args[++i];
        case "--vectors" -> vectors = args[++i];
        case "--skip-faults" -> skipFaults = true;
        case "--skip-forward" -> skipForward = true;
        default -> usage("unknown argument " + args[i]);
      }
    }
    if (version == null || url == null || vectors == null) {
      usage("--caller-version, --target-url and --vectors are required");
    }
    JsonValue.ObjectValue suite = (JsonValue.ObjectValue) Json.parse(Files.readString(Path.of(vectors), StandardCharsets.UTF_8));
    String sharedToken = ((JsonValue.StringValue) suite.members().get("sharedToken")).value();
    PrintStream out = new PrintStream(System.out, false, StandardCharsets.UTF_8);
    for (Vector vector : Vector.calls(suite)) {
      if ((skipFaults && vector.peerFault()) || (skipForward && vector.forwardPeer())) {
        continue;
      }
      out.print(Json.write(run(version, url, sharedToken, vector)) + "\n");
      out.flush();
    }
  }

  private static JsonValue run(String version, String url, String sharedToken, Vector vector) {
    ClientOptions options = ClientOptions.defaults().withUrl(url).withToken(vector.token() != null ? vector.token() : sharedToken).withTimeout(Duration.ofMillis(vector.timeoutMs()));
    CallContext ctx = CallContext.background().withTrace(vector.traceparent(), vector.tracestate());
    Caravan rpc = Caravan.create(Map.of());
    try {
      Object result = calls(version, rpc, options).call(vector.method(), new Arguments(vector.args()), ctx).join();
      return Outcome.ok(vector.id(), result);
    } catch (RuntimeException e) {
      if (e instanceof IllegalArgumentException) {
        throw new IllegalStateException(vector.id() + ": " + e.getMessage(), e);
      }
      return Outcome.failed(vector.id(), e);
    }
  }

  private static void usage(String problem) {
    System.err.println(problem);
    System.err.println("usage: Main --caller-version <version> --target-url <url> --vectors <file> [--skip-faults] [--skip-forward]");
    System.exit(2);
  }
}
