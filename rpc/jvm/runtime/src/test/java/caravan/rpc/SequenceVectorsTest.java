package caravan.rpc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertTrue;

import caravan.rpc.internal.settings.Snapshot;
import caravan.rpc.json.JsonValue;
import fixtures.sequence.billing.Billing;
import fixtures.sequence.search.Search;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CompletableFuture;
import org.junit.jupiter.api.Test;

/**
 * The two {@code sequence} cases of the shared start-up vectors ({@code wire/startup-v2.md} §12),
 * each in a fresh child JVM started with the case's settings as its real environment and opened
 * with {@code --add-opens java.base/java.util=ALL-UNNAMED}, so that {@link SequenceMain} can change
 * the map {@code System.getenv()} returns; the reflection stays in that child. The first case also
 * runs a control, a runtime that reads its settings again, which must fail. Beside them, a unit
 * check of the injected source: a runtime asks its source once.
 */
class SequenceVectorsTest {
  private static final JsonValue.ObjectValue VECTORS = Repository.json(Repository.ROOT.resolve("conformance/vectors/startup.json"));

  private static List<JsonValue.ObjectValue> cases() {
    List<JsonValue.ObjectValue> out = new ArrayList<>();
    for (JsonValue item : ((JsonValue.ArrayValue) VECTORS.members().get("sequence")).items()) {
      out.add((JsonValue.ObjectValue) item);
    }
    return out;
  }

  private static String text(JsonValue value) {
    return ((JsonValue.StringValue) value).value();
  }

  @Test
  void theVectorsHoldTheTwoCasesThisSuiteRuns() {
    List<String> ids = new ArrayList<>();
    for (JsonValue.ObjectValue c : cases()) {
      ids.add(text(c.members().get("id")));
    }
    assertEquals(List.of("sequence-client-environment-provide-serve", "sequence-late-colliding-wagon-refused-at-serve"), ids);
  }

  private static List<String> runInChild(JsonValue.ObjectValue vector, int expected, List<String> stderr) throws Exception {
    Map<String, String> env = new LinkedHashMap<>();
    for (Map.Entry<String, JsonValue> s : ((JsonValue.ObjectValue) vector.members().get("settings")).members().entrySet()) {
      env.put(s.getKey(), text(s.getValue()));
    }
    try (ChildJvm child = ChildJvm.start(List.of("--add-opens", "java.base/java.util=ALL-UNNAMED"), SequenceMain.class,
        List.of(text(vector.members().get("id"))), env)) {
      int status = child.exit(60);
      for (String line : child.out) {
        System.out.println(text(vector.members().get("id")) + ": " + line);
      }
      for (String line : child.err) {
        System.out.println(text(vector.members().get("id")) + " (stderr): " + line);
      }
      assertEquals(expected, status, "the child failed: " + child.out + child.err);
      assertEquals(stderr, child.err);
      return new ArrayList<>(child.out);
    }
  }

  @Test
  void theClientEnvironmentProvideServeCase() throws Exception {
    List<String> lines = runInChild(cases().get(0), 0, List.of());
    assertTrue(lines.stream().noneMatch(l -> l.startsWith("FAIL")), String.join("\n", lines));
    // Each environment change took effect, the original settings were kept, the late provider served,
    // and the rereading control failed.
    assertEquals(5, lines.stream().filter(l -> l.contains("System.getenv shows the change")).count(), String.join("\n", lines));
    assertTrue(lines.stream().anyMatch(l -> l.startsWith("PASS step 4: the runtime's serving checks")), String.join("\n", lines));
    assertTrue(lines.stream().anyMatch(l -> l.startsWith("PASS step 4: CONTROL a runtime that reads its settings again fails the case")),
        String.join("\n", lines));
    assertTrue(lines.stream().anyMatch(l -> l.startsWith("PASS step 4: Billing takes the original CARAVAN_RPC_TOKEN_BILLING: 200")), String.join("\n", lines));
    assertTrue(lines.get(lines.size() - 1).matches("DONE passed=\\d+ failed=0"), String.join("\n", lines));
  }

  @Test
  void theLateCollidingWagonCase() throws Exception {
    List<String> lines = runInChild(cases().get(1), 2, List.of("caravan-rpc: refused: setting-collision: HTTPClient,HttpClient"));
    assertTrue(lines.stream().noneMatch(l -> l.startsWith("FAIL")), String.join("\n", lines));
    assertTrue(lines.stream().anyMatch(l -> l.startsWith("PASS step 3: the serving checks refuse setting-collision [HTTPClient, HttpClient]")),
        String.join("\n", lines));
    // Then served for real under the role: the line above on standard error, exit 2, nothing after.
    assertTrue(lines.get(lines.size() - 2).matches("DONE passed=\\d+ failed=0"), String.join("\n", lines));
    assertEquals("SERVE expecting caravan-rpc: refused: setting-collision: HTTPClient,HttpClient", lines.get(lines.size() - 1));
  }

  @Test
  void anInjectedSourceIsAskedOnce() {
    // The first case's steps over a source in code: the source is asked once, at the first client,
    // so the change after it is never seen, while the provider registered after it is.
    Map<String, String> source = new HashMap<>(Map.of("CARAVAN_RPC_ROLE", "serve:Billing", "CARAVAN_RPC_TOKEN_BILLING", "first", "CARAVAN_RPC_PEER_SEARCH",
        "http://search:8080"));
    int[] asked = {0};
    Caravan rpc = Caravan.over(() -> {
      asked[0]++;
      return source;
    });
    rpc.client(Billing.WAGON);
    rpc.client(Search.WAGON);
    source.put("CARAVAN_RPC_AUTH", "none");
    source.remove("CARAVAN_RPC_TOKEN_BILLING");
    source.remove("CARAVAN_RPC_PEER_SEARCH");
    source.put("CARAVAN_RPC_SHARED_SECRET", "second");
    source.put("PORT", "9100");
    rpc.provide(Billing.WAGON, (ctx, args) -> CompletableFuture.completedFuture("ran"));
    Lifecycle.Prepared prepared = new Lifecycle(rpc).prepare(null, null);
    assertEquals(1, asked[0]);
    assertEquals(List.of("Billing"), prepared.served());
    assertEquals("0.0.0.0", prepared.snapshot().bind().host());
    assertEquals(8080, prepared.snapshot().bind().port());
    assertEquals("bearer", prepared.snapshot().auth().mode());
    assertEquals(Map.of("Billing", "CARAVAN_RPC_TOKEN_BILLING"), prepared.snapshot().auth().served());
    assertEquals("http://search:8080", ((Snapshot.Callee.Http) prepared.snapshot().callees().get("Search")).url());
    // The control: a runtime asked now sees the change.
    Caravan rereads = Caravan.over(() -> source);
    rereads.provide(Billing.WAGON, (ctx, args) -> CompletableFuture.completedFuture("ran"));
    rereads.client(Search.WAGON);
    Lifecycle.Prepared seen = new Lifecycle(rereads).prepare(null, null);
    assertEquals("none", seen.snapshot().auth().mode());
    assertEquals(9100, seen.snapshot().bind().port());
  }
}
