package caravan.rpc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertTrue;

import caravan.rpc.internal.codec.MethodCodec;
import caravan.rpc.internal.dispatch.Dispatcher;
import caravan.rpc.json.JsonValue;
import fixtures.conformance.Conformance;
import java.time.Duration;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.concurrent.atomic.AtomicInteger;
import org.junit.jupiter.api.Test;

/**
 * The shared wire vectors in process: every {@code server-raw} and {@code health} vector against
 * the dispatcher serving the reference interface's provider; every {@code call} vector without a
 * peer fault through a client, the call layer and the dispatcher of a second runtime (a vector
 * with a peer fault goes through the socket client against a raw peer, in {@link PeerFaultsTest}).
 * The described run's rule applies: a bare {@code Conformance} header is sent as the binding's
 * identity.
 */
class WireVectorsTest {
  private static final String IDENTITY = Conformance.WAGON.identity();
  private static final String PEER = "http://peer.test:8080";
  private static final String DOWNSTREAM = "http://downstream.test:8081";

  /** A dispatcher serving {@code provider} as the vectors' peer: bearer with the shared token, their body limit. */
  static Dispatcher peer(Caravan runtime, ConformanceProvider provider, List<Throwable> reports) {
    runtime.provide(Conformance.WAGON, provider);
    return new Dispatcher(new Dispatcher.Options(List.of(new Dispatcher.Served(runtime.route(Conformance.WAGON), null)), "bearer", WireVectors.SHARED_TOKEN,
        WireVectors.MAX_BODY_BYTES, () -> true, reports::add, Runnable::run));
  }

  private static Dispatcher.Response raw(Dispatcher dispatcher, JsonValue.ObjectValue vector, AtomicInteger reads) {
    List<Dispatcher.Header> headers = new ArrayList<>();
    JsonValue.ObjectValue given = WireVectors.object(vector, "headers");
    if (given != null) {
      for (Map.Entry<String, JsonValue> header : given.members().entrySet()) {
        String value = ((JsonValue.StringValue) header.getValue()).value();
        if (header.getKey().equalsIgnoreCase("X-Caravan-Rpc-Interface") && value.equals("Conformance")) {
          value = IDENTITY;
        }
        headers.add(new Dispatcher.Header(header.getKey(), value));
      }
    }
    byte[] body = WireVectors.rawBody(vector);
    Dispatcher.Framing framing = body.length == 0 ? Dispatcher.Framing.NONE : Dispatcher.Framing.length(body.length);
    Dispatcher.Head head = new Dispatcher.Head(Repository.string(vector, "http_method"), Repository.string(vector, "path"), headers, framing);
    return dispatcher.dispatch(head, limit -> {
      reads.incrementAndGet();
      return body.length > limit ? null : body;
    }).join();
  }

  @Test
  void serverRawAndHealthVectors() {
    List<Throwable> reports = new CopyOnWriteArrayList<>();
    ConformanceProvider provider = new ConformanceProvider(null);
    Dispatcher dispatcher = peer(Caravan.inProcess(), provider, reports);
    List<String> failures = new ArrayList<>();
    int ran = 0;
    String knownBody = null;
    String unknownBody = null;
    for (JsonValue.ObjectValue vector : WireVectors.all()) {
      String kind = Repository.string(vector, "kind");
      if (!kind.equals("server-raw") && !kind.equals("health") || Repository.string(vector, "id").equals(BARE_ONLY)) {
        continue;
      }
      ran++;
      String id = Repository.string(vector, "id");
      AtomicInteger reads = new AtomicInteger();
      Dispatcher.Response response = raw(dispatcher, vector, reads);
      String path = Repository.string(vector, "path");
      MethodCodec method = path.startsWith("/_caravan/rpc/Conformance/") ? Conformance.WAGON.codec.method(path.substring("/_caravan/rpc/Conformance/".length())) : null;
      if (!response.headers().equals(Dispatcher.ANSWER_HEADERS)) {
        failures.add(id + ": headers " + response.headers());
      }
      JsonValue.ObjectValue answer = (JsonValue.ObjectValue) WireVectors.parse(response.body());
      WireVectors.Observed observed;
      if (response.status() == 200 && answer.members().get("ok") == JsonValue.BooleanValue.TRUE) {
        observed = WireVectors.Observed.ok(answer.members().get("result"));
      } else {
        JsonValue.ObjectValue error = (JsonValue.ObjectValue) answer.members().get("error");
        observed = new WireVectors.Observed("error", null, null, response.status(), Repository.string(error, "code"), Repository.string(error, "message"),
            error.members().get("details"), false);
      }
      if (kind.equals("health")) {
        observed = new WireVectors.Observed(observed.outcome(), null, null, response.status(), null, null, null, false);
        if (response.text().contains("Conformance")) {
          failures.add(id + ": the health body names an interface");
        }
      }
      String mismatch = WireVectors.mismatch(vector, observed, method);
      if (mismatch == null && response.status() != WireVectors.number(WireVectors.object(vector, "expect"), "status", response.status())) {
        mismatch = "status " + response.status();
      }
      if (mismatch != null) {
        failures.add(id + ": " + mismatch + " (" + response.text() + ")");
      }
      // A refusal before step 6 asks for no byte of the body.
      if ((response.status() == 405 || observed.code() != null && EARLY.contains(observed.code())) && reads.get() != 0) {
        failures.add(id + ": the body was read for a refusal before step 6");
      }
      if ("interface-mismatch".equals(observed.code()) && !mentionsOnce(observed.message(), IDENTITY)) {
        failures.add(id + ": the refusal does not name " + IDENTITY + " exactly once: " + observed.message());
      }
      if (id.equals("raw-step2-invalid-auth-known-interface")) {
        knownBody = response.text();
      }
      if (id.equals("raw-step2-invalid-auth-unknown-interface")) {
        unknownBody = response.text();
      }
    }
    System.out.println("wire vectors: server-raw and health " + (ran - failures.size()) + " of " + ran + " passed");
    assertEquals(List.of(), failures);
    assertEquals(78, ran);
    assertEquals(knownBody, unknownBody, "a 401 for a known and an unknown interface");
  }

  // The one vector whose outcome differs for a described provider; versions.json restates it.
  // The codes of steps 1 to 5.
  private static final List<String> EARLY = List.of("unsupported-version", "unauthenticated", "unavailable", "unknown-interface", "unknown-method",
      "interface-mismatch");

  private static final String BARE_ONLY = "raw-step5-interface-version-suffix-on-undescribed-beats-body";

  @Test
  void describedProviderCasesOfVersions() {
    List<Throwable> reports = new CopyOnWriteArrayList<>();
    Dispatcher dispatcher = peer(Caravan.inProcess(), new ConformanceProvider(null), reports);
    JsonValue.ObjectValue versions = Repository.json(Repository.ROOT.resolve("conformance/vectors/versions.json"));
    List<String> failures = new ArrayList<>();
    int ran = 0;
    boolean restated = false;
    for (JsonValue item : ((JsonValue.ArrayValue) versions.members().get("described")).items()) {
      JsonValue.ObjectValue c = (JsonValue.ObjectValue) item;
      ran++;
      String id = Repository.string(c, "id");
      restated |= BARE_ONLY.equals(Repository.string(c, "replaces"));
      List<Dispatcher.Header> headers = new ArrayList<>(List.of(new Dispatcher.Header("Content-Type", "application/json"),
          new Dispatcher.Header("X-Caravan-Rpc-Version", "2"), new Dispatcher.Header("Authorization", "Bearer " + WireVectors.SHARED_TOKEN)));
      String header = Repository.string(c, "header");
      if (header != null) {
        headers.add(new Dispatcher.Header("X-Caravan-Rpc-Interface", header));
      }
      long repeat = WireVectors.number(c, "repeat_body_bytes", 0);
      byte[] body = repeat > 0 ? WireVectors.rawBody(c) : WireVectors.callBody(c);
      String name = Repository.string(c, "method");
      AtomicInteger reads = new AtomicInteger();
      Dispatcher.Response response = dispatcher.dispatch(new Dispatcher.Head("POST", "/_caravan/rpc/Conformance/" + name, headers,
          Dispatcher.Framing.length(body.length)), limit -> {
            reads.incrementAndGet();
            return body.length > limit ? null : body;
          }).join();
      JsonValue.ObjectValue answer = (JsonValue.ObjectValue) WireVectors.parse(response.body());
      WireVectors.Observed observed;
      if (answer.members().get("ok") == JsonValue.BooleanValue.TRUE) {
        observed = WireVectors.Observed.ok(answer.members().get("result"));
      } else {
        JsonValue.ObjectValue error = (JsonValue.ObjectValue) answer.members().get("error");
        observed = new WireVectors.Observed("error", null, null, response.status(), Repository.string(error, "code"), Repository.string(error, "message"),
            error.members().get("details"), false);
        if (WireVectors.object(c, "expect").members().get("details") == JsonValue.NullValue.NULL && error.members().containsKey("details")) {
          failures.add(id + ": the answer has a details key");
        }
      }
      String mismatch = WireVectors.mismatch(c, observed, Conformance.WAGON.codec.method(name));
      if (mismatch == null && response.status() != WireVectors.number(WireVectors.object(c, "expect"), "status", response.status())) {
        mismatch = "status " + response.status();
      }
      if (mismatch != null) {
        failures.add(id + ": " + mismatch + " (" + response.text() + ")");
      }
      if ("interface-mismatch".equals(observed.code()) && (!mentionsOnce(observed.message(), IDENTITY) || reads.get() != 0)) {
        failures.add(id + ": the refusal does not name " + IDENTITY + " exactly once, or read the body: " + observed.message());
      }
    }
    System.out.println("versions: described provider cases " + (ran - failures.size()) + " of " + ran + " passed");
    assertEquals(List.of(), failures);
    assertTrue(restated, BARE_ONLY + " is restated");
  }

  private static boolean mentionsOnce(String message, String identity) {
    int first = message.indexOf(identity);
    return first >= 0 && message.indexOf(identity, first + 1) < 0;
  }

  @Test
  void callVectorsThroughTheClientAndADispatcher() {
    List<Throwable> reports = new CopyOnWriteArrayList<>();
    Loopback wire = new Loopback();
    // The second hop: a provider in its own runtime.
    wire.serve("downstream.test:8081", peer(Caravan.inProcess(), new ConformanceProvider(null), reports));
    // The peer: its provider forwards echo_trace through a client of its own runtime.
    Caravan peerRuntime = Caravan.create(Map.of(), wire);
    Conformance onward = peerRuntime.client(Conformance.WAGON, ClientOptions.defaults().withUrl(DOWNSTREAM).withToken(WireVectors.SHARED_TOKEN));
    wire.serve("peer.test:8080", peer(peerRuntime, new ConformanceProvider(onward), reports));

    Caravan callers = Caravan.create(Map.of(), wire);
    MethodCodecs methods = new MethodCodecs();
    List<String> failures = new ArrayList<>();
    List<String> ran = new ArrayList<>();
    for (JsonValue.ObjectValue vector : WireVectors.ofKind("call")) {
      if (vector.members().containsKey("peer_fault")) {
        continue;
      }
      String id = Repository.string(vector, "id");
      ran.add(id);
      String token = vector.members().containsKey("token") ? Repository.string(vector, "token") : WireVectors.SHARED_TOKEN;
      ClientOptions options = ClientOptions.defaults().withUrl(PEER).withToken(token);
      long timeout = WireVectors.number(vector, "timeout_ms", 0);
      if (timeout > 0) {
        options = options.withTimeout(Duration.ofMillis(timeout));
      }
      Conformance client = callers.client(Conformance.WAGON, options);
      CallContext ctx = CallContext.background();
      JsonValue.ObjectValue trace = WireVectors.object(vector, "trace");
      if (trace != null) {
        ctx = ctx.withTrace(nullToEmpty(Repository.string(trace, "traceparent")), nullToEmpty(Repository.string(trace, "tracestate")));
      }
      MethodCodec method = methods.of(Repository.string(vector, "method"));
      WireVectors.Observed observed;
      try {
        Object result = method.call(client, ctx, WireVectors.callArgs(method, vector)).join();
        observed = WireVectors.Observed.ok(WireVectors.parse(method.encodeResult(result)));
      } catch (RuntimeException thrown) {
        observed = WireVectors.error(Conformance.WAGON, thrown);
      }
      String mismatch = WireVectors.mismatch(vector, observed, method);
      if (mismatch != null) {
        failures.add(id + ": " + mismatch);
      }
    }
    System.out.println("wire vectors: call without a peer fault " + (ran.size() - failures.size()) + " of " + ran.size() + " passed: " + String.join(" ", ran));
    assertEquals(List.of(), failures);
    assertEquals(16, ran.size());
  }

  private static String nullToEmpty(String text) {
    return text == null ? "" : text;
  }

  /** The reference interface's methods by wire name. */
  static final class MethodCodecs {
    MethodCodec of(String name) {
      MethodCodec method = Conformance.WAGON.codec.method(name);
      if (method == null) {
        throw new AssertionError("no method " + name);
      }
      return method;
    }
  }

  @Test
  void aDeclaredErrorReachesTheCallerAsItsClassAndAnUndeclaredOneAsTheGenericError() {
    Loopback wire = new Loopback();
    List<Throwable> reports = new CopyOnWriteArrayList<>();
    wire.serve("peer.test:8080", peer(Caravan.inProcess(), new ConformanceProvider(null), reports));
    Conformance client = Caravan.create(Map.of(), wire).client(Conformance.WAGON, ClientOptions.defaults().withUrl(PEER).withToken(WireVectors.SHARED_TOKEN));
    CompletableFuture<String> declined = client.failLogical(CallContext.background(), Conformance.FailLogicalArgs.of("CardDeclined", "no").withWithDetails(true));
    Throwable failure = RpcError.unwrap(org.junit.jupiter.api.Assertions.assertThrows(RuntimeException.class, declined::join));
    assertTrue(failure instanceof Conformance.CardDeclined, String.valueOf(failure));
    assertEquals(new Conformance.CardDeclinedDetails("amount", false), ((Conformance.CardDeclined) failure).details());
    CompletableFuture<String> other = client.failLogical(CallContext.background(), Conformance.FailLogicalArgs.of("ValidationFailed", "bad").withWithDetails(true));
    failure = RpcError.unwrap(org.junit.jupiter.api.Assertions.assertThrows(RuntimeException.class, other::join));
    assertEquals(RpcRemoteError.class, failure.getClass());
    assertEquals(WireVectors.parse("{\"field\":\"amount\",\"retryable\":false}"), ((RpcRemoteError) failure).details());
    CompletableFuture<String> limit = client.failLogical(CallContext.background(), Conformance.FailLogicalArgs.of("LimitExceeded", "slow down"));
    failure = RpcError.unwrap(org.junit.jupiter.api.Assertions.assertThrows(RuntimeException.class, limit::join));
    assertEquals(Conformance.LimitExceeded.class, failure.getClass());
    assertEquals(List.of(), reports);
  }
}
