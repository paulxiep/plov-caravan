package caravan.rpc;

import caravan.rpc.internal.settings.Resolver;
import caravan.rpc.internal.settings.Snapshot;
import caravan.rpc.json.JsonValue;
import fixtures.sequence.billing.Billing;
import fixtures.sequence.lower.HttpClient;
import fixtures.sequence.search.Search;
import fixtures.sequence.upper.HTTPClient;
import java.lang.reflect.Field;
import java.net.URI;
import java.net.http.HttpClient.Version;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.TimeUnit;

/**
 * One {@code sequence} case of {@code conformance/vectors/startup.json}, run in this fresh JVM
 * through the runtime layer against the real environment ({@code wire/startup-v2.md} §12): the JVM
 * is started with the case's settings as its environment, and an {@code environment} step changes
 * the map {@code System.getenv()} returns, which this JVM is opened for ({@code --add-opens
 * java.base/java.util=ALL-UNNAMED}); the change is read back through {@code System.getenv} and the
 * case fails if it had no effect. Each line it prints is {@code PASS …}, {@code FAIL …} or {@code
 * CONTROL …}; the last is {@code DONE passed=N failed=M}.
 *
 * <p>A client step is checked through the public API (where each plain client's call goes: it stays
 * here, or it is sent to an address), and through the runtime's own plain-client resolve; a serve
 * step through the runtime's serving checks, then by serving for real: the address bound and the
 * credential the server takes. The control is a runtime made after the change, given the same
 * providers: it reads the settings again, and must fail the expectation the runtime under test
 * meets.
 */
public final class SequenceMain {
  private static int passed;
  private static int failed;

  private static void check(boolean ok, String what) {
    if (ok) {
      passed++;
      System.out.println("PASS " + what);
    } else {
      failed++;
      System.out.println("FAIL " + what);
    }
  }

  private static final Map<String, Caller<?, ?>> WAGONS = Map.of("Billing", Billing.WAGON, "Search", Search.WAGON, "HTTPClient", HTTPClient.WAGON, "HttpClient",
      HttpClient.WAGON);

  private static void provide(Caravan rpc, String name) {
    switch (name) {
      case "Billing":
        rpc.provide(Billing.WAGON, (ctx, args) -> CompletableFuture.completedFuture("ran Billing"));
        break;
      case "HTTPClient":
        rpc.provide(HTTPClient.WAGON, (ctx, args) -> CompletableFuture.completedFuture("ran HTTPClient"));
        break;
      case "HttpClient":
        rpc.provide(HttpClient.WAGON, (ctx, args) -> CompletableFuture.completedFuture("ran HttpClient"));
        break;
      default:
        throw new IllegalArgumentException(name + " is never provided in these cases");
    }
  }

  private static void register(Caravan rpc, List<JsonValue> registrations, List<String> provided) {
    for (JsonValue item : registrations) {
      Map<String, JsonValue> r = ((JsonValue.ObjectValue) item).members();
      String name = ((JsonValue.StringValue) r.get("interface")).value();
      rpc.know(WAGONS.get(name));
      if (r.get("provided") == JsonValue.BooleanValue.TRUE) {
        provide(rpc, name);
        provided.add(name);
      }
    }
  }

  /** Where a plain client's call goes, as the API shows it: "local", or the address it was sent to. */
  private static String callGoes(Caravan rpc, String name) throws Exception {
    CallContext ctx = CallContext.background().withTimeout(java.time.Duration.ofSeconds(2));
    CompletableFuture<String> call;
    switch (name) {
      case "Billing":
        call = rpc.client(Billing.WAGON).ping(ctx, Billing.PingArgs.of());
        break;
      case "Search":
        call = rpc.client(Search.WAGON).ping(ctx, Search.PingArgs.of());
        break;
      case "HTTPClient":
        call = rpc.client(HTTPClient.WAGON).ping(ctx, HTTPClient.PingArgs.of());
        break;
      default:
        call = rpc.client(HttpClient.WAGON).ping(ctx, HttpClient.PingArgs.of());
        break;
    }
    try {
      call.get(10, TimeUnit.SECONDS);
      return "local";
    } catch (ExecutionException e) {
      Throwable error = RpcError.unwrap(e);
      if (error instanceof RpcContractError && ((RpcContractError) error).code().equals("no-provider")) {
        return "local"; // it stayed in this process, which has no provider for it
      }
      if (error instanceof RpcTransportError) {
        String message = error.getMessage();
        int at = message.indexOf("http://");
        return at < 0 ? "transport: " + message : message.substring(at).split("[ ;,]")[0];
      }
      return "error: " + error;
    }
  }

  /** The map behind {@code System.getenv()}, which {@code --add-opens java.base/java.util} lets this JVM change. */
  @SuppressWarnings("unchecked")
  private static Map<String, String> environment() throws ReflectiveOperationException {
    Map<String, String> view = System.getenv();
    Field inner = view.getClass().getDeclaredField("m");
    inner.setAccessible(true);
    return (Map<String, String>) inner.get(view);
  }

  private static String compare(JsonValue.ObjectValue expected, Snapshot snapshot) {
    Map<String, JsonValue> actual = ((JsonValue.ObjectValue) snapshot.toJson()).members();
    for (Map.Entry<String, JsonValue> key : expected.members().entrySet()) {
      if (!key.getValue().equals(actual.get(key.getKey()))) {
        return "snapshot." + key.getKey() + ": expected " + key.getValue() + ", got " + actual.get(key.getKey());
      }
    }
    return null;
  }

  private static int status(int port, String name, String token) throws Exception {
    java.net.http.HttpClient http = java.net.http.HttpClient.newBuilder().version(Version.HTTP_1_1).build();
    HttpRequest request = HttpRequest.newBuilder(URI.create("http://127.0.0.1:" + port + "/_caravan/rpc/" + name + "/ping"))
        .POST(HttpRequest.BodyPublishers.ofString("{\"args\":{}}")).header("Content-Type", "application/json").header("X-Caravan-Rpc-Version", "2")
        .header("X-Caravan-Rpc-Interface", WAGONS.get(name).identity()).header("Authorization", "Bearer " + token).timeout(java.time.Duration.ofSeconds(5)).build();
    return http.send(request, HttpResponse.BodyHandlers.discarding()).statusCode();
  }

  public static void main(String[] argv) throws Exception {
    String id = argv[0];
    JsonValue.ObjectValue vectors = Repository.json(Repository.ROOT.resolve("conformance/vectors/startup.json"));
    JsonValue.ObjectValue vector = null;
    for (JsonValue item : ((JsonValue.ArrayValue) vectors.members().get("sequence")).items()) {
      if (((JsonValue.StringValue) ((JsonValue.ObjectValue) item).members().get("id")).value().equals(id)) {
        vector = (JsonValue.ObjectValue) item;
      }
    }
    if (vector == null) {
      throw new IllegalArgumentException("no sequence case " + id);
    }
    // The JVM was started with exactly the case's settings (and PATH).
    for (Map.Entry<String, JsonValue> s : ((JsonValue.ObjectValue) vector.members().get("settings")).members().entrySet()) {
      check(((JsonValue.StringValue) s.getValue()).value().equals(System.getenv(s.getKey())), "the JVM starts with " + s.getKey() + " set");
    }

    Caravan rpc = Caravan.create();
    List<String> provided = new ArrayList<>();
    List<JsonValue> registrations = new ArrayList<>(((JsonValue.ArrayValue) vector.members().get("registrations")).items());
    register(rpc, registrations, provided);
    int step = 0;
    int steps = ((JsonValue.ArrayValue) vector.members().get("steps")).items().size();
    for (JsonValue item : ((JsonValue.ArrayValue) vector.members().get("steps")).items()) {
      step++;
      Map<String, JsonValue> s = ((JsonValue.ObjectValue) item).members();
      if (s.containsKey("environment")) {
        Map<String, String> env = environment();
        for (Map.Entry<String, JsonValue> change : ((JsonValue.ObjectValue) s.get("environment")).members().entrySet()) {
          String value = ((JsonValue.StringValue) change.getValue()).value();
          if (value.isEmpty()) {
            env.remove(change.getKey());
          } else {
            env.put(change.getKey(), value);
          }
          // The change took effect where the shipping source reads: System.getenv.
          String seen = System.getenv(change.getKey());
          check(value.isEmpty() ? seen == null : value.equals(seen), "step " + step + ": System.getenv shows the change of " + change.getKey());
        }
      } else if (s.containsKey("register")) {
        List<JsonValue> added = ((JsonValue.ArrayValue) s.get("register")).items();
        registrations.addAll(added);
        register(rpc, added, provided);
      } else {
        Map<String, JsonValue> resolve = ((JsonValue.ObjectValue) s.get("resolve")).members();
        String phase = ((JsonValue.StringValue) resolve.get("phase")).value();
        Map<String, JsonValue> expect = ((JsonValue.ObjectValue) resolve.get("expect")).members();
        String outcome = ((JsonValue.StringValue) expect.get("outcome")).value();
        if (phase.equals("client")) {
          JsonValue.ObjectValue snapshot = (JsonValue.ObjectValue) expect.get("snapshot");
          JsonValue.ObjectValue callees = (JsonValue.ObjectValue) snapshot.members().get("callees");
          for (Map.Entry<String, JsonValue> callee : callees.members().entrySet()) {
            Map<String, JsonValue> c = ((JsonValue.ObjectValue) callee.getValue()).members();
            String want = ((JsonValue.StringValue) c.get("mode")).value().equals("local") ? "local" : ((JsonValue.StringValue) c.get("url")).value();
            String got = callGoes(rpc, callee.getKey());
            check(want.equals(got) || (got.startsWith(want) && !want.equals("local")), "step " + step + ": a plain client of " + callee.getKey() + " goes to " + want
                + " (seen: " + got + ")");
          }
          // A plain client's resolve, over the runtime's own copy of the settings and its registrations.
          Resolver.Resolution plain = Resolver.resolve(
              new Resolver.Input(rpc.settings(), Resolver.Runtime.PROCESS, Resolver.Phase.CLIENT, rpc.registrations(), Map.of(), null, null, null));
          String problem = plain instanceof Resolver.Resolved ? compare(snapshot, ((Resolver.Resolved) plain).snapshot()) : "refused";
          check(problem == null, "step " + step + ": the runtime's plain-client resolve" + (problem == null ? "" : ": " + problem));
        } else if (outcome.equals("refusal")) {
          String code = ((JsonValue.StringValue) expect.get("code")).value();
          List<String> names = new ArrayList<>();
          for (JsonValue n : ((JsonValue.ArrayValue) expect.get("names")).items()) {
            names.add(((JsonValue.StringValue) n).value());
          }
          String seen;
          try {
            new Lifecycle(rpc).prepare(null, null);
            seen = "no refusal";
          } catch (StartupRefusal refusal) {
            seen = refusal.code() + " " + refusal.names();
          }
          check(seen.equals(code + " " + names), "step " + step + ": the serving checks refuse " + code + " " + names + " (seen: " + seen + ")");
          if (step == steps) {
            // The last step serves for real: under the role the refusal is one line and exit 2,
            // which the test reads from this JVM's standard error and status.
            System.out.println("DONE passed=" + passed + " failed=" + failed);
            System.out.println("SERVE expecting " + new StartupRefusal(code, names).line());
            System.out.flush();
            rpc.serve();
            System.out.println("FAIL step " + step + ": served");
            System.exit(1);
          }
        } else {
          JsonValue.ObjectValue snapshot = (JsonValue.ObjectValue) expect.get("snapshot");
          String problem = compare(snapshot, new Lifecycle(rpc).prepare(null, null).snapshot());
          check(problem == null, "step " + step + ": the runtime's serving checks" + (problem == null ? "" : ": " + problem));
          // The control: a runtime that reads the settings now, given the same providers, sees the change.
          Caravan rereads = Caravan.create();
          register(rereads, registrations, new ArrayList<>());
          String control;
          try {
            control = compare(snapshot, new Lifecycle(rereads).prepare(null, null).snapshot());
          } catch (StartupRefusal refusal) {
            control = "refused " + refusal.line();
          }
          check(control != null, "step " + step + ": CONTROL a runtime that reads its settings again fails the case: " + control);
          // Served for real: the address the snapshot names, the credential it names.
          Map<String, JsonValue> bind = ((JsonValue.ObjectValue) snapshot.members().get("bind")).members();
          ServingHandle handle = rpc.serve();
          try {
            check(handle.address().equals(((JsonValue.StringValue) bind.get("address")).value()), "step " + step + ": bound at " + handle.address());
            Map<String, String> original = new LinkedHashMap<>();
            for (Map.Entry<String, JsonValue> e : ((JsonValue.ObjectValue) vector.members().get("settings")).members().entrySet()) {
              original.put(e.getKey(), ((JsonValue.StringValue) e.getValue()).value());
            }
            Map<String, JsonValue> auth = ((JsonValue.ObjectValue) snapshot.members().get("auth")).members();
            for (Map.Entry<String, JsonValue> served : ((JsonValue.ObjectValue) auth.get("served")).members().entrySet()) {
              String from = ((JsonValue.StringValue) ((JsonValue.ObjectValue) served.getValue()).members().get("from")).value();
              int right = status(handle.port(), served.getKey(), original.get(from));
              check(right == 200, "step " + step + ": " + served.getKey() + " takes the original " + from + ": " + right);
              for (String other : List.of("second", "wrong")) {
                int wrong = status(handle.port(), served.getKey(), other);
                check(wrong == 401, "step " + step + ": " + served.getKey() + " refuses the token " + other + ": " + wrong);
              }
            }
          } finally {
            handle.close();
          }
        }
      }
    }
    System.out.println("DONE passed=" + passed + " failed=" + failed);
    System.out.flush();
    System.exit(failed == 0 ? 0 : 1);
  }
}
