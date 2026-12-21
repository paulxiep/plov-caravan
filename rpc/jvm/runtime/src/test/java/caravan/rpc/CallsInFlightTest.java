package caravan.rpc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

import fixtures.conformance.Conformance;
import java.time.Duration;
import java.util.Map;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;
import org.junit.jupiter.api.Test;

/**
 * {@link Caravan#maxCallsInFlight(int)} through the public API, on whichever thread model the
 * build's JDK gives (platform threads on Java 17, virtual threads on 21 and later): with a bound of
 * one and the first call held by a peer that never answers, a second call with a 350 ms deadline
 * expires waiting, with nothing written; the peer sees one connection and one request line in all.
 */
class CallsInFlightTest {
  @Test
  void anExplicitBoundHoldsOnEitherThreadModel() throws Exception {
    AtomicInteger attempts = new AtomicInteger();
    try (RawPeer peer = new RawPeer(RawPeer.stall())) {
      Caravan rpc = Caravan.create(Map.of()).maxCallsInFlight(1);
      Conformance client = rpc.client(Conformance.WAGON,
          ClientOptions.defaults().withUrl(peer.url()).withToken("t").withAttemptObserver(a -> attempts.incrementAndGet()));
      CompletableFuture<Void> first = client.ping(CallContext.background(), Conformance.PingArgs.of());
      assertTrue(peer.gotRequest.await(5, TimeUnit.SECONDS));
      long start = System.nanoTime();
      Throwable failure;
      try {
        client.ping(CallContext.background().withTimeout(Duration.ofMillis(350)), Conformance.PingArgs.of()).get(10, TimeUnit.SECONDS);
        throw new AssertionError("the second call did not fail");
      } catch (ExecutionException e) {
        failure = RpcError.unwrap(e);
      }
      long ms = TimeUnit.NANOSECONDS.toMillis(System.nanoTime() - start);
      String totals = attempts.get() + "," + peer.accepted.get() + "," + peer.requestLines.get();
      System.out.println("IN-FLIGHT jdk=" + Runtime.version().feature() + " bound=1, first held, second 350 ms: " + failure.getMessage() + " after " + ms
          + " ms, totals=" + totals);
      assertEquals(RpcTransportError.class, failure.getClass(), String.valueOf(failure));
      RpcTransportError expired = (RpcTransportError) failure;
      assertTrue(expired.timedOut());
      assertFalse(expired.requestWritten(), expired.getMessage());
      assertTrue(expired.getMessage().endsWith("; nothing was sent"), expired.getMessage());
      assertTrue(ms >= 340 && ms < 1000, "ended after " + ms + " ms");
      assertEquals("1,1,1", totals);
      first.cancel(true);
      Thread.sleep(100);
      assertEquals("1,1,1", attempts.get() + "," + peer.accepted.get() + "," + peer.requestLines.get());
    }
  }

  @Test
  void withoutABoundTwoCallsRunAtOnce() throws Exception {
    // The default: 512 on platform threads, none on virtual threads; two calls never wait.
    try (RawPeer peer = new RawPeer(RawPeer.stall())) {
      Conformance client = Caravan.create(Map.of()).client(Conformance.WAGON, ClientOptions.defaults().withUrl(peer.url()).withToken("t"));
      CompletableFuture<Void> first = client.ping(CallContext.background(), Conformance.PingArgs.of());
      CompletableFuture<Void> second = client.ping(CallContext.background(), Conformance.PingArgs.of());
      long until = System.nanoTime() + TimeUnit.SECONDS.toNanos(5);
      while (peer.requestLines.get() < 2 && System.nanoTime() < until) {
        Thread.sleep(5);
      }
      assertEquals(2, peer.requestLines.get());
      first.cancel(true);
      second.cancel(true);
    }
  }
}
