package conformance.driver;

import caravan.rpc.BeforeReady;
import caravan.rpc.CallContext;
import caravan.rpc.Caravan;
import caravan.rpc.MainContext;
import caravan.rpc.RunOptions;
import caravan.rpc.ServeOptions;
import conformance.generated.provider_1_2_0.Conformance;
import java.io.BufferedReader;
import java.io.InputStreamReader;
import java.nio.charset.StandardCharsets;
import java.util.HashMap;
import java.util.Map;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CompletionStage;
import java.util.concurrent.CountDownLatch;

/**
 * The JVM SDK's start-up fixture: it speaks the process-driver protocol of {@code
 * conformance/startup-driver.md}, started directly as {@code java -cp <classes> conformance.driver.StartupFixture}.
 *
 * <pre>
 * --entry run    run(main); the role setting decides
 * --entry serve  serve(Conformance) in code, with no port
 * --entry cli    the SDK has no serve command, so the emitted argument shape
 *                (--interface Conformance --impl {impl} --port N) is parsed here and
 *                served in code, as a host program would
 * </pre>
 *
 * <p>Events go to standard output as JSON lines; controls arrive on standard input as lines. The
 * fixture adds no route and no setting: it only holds the before-ready hook, {@code main} and one
 * provider call until released. The wagon {@code Unprovided} of the protocol is not declared: the
 * JVM runtime learns a wagon only from {@code provide} or {@code client}, a client of it would run
 * the caller checks before {@code run}, and the serving checks refuse an interface the runtime does
 * not know as {@code no-provider}, the refusal the cases expect for it.
 */
public final class StartupFixture {
  /** What {@code {impl}} in a cli case's args stands for in this SDK. */
  static final String IMPL_REF = "FixtureConformance";

  private static final Map<String, CountDownLatch> CONTROLS = new HashMap<>();
  private static final ThreadLocal<Boolean> IN_MAIN = ThreadLocal.withInitial(() -> false);
  private static volatile boolean ranInMain;

  private StartupFixture() {}

  // Each control is kept from its arrival until something waits for it.
  private static synchronized CountDownLatch slot(String name) {
    return CONTROLS.computeIfAbsent(name, k -> new CountDownLatch(1));
  }

  private static void await(String control) throws InterruptedException {
    slot(control).await();
  }

  private static boolean arrived(String control) {
    return slot(control).getCount() == 0;
  }

  private static void readControls() {
    Thread reader = new Thread(() -> {
      try (BufferedReader in = new BufferedReader(new InputStreamReader(System.in, StandardCharsets.UTF_8))) {
        for (String line = in.readLine(); line != null; line = in.readLine()) {
          if (!line.trim().isEmpty()) {
            slot(line.trim()).countDown();
          }
        }
      } catch (java.io.IOException e) {
        // Standard input closes when the case ends.
      }
    }, "controls");
    reader.setDaemon(true);
    reader.start();
  }

  /** The reference implementation, changed only to hold {@code async_echo("held")} and to see where {@code echo_bytes} ran. */
  private static final class Fixture extends Reference {
    Fixture(Caravan rpc) {
      super(() -> rpc.client(Conformance.WAGON));
    }

    @Override
    public CompletionStage<String> asyncEcho(CallContext ctx, Conformance.AsyncEchoInput args) {
      if (!args.text().equals("held")) {
        return super.asyncEcho(ctx, args);
      }
      Events.emit("{\"event\":\"call-entered\",\"method\":\"async_echo\"}");
      return CompletableFuture.supplyAsync(() -> {
        try {
          await("release-held");
        } catch (InterruptedException e) {
          Thread.currentThread().interrupt();
        }
        return args.text();
      });
    }

    @Override
    public CompletionStage<byte[]> echoBytes(CallContext ctx, Conformance.EchoBytesInput args) {
      // Set inside main's own call: where the implementation runs is read from here, never from settings.
      if (IN_MAIN.get()) {
        ranInMain = true;
      }
      return super.echoBytes(ctx, args);
    }
  }

  private static final BeforeReady BEFORE_READY = handle -> {
    Events.listening(handle);
    await("release-ready");
  };

  private static Void main(Caravan rpc, MainContext context) throws Exception {
    Events.emit("{\"event\":\"main-entered\"}");
    byte[] result;
    IN_MAIN.set(true);
    try {
      result = rpc.client(Conformance.WAGON).echoBytes(CallContext.background(), Conformance.EchoBytesArgs.of("pong".getBytes(StandardCharsets.UTF_8))).get();
    } finally {
      IN_MAIN.set(false);
    }
    Events.emit("{\"event\":\"main-called\",\"mode\":\"" + (ranInMain ? "local" : "wire") + "\",\"result\":"
        + Json.write(new caravan.rpc.json.JsonValue.StringValue(new String(result, StandardCharsets.UTF_8))) + "}");
    // Ends when told to, and when the process is interrupted by the stop.
    try {
      while (true) {
        if (arrived("main-raise")) {
          throw new IllegalStateException("main raised as the driver asked");
        }
        if (arrived("main-return")) {
          return null;
        }
        Thread.sleep(5);
      }
    } catch (InterruptedException e) {
      return null;
    }
  }

  private static String usage() {
    return "usage: StartupFixture --entry run|serve|cli [--interface Conformance --impl {impl} [--host H] [--port N] [--max-body-bytes N]]";
  }

  public static void main(String[] argv) {
    Map<String, String> values = new HashMap<>();
    for (int i = 0; i + 1 < argv.length; i += 2) {
      if (!argv[i].startsWith("--")) {
        System.err.println(usage());
        System.exit(64);
      }
      values.put(argv[i].substring(2), argv[i + 1]);
    }
    if (argv.length % 2 != 0) {
      System.err.println(usage());
      System.exit(64);
    }
    readControls();
    try {
      Caravan rpc = Caravan.create();
      rpc.provide(Conformance.WAGON, new Fixture(rpc));
      String entry = values.getOrDefault("entry", "");
      switch (entry) {
        case "run":
          rpc.run(context -> main(rpc, context), RunOptions.defaults().withBeforeReady(BEFORE_READY));
          break;
        case "serve":
          rpc.serve(ServeOptions.defaults().withWagons(Conformance.WAGON).withBeforeReady(BEFORE_READY));
          break;
        case "cli": {
          String impl = values.get("impl");
          if (!"Conformance".equals(values.get("interface")) || !("{impl}".equals(impl) || IMPL_REF.equals(impl))) {
            throw new IllegalArgumentException("cli takes --interface Conformance --impl {impl}");
          }
          ServeOptions options = ServeOptions.defaults().withWagons(Conformance.WAGON).withBeforeReady(BEFORE_READY);
          if (values.containsKey("host")) {
            options = options.withHost(values.get("host"));
          }
          if (values.containsKey("port")) {
            options = options.withPort(Integer.parseInt(values.get("port")));
          }
          if (values.containsKey("max-body-bytes")) {
            options = options.withMaxBodyBytes(Long.parseLong(values.get("max-body-bytes")));
          }
          rpc.serve(options);
          break;
        }
        default:
          System.err.println(usage());
          System.exit(64);
      }
    } catch (Exception | Error e) {
      // 2 is a refusal's, which the SDK exits with itself: a failure here is 1.
      e.printStackTrace();
      System.exit(1);
    }
    // run with no role returned; serving in code goes on until the stop ends the process.
  }
}
