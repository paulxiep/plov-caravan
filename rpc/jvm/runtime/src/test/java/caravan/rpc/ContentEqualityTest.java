package caravan.rpc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import caravan.rpc.internal.dispatch.Dispatcher;
import caravan.rpc.json.JsonValue;
import fixtures.conformance.Conformance;
import fixtures.maps.Maps;
import java.nio.charset.StandardCharsets;
import java.util.IdentityHashMap;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CompletionStage;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;
import org.junit.jupiter.api.Test;

/**
 * A value an author gives is checked by its content, never by Java's idea of a key: a map whose
 * two keys spell one name (two distinct {@code new String("red")} in an {@code IdentityHashMap})
 * is refused before anything is sent, and a provider that returns one is a reported {@code 500
 * internal}, at any depth and in a declared error's details. The same name in two different
 * objects is fine.
 */
class ContentEqualityTest {
  /** Two keys that spell "red", as two objects. */
  static Map<String, Long> twice() {
    Map<String, Long> counts = new IdentityHashMap<>();
    counts.put(new String("red"), 1L);
    counts.put(new String("red"), 2L);
    return counts;
  }

  private static Throwable failure(CompletableFuture<?> call) throws Exception {
    try {
      call.get(10, TimeUnit.SECONDS);
    } catch (ExecutionException e) {
      return RpcError.unwrap(e);
    }
    throw new AssertionError("the call did not fail");
  }

  private static Conformance.EchoCollectionsArgs collections(Map<String, Long> counts) {
    return Conformance.EchoCollectionsArgs.of(List.of("a"), counts, Conformance.Mode.FAST, new Conformance.BinaryRecord("n", null, new byte[] {1}));
  }

  @Test
  void aCallerMapWithANameTwiceIsRefusedBeforeAnyIo() throws Exception {
    AtomicInteger attempts = new AtomicInteger();
    try (RawPeer peer = new RawPeer(RawPeer.stall())) {
      Conformance client = Caravan.inProcess().client(Conformance.WAGON,
          ClientOptions.defaults().withUrl(peer.url()).withToken("t").withAttemptObserver(a -> attempts.incrementAndGet()));
      Throwable refused = failure(client.echoCollections(CallContext.background(), collections(twice())));
      Thread.sleep(100);
      assertEquals(RpcContractError.class, refused.getClass(), String.valueOf(refused));
      assertEquals(0, ((RpcContractError) refused).status());
      assertEquals("bad-argument", ((RpcContractError) refused).code());
      assertEquals("Conformance.echo_collections: counts: the name \"red\" is given twice", refused.getMessage());
      assertEquals("0,0,0", attempts.get() + "," + peer.accepted.get() + "," + peer.requestLines.get());
    }
  }

  @Test
  void aNestedMapWithANameTwiceIsRefusedAndOneNameInTwoObjectsIsNot() throws Exception {
    AtomicInteger attempts = new AtomicInteger();
    try (RawPeer peer = new RawPeer(RawPeer.stall())) {
      Maps client = Caravan.inProcess().client(Maps.WAGON,
          ClientOptions.defaults().withUrl(peer.url()).withToken("t").withAttemptObserver(a -> attempts.incrementAndGet()));
      Map<String, Map<String, Long>> nested = new LinkedHashMap<>();
      nested.put("a", Map.of("red", 1L));
      nested.put("b", twice());
      Throwable refused = failure(client.echoMaps(CallContext.background(), Maps.EchoMapsArgs.of(nested, new Maps.Pair(Map.of(), Map.of()))));
      assertEquals("Maps.echo_maps: nested[\"b\"]: the name \"red\" is given twice", refused.getMessage());
      refused = failure(client.echoMaps(CallContext.background(), Maps.EchoMapsArgs.of(Map.of(), new Maps.Pair(Map.of("red", 1L), twice()))));
      assertEquals("Maps.echo_maps: pair.right: the name \"red\" is given twice", refused.getMessage());
      Thread.sleep(100);
      assertEquals("0,0,0", attempts.get() + "," + peer.accepted.get() + "," + peer.requestLines.get());
    }
    // One name in two different objects, at every level: sent and answered.
    List<Throwable> reports = new CopyOnWriteArrayList<>();
    Loopback wire = new Loopback().serve("peer.test:8080", served(new Echo(), reports));
    Maps client = Caravan.create(Map.of(), wire).client(Maps.WAGON, ClientOptions.defaults().withUrl("http://peer.test:8080").withToken(WireVectors.SHARED_TOKEN));
    Map<String, Map<String, Long>> nested = new LinkedHashMap<>();
    nested.put("a", Map.of("red", 1L));
    nested.put("b", Map.of("red", 2L));
    Maps.Pair pair = new Maps.Pair(Map.of("red", 1L), Map.of("red", 2L));
    assertEquals(pair, client.echoMaps(CallContext.background(), Maps.EchoMapsArgs.of(nested, pair)).get(10, TimeUnit.SECONDS));
    assertEquals(List.of(), reports);
  }

  /** A Maps provider that echoes the pair, returns two keys spelling one name, or fails with them in its details, as told. */
  static final class Echo implements Maps.Provider {
    volatile String mode = "echo";

    @Override
    public CompletionStage<Maps.Pair> echoMaps(CallContext ctx, Maps.EchoMapsInput args) {
      switch (mode) {
        case "result":
          return CompletableFuture.completedFuture(new Maps.Pair(Map.of("red", 1L), twice()));
        case "details":
          return CompletableFuture.failedFuture(new Maps.Crowded("crowded", new Maps.Crowd(twice())));
        default:
          return CompletableFuture.completedFuture(args.pair());
      }
    }
  }

  static Dispatcher served(Maps.Provider provider, List<Throwable> reports) {
    Caravan runtime = Caravan.inProcess();
    runtime.provide(Maps.WAGON, provider);
    return new Dispatcher(new Dispatcher.Options(List.of(new Dispatcher.Served(runtime.route(Maps.WAGON), null)), "bearer", WireVectors.SHARED_TOKEN,
        WireVectors.MAX_BODY_BYTES, () -> true, reports::add, Runnable::run));
  }

  private static String answer(Dispatcher dispatcher, String path, String identity, String args) {
    byte[] body = ("{\"args\":" + args + "}").getBytes(StandardCharsets.UTF_8);
    List<Dispatcher.Header> headers = List.of(new Dispatcher.Header("Content-Type", "application/json"), new Dispatcher.Header("X-Caravan-Rpc-Version", "2"),
        new Dispatcher.Header("X-Caravan-Rpc-Interface", identity), new Dispatcher.Header("Authorization", "Bearer " + WireVectors.SHARED_TOKEN));
    Dispatcher.Response response = dispatcher.dispatch(new Dispatcher.Head("POST", path, headers, Dispatcher.Framing.length(body.length)), limit -> body)
        .join();
    return response.status() + " " + response.text();
  }

  @Test
  void aProviderResultOrDetailsWithANameTwiceIsAReported500() {
    // echo_collections returning the map.
    List<Throwable> reports = new CopyOnWriteArrayList<>();
    Dispatcher conformance = WireVectorsTest.peer(Caravan.inProcess(), new ConformanceProvider(null) {
      @Override
      public CompletionStage<Conformance.EchoCollections> echoCollections(CallContext ctx, Conformance.EchoCollectionsInput args) {
        return CompletableFuture.completedFuture(new Conformance.EchoCollections(twice(), args.items(), args.mode(), args.record()));
      }
    }, reports);
    assertEquals("500 {\"ok\":false,\"error\":{\"code\":\"internal\",\"message\":\"encode result: result.counts: the name \\\"red\\\" is given twice\"}}",
        answer(conformance, "/_caravan/rpc/Conformance/echo_collections", Conformance.WAGON.identity(),
            "{\"items\":[\"a\"],\"counts\":{\"red\":1},\"mode\":\"fast\",\"record\":{\"name\":\"n\",\"payload\":\"AQ==\"}}"));
    assertEquals(1, reports.size(), reports.toString());
    // In a nested struct's map, and in a declared error's details.
    Echo echo = new Echo();
    reports.clear();
    Dispatcher maps = served(echo, reports);
    String args = "{\"nested\":{},\"pair\":{\"left\":{},\"right\":{}}}";
    echo.mode = "result";
    assertEquals("500 {\"ok\":false,\"error\":{\"code\":\"internal\",\"message\":\"encode result: result.right: the name \\\"red\\\" is given twice\"}}",
        answer(maps, "/_caravan/rpc/Maps/echo_maps", Maps.WAGON.identity(), args));
    assertEquals(1, reports.size(), reports.toString());
    echo.mode = "details";
    reports.clear();
    String details = answer(maps, "/_caravan/rpc/Maps/echo_maps", Maps.WAGON.identity(), args);
    assertTrue(details.startsWith("500 {\"ok\":false,\"error\":{\"code\":\"internal\",\"message\":\"encode error details: "), details);
    assertTrue(details.endsWith("counts: the name \\\"red\\\" is given twice\"}}"), details);
    assertEquals(1, reports.size(), reports.toString());
  }

  @Test
  void aJsonObjectWithANameTwiceCannotBeMade() {
    Map<String, JsonValue> members = new IdentityHashMap<>();
    members.put(new String("red"), JsonValue.NumberValue.of(1));
    members.put(new String("red"), JsonValue.NumberValue.of(2));
    IllegalArgumentException refused = assertThrows(IllegalArgumentException.class, () -> new JsonValue.ObjectValue(members));
    assertEquals("the name \"red\" is given twice", refused.getMessage());
  }
}
