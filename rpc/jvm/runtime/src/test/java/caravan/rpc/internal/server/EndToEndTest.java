package caravan.rpc.internal.server;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertInstanceOf;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import caravan.rpc.AttemptObserver;
import caravan.rpc.CallContext;
import caravan.rpc.Caravan;
import caravan.rpc.ClientOptions;
import caravan.rpc.RpcAuthError;
import caravan.rpc.RpcError;
import caravan.rpc.RpcTransportError;
import fixtures.conformance.Conformance;
import java.time.Duration;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CompletionException;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.concurrent.atomic.AtomicLong;
import org.junit.jupiter.api.Test;

/**
 * The SDK's own client against the SDK's own listener, over loopback: an ordinary call, an early
 * {@code 401} on a 4 MiB body read
 * whole, then a drain with a held call and a silent connection open under the default 60 s head:
 * a new call {@code 503}, a wrong token {@code 401}, health {@code 503}, the held call {@code 200},
 * the drain over with its answer, and every count as it should be.
 */
class EndToEndTest {
  private final Fixture fixture = new Fixture();
  private final AtomicInteger attempts = new AtomicInteger();

  private Conformance client(Listener l, String token) {
    AttemptObserver counting = address -> attempts.incrementAndGet();
    ClientOptions options = ClientOptions.defaults().withUrl("http://127.0.0.1:" + l.address().getPort()).withToken(token)
        .withTimeout(Duration.ofSeconds(6)).withAttemptObserver(counting);
    return Caravan.inProcess().client(Conformance.WAGON, options);
  }

  private static RpcError failure(CompletableFuture<?> call) {
    CompletionException e = assertThrows(CompletionException.class, call::join);
    return assertInstanceOf(RpcError.class, RpcError.unwrap(e));
  }

  @Test
  void theSdksClientAndListenerTogether() throws Exception {
    try (Listener l = Listener.start(Fixture.LOOPBACK, fixture.options(), ListenerLimits.defaults().withWorkers(12), fixture.ownership())) {
      l.serve();
      Conformance good = client(l, Fixture.TOKEN);
      Conformance bad = client(l, "wrong");
      CallContext ctx = CallContext.background();
      good.ping(ctx, Conformance.PingArgs.of()).get(7, TimeUnit.SECONDS);
      RpcError refused = failure(bad.echoBytes(ctx, Conformance.EchoBytesArgs.of(new byte[4 << 20])));
      assertInstanceOf(RpcAuthError.class, refused, refused.toString());
      assertEquals(1, fixture.provider.runs.get());
      assertTrue(Fixture.waitFor(() -> l.connectionCount() == 0, 3000), Fixture.state(l));
      System.out.println("PASS e2e ordinary 200 and early 401 on 4 MiB read whole, provider runs=" + fixture.provider.runs.get());

      try (RawClient silent = new RawClient(l.address().getPort()).reading()) {
        assertTrue(Fixture.waitFor(() -> l.threadsRunning() == 1, 1000));
        long t0 = System.nanoTime();
        CompletableFuture<String> held = good.asyncEcho(ctx, Conformance.AsyncEchoArgs.of("held").withDelayMs(1600));
        assertTrue(Fixture.waitFor(() -> fixture.provider.runs.get() == 2, 2000));
        AtomicLong doneAt = new AtomicLong(-1);
        CompletableFuture<Void> drained = l.drain().thenRun(() -> doneAt.set(System.nanoTime()));
        assertFalse(drained.isDone(), "the held call was dropped");
        RpcError fresh = failure(good.ping(ctx, Conformance.PingArgs.of()));
        RpcError wrong = failure(bad.ping(ctx, Conformance.PingArgs.of()));
        try (RawClient health = new RawClient(l.address().getPort()).reading()) {
          health.send(Fixture.HEALTH);
          assertEquals(503, health.awaitAnswer(1500));
        }
        assertEquals("held", held.get(7, TimeUnit.SECONDS));
        long answered = Fixture.since(t0);
        drained.get(2, TimeUnit.SECONDS);
        silent.awaitEnded(500);
        assertInstanceOf(RpcTransportError.class, fresh, fresh.toString());
        assertEquals(503, ((RpcTransportError) fresh).status());
        assertEquals("unavailable", ((RpcTransportError) fresh).code());
        assertInstanceOf(RpcAuthError.class, wrong, wrong.toString());
        assertEquals("EOF", silent.how);
        assertEquals(2, fixture.provider.runs.get());
        assertEquals(5, attempts.get());
        assertTrue(l.socketClosed() && l.connectionCount() == 0 && l.threadsRunning() == 0 && l.heldCount() == 0, Fixture.state(l));
        assertEquals(1, fixture.released.get());
        System.out.println("PASS e2e drain: new=503 wrongToken=401 health=503 held=200 answeredMs=" + answered + " finishedMs=" + Fixture.ms(t0, doneAt.get())
            + " silent=" + silent.how + " attempts=" + attempts.get() + " providerRuns=" + fixture.provider.runs.get() + " " + Fixture.state(l)
            + " jdk=" + Fixture.jdk());
      }
    }
  }
}
