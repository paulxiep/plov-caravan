package caravan.rpc;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import fixtures.conformance.Conformance;
import java.nio.charset.StandardCharsets;
import java.time.Duration;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CompletionException;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.concurrent.atomic.AtomicReference;
import java.util.function.Function;
import org.junit.jupiter.api.Test;

/**
 * Calls through the public API ({@code wire/startup-v2.md} §4, §5; {@code wire/wire-v2.md} §5):
 * where each call goes, what is refused before any I/O, what is sent, and the future an author
 * receives for a remote call. The transport is the in-process {@link Loopback}; the SDK's HTTP
 * transport has its own tests.
 */
class CallsTest {
  private static final String PEER = "http://peer.test:8080";
  private static final String TOKEN = WireVectors.SHARED_TOKEN;

  private final List<Throwable> reports = new CopyOnWriteArrayList<>();

  private Loopback wireWithPeer(ConformanceProvider provider) {
    return new Loopback().serve("peer.test:8080", WireVectorsTest.peer(Caravan.inProcess(), provider, reports));
  }

  private static RuntimeException failure(CompletableFuture<?> call) {
    CompletionException thrown = assertThrows(CompletionException.class, call::join);
    return (RuntimeException) RpcError.unwrap(thrown);
  }

  @Test
  void theDestinationIsChosenAtEachCallASavedMethodReferenceIncluded() {
    ConformanceProvider remote = new ConformanceProvider(null);
    Loopback wire = wireWithPeer(remote);
    Map<String, String> settings = Map.of("CARAVAN_RPC_PEER_CONFORMANCE", PEER, "CARAVAN_RPC_TOKEN_CONFORMANCE", TOKEN);
    Caravan rpc = Caravan.create(settings, wire);
    Conformance client = rpc.client(Conformance.WAGON);
    Function<CallContext, CompletableFuture<Void>> saved = ctx -> client.ping(ctx, Conformance.PingArgs.of());
    // A peer is set: the call goes over the wire.
    saved.apply(CallContext.background()).join();
    assertEquals(1, remote.invocations.get());
    assertEquals(1, wire.requests.get());
    // This process begins serving the interface: the same saved reference now calls the provider here.
    ConformanceProvider local = new ConformanceProvider(null);
    rpc.provide(Conformance.WAGON, local);
    Runnable stop = rpc.own(List.of("Conformance"));
    saved.apply(CallContext.background()).join();
    assertEquals(1, local.invocations.get());
    assertEquals(1, wire.requests.get());
    // Serving ends: it goes over the wire again.
    stop.run();
    saved.apply(CallContext.background()).join();
    assertEquals(2, remote.invocations.get());
    assertEquals(2, wire.requests.get());
  }

  @Test
  void aLocalCalleeIsTheProviderRegisteredWhenTheCallIsMade() {
    Loopback wire = new Loopback();
    Caravan rpc = Caravan.create(Map.of(), wire);
    Conformance client = rpc.client(Conformance.WAGON);
    RuntimeException missing = failure(client.ping(CallContext.background(), Conformance.PingArgs.of()));
    assertEquals(RpcContractError.class, missing.getClass());
    assertEquals("no-provider", ((RpcContractError) missing).code());
    assertEquals(0, ((RpcContractError) missing).status());
    assertTrue(missing.getMessage().contains("CARAVAN_RPC_PEER_CONFORMANCE"), missing.getMessage());
    ConformanceProvider provider = new ConformanceProvider(null);
    rpc.provide(Conformance.WAGON, provider);
    client.ping(CallContext.background(), Conformance.PingArgs.of()).join();
    assertEquals(1, provider.invocations.get());
    assertEquals(0, wire.starts.get());
  }

  @Test
  void aFunctionCalleeIsRefusedBeforeAnyIo() {
    Loopback wire = wireWithPeer(new ConformanceProvider(null));
    String peers = "{\"Conformance\":{\"mode\":\"function\",\"url\":\"https://fn.example.test/\"}}";
    Caravan rpc = Caravan.create(Map.of("CARAVAN_RPC_PEERS", peers), wire);
    Conformance client = rpc.client(Conformance.WAGON);
    RuntimeException refused = failure(client.ping(CallContext.background(), Conformance.PingArgs.of()));
    assertEquals("function-unsupported", ((RpcContractError) refused).code());
    assertEquals(0, ((RpcContractError) refused).status());
    assertEquals(0, wire.starts.get());
    assertEquals(0, wire.attempts.get());
  }

  @Test
  void settingsThatTheResolverRefusesFailTheClientAtOnce() {
    Caravan rpc = Caravan.create(Map.of("CARAVAN_RPC_PEER_CONFORMANCE", "ftp://nowhere"), new Loopback());
    StartupRefusal refusal = assertThrows(StartupRefusal.class, () -> rpc.client(Conformance.WAGON));
    assertEquals("peers-invalid", refusal.code());
    assertEquals(List.of("CARAVAN_RPC_PEER_CONFORMANCE"), refusal.names());
    assertEquals("caravan-rpc: refused: peers-invalid: CARAVAN_RPC_PEER_CONFORMANCE", refusal.line());
  }

  @Test
  void anInvalidCallFailsWithStatusZeroBeforeAnySend() {
    Loopback wire = wireWithPeer(new ConformanceProvider(null));
    Conformance client = Caravan.create(Map.of(), wire).client(Conformance.WAGON, ClientOptions.defaults().withUrl(PEER).withToken(TOKEN));
    List<CompletableFuture<?>> calls = List.of(
        client.echoScalars(CallContext.background(), Conformance.EchoScalarsArgs.of("s", 9007199254740992L, 1, true, null)),
        client.echoScalars(CallContext.background(), Conformance.EchoScalarsArgs.of("s", 1, Double.NaN, true, null)),
        client.echoScalars(CallContext.background(), Conformance.EchoScalarsArgs.of("\ud800", 1, 1, true, null)),
        client.echoCollections(CallContext.background(), Conformance.EchoCollectionsArgs.of(java.util.Arrays.asList("a", null), Map.of(),
            Conformance.Mode.FAST, new Conformance.BinaryRecord("r", null, new byte[0]))),
        client.ping(null, Conformance.PingArgs.of()),
        client.ping(CallContext.background(), null));
    for (CompletableFuture<?> call : calls) {
      RuntimeException refused = failure(call);
      assertEquals(RpcContractError.class, refused.getClass(), String.valueOf(refused));
      assertEquals("bad-argument", ((RpcContractError) refused).code());
      assertEquals(0, ((RpcContractError) refused).status());
    }
    assertEquals(0, wire.starts.get());
  }

  @Test
  void collectionsAndBytesChangedAfterTheCallChangeNothingSent() throws Exception {
    Loopback wire = wireWithPeer(new ConformanceProvider(null));
    wire.hold = true;
    Conformance client = Caravan.create(Map.of(), wire).client(Conformance.WAGON, ClientOptions.defaults().withUrl(PEER).withToken(TOKEN));
    List<String> items = new ArrayList<>(List.of("a", "b"));
    Map<String, Long> counts = new LinkedHashMap<>(Map.of("one", 1L));
    byte[] payload = {1, 2, 3};
    CompletableFuture<Conformance.EchoCollections> call = client.echoCollections(CallContext.background(),
        Conformance.EchoCollectionsArgs.of(items, counts, Conformance.Mode.SAFE, new Conformance.BinaryRecord("r", null, payload)));
    items.add("c");
    items.set(0, "changed");
    counts.put("two", 2L);
    payload[0] = 9;
    while (wire.bodies.isEmpty()) {
      Thread.sleep(5);
    }
    assertEquals("{\"args\":{\"items\":[\"a\",\"b\"],\"counts\":{\"one\":1},\"mode\":\"safe\",\"record\":{\"name\":\"r\",\"payload\":\"AQID\"}}}",
        new String(wire.bodies.get(0), StandardCharsets.UTF_8));
    call.cancel(true);
  }

  @Test
  void aRemoteCallSendsTheWireHeadersInOrderAndTheTraceContext() throws Exception {
    Loopback wire = wireWithPeer(new ConformanceProvider(null));
    Conformance client = Caravan.create(Map.of(), wire).client(Conformance.WAGON, ClientOptions.defaults().withUrl(PEER + "/").withToken(TOKEN));
    CallContext ctx = CallContext.background().withTrace("00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01", "k=v");
    Conformance.TraceReport report = client.echoTrace(ctx, Conformance.EchoTraceArgs.of()).get(5, TimeUnit.SECONDS);
    assertEquals(ctx.traceparent(), report.traceparent());
    assertEquals("k=v", report.tracestate());
    List<String> names = new ArrayList<>();
    wire.sent.get(0).headers().forEach(field -> names.add(field.name() + ": " + (field.name().equals("Authorization") ? "<hidden>" : field.value())));
    assertEquals(List.of("Content-Type: application/json", "X-Caravan-Rpc-Version: 2", "X-Caravan-Rpc-Interface: Conformance@1.2.0", "Authorization: <hidden>",
        "traceparent: " + ctx.traceparent(), "tracestate: k=v"), names);
    assertEquals("/_caravan/rpc/Conformance/echo_trace", wire.sent.get(0).path());
    assertEquals("http://peer.test:8080/", wire.sent.get(0).peer().toString());
  }

  @Test
  void aTraceCrossesExecutorsAndASecondHop() throws Exception {
    Loopback wire = new Loopback();
    wire.serve("downstream.test:8081", WireVectorsTest.peer(Caravan.inProcess(), new ConformanceProvider(null), reports));
    Caravan middle = Caravan.create(Map.of("CARAVAN_RPC_PEER_CONFORMANCE", "http://downstream.test:8081", "CARAVAN_RPC_TOKEN_CONFORMANCE", TOKEN), wire);
    Conformance onward = middle.client(Conformance.WAGON);
    wire.serve("peer.test:8080", WireVectorsTest.peer(Caravan.inProcess(), new ConformanceProvider(onward), reports));
    Conformance client = Caravan.create(Map.of(), wire).client(Conformance.WAGON, ClientOptions.defaults().withUrl(PEER).withToken(TOKEN));
    CallContext ctx = CallContext.background().withTrace("00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01", "vendor=one");
    // The caller hops executors too: the context travels as an argument.
    Conformance.TraceReport report = CompletableFuture.supplyAsync(() -> ctx)
        .thenCompose(c -> client.echoTrace(c, Conformance.EchoTraceArgs.of().withForward(true).withText("hop")))
        .get(5, TimeUnit.SECONDS);
    assertEquals(ctx.traceparent(), report.traceparent());
    assertEquals(ctx.traceparent(), report.forwarded().traceparent());
    assertEquals("vendor=one", report.forwarded().tracestate());
    assertEquals("hop", report.forwarded().text());
    assertEquals(2, wire.requests.get());
  }

  @Test
  void endingTheAuthorsFutureAbortsTheExchangeBeforeAnyDependentRuns() throws Exception {
    Loopback wire = wireWithPeer(new ConformanceProvider(null));
    wire.hold = true;
    Conformance client = Caravan.create(Map.of(), wire).client(Conformance.WAGON, ClientOptions.defaults().withUrl(PEER).withToken(TOKEN));
    List<String> seen = new ArrayList<>();
    List<Function<CompletableFuture<Void>, Boolean>> enders = List.of(
        f -> f.cancel(true),
        f -> f.complete(null),
        f -> f.completeExceptionally(new IllegalStateException("by hand")),
        f -> {
          f.obtrudeValue(null);
          return true;
        },
        f -> {
          f.obtrudeException(new IllegalStateException("by hand"));
          return true;
        });
    int expectedAborts = 0;
    for (Function<CompletableFuture<Void>, Boolean> end : enders) {
      CompletableFuture<Void> call = client.ping(CallContext.background(), Conformance.PingArgs.of());
      while (wire.requests.get() <= expectedAborts) {
        Thread.sleep(2);
      }
      int abortsBefore = wire.aborts.get();
      AtomicInteger abortsSeenByDependent = new AtomicInteger(-1);
      call.whenComplete((r, e) -> abortsSeenByDependent.set(wire.aborts.get()));
      assertTrue(end.apply(call));
      expectedAborts++;
      assertEquals(abortsBefore + 1, wire.aborts.get());
      seen.add(String.valueOf(abortsSeenByDependent.get() - abortsBefore));
    }
    // Each dependent ran after its exchange was aborted.
    assertEquals(List.of("1", "1", "1", "1", "1"), seen);
  }

  @Test
  void aDerivedStageStopsNothing() throws Exception {
    Loopback wire = wireWithPeer(new ConformanceProvider(null));
    Conformance client = Caravan.create(Map.of(), wire).client(Conformance.WAGON, ClientOptions.defaults().withUrl(PEER).withToken(TOKEN));
    CompletableFuture<String> call = client.asyncEcho(CallContext.background(), Conformance.AsyncEchoArgs.of("x").withDelayMs(100));
    CompletableFuture<String> derived = call.thenApply(s -> s + "!");
    assertTrue(derived.cancel(true));
    assertEquals("x", call.get(5, TimeUnit.SECONDS));
    assertEquals(0, wire.aborts.get());
  }

  @Test
  void theDeadlineIsTheEarlierOfTheTimeoutAndTheContexts() {
    Loopback wire = wireWithPeer(new ConformanceProvider(null));
    wire.hold = true;
    Conformance client = Caravan.create(Map.of(), wire).client(Conformance.WAGON,
        ClientOptions.defaults().withUrl(PEER).withToken(TOKEN).withTimeout(Duration.ofSeconds(30)));
    long start = System.nanoTime();
    RuntimeException expired = failure(client.ping(CallContext.background().withTimeout(Duration.ofMillis(200)), Conformance.PingArgs.of()));
    long tookMs = (System.nanoTime() - start) / 1_000_000;
    assertEquals(RpcTransportError.class, expired.getClass());
    assertTrue(((RpcTransportError) expired).timedOut());
    assertTrue(((RpcTransportError) expired).requestWritten());
    assertTrue(expired.getMessage().contains(" by the call context's deadline, "), expired.getMessage());
    assertTrue(tookMs >= 200 && tookMs < 400 + 200, "took " + tookMs + " ms");
  }

  @Test
  void theBlockingViewTakesTheSamePath() throws Exception {
    Loopback wire = wireWithPeer(new ConformanceProvider(null));
    Caravan rpc = Caravan.create(Map.of(), wire);
    Conformance.Blocking blocking = rpc.blocking(Conformance.WAGON, ClientOptions.defaults().withUrl(PEER).withToken(TOKEN));
    assertEquals("x", blocking.asyncEcho(CallContext.background(), Conformance.AsyncEchoArgs.of("x")));
    Conformance.CardDeclined declined = assertThrows(Conformance.CardDeclined.class,
        () -> blocking.failLogical(CallContext.background(), Conformance.FailLogicalArgs.of("CardDeclined", "no").withWithDetails(true)));
    assertEquals("amount", declined.details().field());
    // An interrupt while waiting ends the call: the exchange is aborted.
    wire.hold = true;
    AtomicReference<Throwable> thrown = new AtomicReference<>();
    CountDownLatch done = new CountDownLatch(1);
    Thread waiter = new Thread(() -> {
      try {
        blocking.ping(CallContext.background(), Conformance.PingArgs.of());
      } catch (Throwable t) {
        thrown.set(t);
      }
      done.countDown();
    });
    waiter.start();
    while (wire.requests.get() < 3) {
      Thread.sleep(2);
    }
    waiter.interrupt();
    assertTrue(done.await(5, TimeUnit.SECONDS));
    assertSame(RpcInterruptedError.class, thrown.get().getClass());
    // The exchange was waiting for its answer: the request may have arrived.
    assertTrue(((RpcInterruptedError) thrown.get()).requestWritten());
    assertEquals(1, wire.aborts.get());
    assertEquals(3, wire.requests.get());
  }

  @Test
  void theAttemptObserverIsTheClientsAndALocalCallMakesNoAttempt() {
    Loopback wire = wireWithPeer(new ConformanceProvider(null));
    AtomicInteger attempts = new AtomicInteger();
    Caravan rpc = Caravan.create(Map.of(), wire);
    rpc.provide(Conformance.WAGON, new ConformanceProvider(null));
    rpc.client(Conformance.WAGON, ClientOptions.defaults().withAttemptObserver(address -> attempts.incrementAndGet()))
        .ping(CallContext.background(), Conformance.PingArgs.of()).join();
    assertEquals(0, attempts.get());
    rpc.client(Conformance.WAGON, ClientOptions.defaults().withUrl(PEER).withToken(TOKEN).withAttemptObserver(address -> attempts.incrementAndGet()))
        .ping(CallContext.background(), Conformance.PingArgs.of()).join();
    assertEquals(1, attempts.get());
    // An observer that throws stops the call before it connects; the request was not written.
    RuntimeException refused = failure(rpc.client(Conformance.WAGON, ClientOptions.defaults().withUrl(PEER).withToken(TOKEN).withAttemptObserver(address -> {
      throw new IllegalStateException("no");
    })).ping(CallContext.background(), Conformance.PingArgs.of()));
    assertFalse(((RpcTransportError) refused).requestWritten());
  }

  @Test
  void aForeignStageOfALocalProviderIsNeverAskedForAFuture() {
    Caravan rpc = Caravan.inProcess();
    rpc.provide(Conformance.WAGON, new ConformanceProvider(null) {
      @Override
      public java.util.concurrent.CompletionStage<String> asyncEcho(CallContext ctx, Conformance.AsyncEchoInput args) {
        DispatcherStepsTest.ForeignStage<String> stage = new DispatcherStepsTest.ForeignStage<>();
        stage.complete(args.text());
        return stage;
      }
    });
    assertEquals("x", rpc.client(Conformance.WAGON).asyncEcho(CallContext.background(), Conformance.AsyncEchoArgs.of("x")).join());
  }

  @Test
  void aRequestTheTransportRefusesFailsWithStatusZeroBeforeAnyIo() {
    AtomicInteger starts = new AtomicInteger();
    caravan.rpc.internal.http.Transport refusing = (request, listener) -> {
      starts.incrementAndGet();
      throw new IllegalArgumentException("a header value the transport cannot write");
    };
    Caravan rpc = Caravan.create(Map.of("CARAVAN_RPC_PEER_CONFORMANCE", PEER, "CARAVAN_RPC_TOKEN_CONFORMANCE", TOKEN), refusing);
    RuntimeException refused = failure(rpc.client(Conformance.WAGON).ping(CallContext.background(), Conformance.PingArgs.of()));
    assertEquals(0, ((RpcContractError) refused).status());
    assertEquals("bad-argument", ((RpcContractError) refused).code());
    assertEquals(1, starts.get());
  }

  @Test
  void theBoundOnCallsInFlightIsSetBeforeTheFirstRemoteCall() {
    Caravan rpc = Caravan.create(Map.of()).maxCallsInFlight(2);
    assertThrows(IllegalArgumentException.class, () -> rpc.maxCallsInFlight(0));
    Loopback wire = wireWithPeer(new ConformanceProvider(null));
    Caravan used = Caravan.create(Map.of(), wire);
    used.client(Conformance.WAGON, ClientOptions.defaults().withUrl(PEER).withToken(TOKEN)).ping(CallContext.background(), Conformance.PingArgs.of()).join();
    assertThrows(IllegalStateException.class, () -> used.maxCallsInFlight(4));
    assertSame(rpc, rpc.maxCallsInFlight(3));
  }

  @Test
  void theDispatcherAnswersWithTheEncodedBytes() {
    // The bytes a dispatcher answers are what the client decodes: a round trip of every scalar.
    Loopback wire = wireWithPeer(new ConformanceProvider(null));
    Conformance client = Caravan.create(Map.of(), wire).client(Conformance.WAGON, ClientOptions.defaults().withUrl(PEER).withToken(TOKEN));
    Conformance.EchoScalars got = client.echoScalars(CallContext.background(), Conformance.EchoScalarsArgs.of("\u00e9\ud83d\ude00", -9007199254740991L, -0.0, false, "m"))
        .join();
    assertEquals(new Conformance.EchoScalars(-0.0, false, "m", -9007199254740991L, "\u00e9\ud83d\ude00"), got);
    byte[] data = {0, (byte) 0xff, 1};
    assertArrayEquals(data, client.echoBytes(CallContext.background(), Conformance.EchoBytesArgs.of(data)).join());
  }

  @Test
  void twoGeneratedWagonsOfOneInterfaceAreASettingCollision() {
    // The provider binding in fixtures.conformance and a caller binding of the same description in
    // fixtures.other: two distinct wagons named Conformance (wire/startup-v2.md §2).
    Caravan rpc = Caravan.create(Map.of());
    rpc.provide(Conformance.WAGON, new ConformanceProvider(null));
    StartupRefusal refused = assertThrows(StartupRefusal.class, () -> rpc.client(fixtures.other.Conformance.WAGON));
    assertEquals("caravan-rpc: refused: setting-collision: Conformance", refused.line());
    assertEquals(List.of("Conformance"), refused.names());
    // Two clients and no provider: the second client is refused.
    Caravan two = Caravan.create(Map.of("CARAVAN_RPC_PEER_CONFORMANCE", "http://127.0.0.1:1"));
    two.client(Conformance.WAGON);
    refused = assertThrows(StartupRefusal.class, () -> two.client(fixtures.other.Conformance.WAGON));
    assertEquals("caravan-rpc: refused: setting-collision: Conformance", refused.line());
    // One wagon given twice is one registration.
    Caravan same = Caravan.create(Map.of());
    same.provide(Conformance.WAGON, new ConformanceProvider(null));
    same.client(Conformance.WAGON);
    same.client(Conformance.WAGON).ping(CallContext.background(), Conformance.PingArgs.of()).join();
  }

  @Test
  void aStartupRefusalSortsItsNamesAndKeepsEachOnce() {
    StartupRefusal refusal = new StartupRefusal("peers-invalid", List.of("CARAVAN_RPC_PEER_B", "CARAVAN_RPC_PEERS", "CARAVAN_RPC_PEER_A", "CARAVAN_RPC_PEERS"));
    assertEquals(List.of("CARAVAN_RPC_PEERS", "CARAVAN_RPC_PEER_A", "CARAVAN_RPC_PEER_B"), refusal.names());
    assertEquals("caravan-rpc: refused: peers-invalid: CARAVAN_RPC_PEERS,CARAVAN_RPC_PEER_A,CARAVAN_RPC_PEER_B", refusal.line());
  }
}
