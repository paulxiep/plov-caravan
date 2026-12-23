package caravan.rpc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

import caravan.rpc.internal.http.Exchange;
import caravan.rpc.internal.http.HttpTransport;
import caravan.rpc.internal.http.OutcomeListener;
import caravan.rpc.internal.http.Request;
import caravan.rpc.internal.http.Transport;
import fixtures.conformance.Conformance;
import java.time.Duration;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.function.Consumer;
import org.junit.jupiter.api.Test;

/**
 * Two threads end one call from outside at once, and the first is held just before its exchange is
 * aborted, as a thread that loses the processor there would be. Until the exchange has been aborted the
 * future shows no result to anyone and no callback runs, whichever way each of the two ends it; then
 * the callback runs once. Over a socket: a call that waits for a slot never sends its request, though
 * its own callback frees the slot.
 */
class EndingTogetherTest {
  private static final long LOOK_MS = 150;

  /** Holds the first abort of one exchange until it may go on. */
  private static final class Gate {
    final CountDownLatch reached = new CountDownLatch(1);
    final CountDownLatch mayGoOn = new CountDownLatch(1);
    final AtomicBoolean aborted = new AtomicBoolean();

    Exchange before(Exchange exchange) {
      return () -> {
        reached.countDown();
        try {
          assertTrue(mayGoOn.await(10, TimeUnit.SECONDS));
        } catch (InterruptedException e) {
          throw new AssertionError(e);
        }
        boolean decided = exchange.abort();
        aborted.set(true);
        return decided;
      };
    }
  }

  private static Thread thread(CompletableFuture<Void> future, String way) {
    Consumer<CompletableFuture<Void>> end = EndingTheFutureTest.WAYS.get(way);
    Thread thread = new Thread(() -> end.accept(future), way);
    thread.setDaemon(true);
    thread.start();
    return thread;
  }

  private static ClientOptions options(String url, String token) {
    return ClientOptions.defaults().withUrl(url).withToken(token).withTimeout(Duration.ofSeconds(60));
  }

  private static void bothEnd(String first, String second) throws Exception {
    String ways = first + ", then " + second;
    EndingTheFutureTest.Held held = new EndingTheFutureTest.Held();
    Gate gate = new Gate();
    Transport gated = (request, listener) -> gate.before(held.start(request, listener));
    CompletableFuture<Void> future = Caravan.create(Map.of(), gated)
        .client(Conformance.WAGON, options("http://peer.test", "t")).ping(CallContext.background(), Conformance.PingArgs.of());
    AtomicInteger callbacks = new AtomicInteger();
    AtomicInteger tooEarly = new AtomicInteger();
    future.whenComplete((r, e) -> {
      callbacks.incrementAndGet();
      if (!gate.aborted.get()) {
        tooEarly.incrementAndGet();
      }
    });
    Thread one = thread(future, first);
    assertTrue(gate.reached.await(5, TimeUnit.SECONDS), ways);
    Thread other = thread(future, second);
    Thread.sleep(LOOK_MS); // a way that completes after a delay does so after 50 ms
    assertFalse(future.isDone(), ways + ": the future ended before the exchange");
    assertEquals(0, callbacks.get(), ways + ": a callback ran before the exchange had ended");
    gate.mayGoOn.countDown();
    one.join(5000);
    other.join(5000);
    assertTrue(HeldCalls.await(() -> future.isDone() && callbacks.get() > 0, 5000), ways);
    Thread.sleep(20);
    assertEquals(1, callbacks.get(), ways);
    assertEquals(0, tooEarly.get(), ways);
    assertEquals(1, held.aborts.get(), ways);
  }

  @Test
  void noWayToEndTheCallShowsAResultBeforeAnotherHasAbortedTheExchange() throws Exception {
    for (String way : EndingTheFutureTest.WAYS.keySet()) {
      bothEnd("cancel(boolean)", way);
      bothEnd(way, "cancel(boolean)");
    }
  }

  private static void waitingCallIsNeverSent(String first, String second) throws Exception {
    String ways = first + ", then " + second;
    try (RawPeer peer = new RawPeer(RawPeer.stall())) {
      HttpTransport http = new HttpTransport(HttpTransport.Settings.defaults().withMaxInFlight(1));
      Gate gate = new Gate();
      AtomicInteger started = new AtomicInteger();
      Transport gated = new Transport() {
        @Override
        public Exchange start(Request request, OutcomeListener listener) {
          Exchange exchange = http.start(request, listener);
          return started.incrementAndGet() == 2 ? gate.before(exchange) : exchange;
        }
      };
      Caravan rpc = Caravan.create(Map.of(), gated);
      CompletableFuture<Void> holdsTheSlot =
          rpc.client(Conformance.WAGON, options(peer.url(), "first")).ping(CallContext.background(), Conformance.PingArgs.of());
      assertTrue(peer.gotRequest.await(5, TimeUnit.SECONDS), ways);
      CompletableFuture<Void> waits =
          rpc.client(Conformance.WAGON, options(peer.url(), "waiting")).ping(CallContext.background(), Conformance.PingArgs.of());
      assertEquals(1, http.waiting(), ways);
      AtomicInteger callbacks = new AtomicInteger();
      waits.whenComplete((r, e) -> {
        callbacks.incrementAndGet();
        holdsTheSlot.cancel(true); // the slot is free from here on
      });
      Thread one = thread(waits, first);
      assertTrue(gate.reached.await(5, TimeUnit.SECONDS), ways);
      Thread other = thread(waits, second);
      Thread.sleep(2 * LOOK_MS);
      assertEquals(1, peer.accepted.get(), ways + ": the call that waited was sent: " + peer.heads);
      assertFalse(waits.isDone(), ways + ": the future ended before the exchange");
      assertEquals(0, callbacks.get(), ways);
      gate.mayGoOn.countDown();
      one.join(5000);
      other.join(5000);
      assertTrue(HeldCalls.await(() -> holdsTheSlot.isDone() && http.waiting() == 0 && http.inFlight() == 0, 5000), ways);
      CompletableFuture<Void> next =
          rpc.client(Conformance.WAGON, options(peer.url(), "next")).ping(CallContext.background(), Conformance.PingArgs.of());
      assertTrue(HeldCalls.await(() -> peer.requestLines.get() == 2, 5000), ways + ": the slot is not free");
      Thread.sleep(LOOK_MS);
      assertEquals(2, peer.accepted.get(), ways);
      assertEquals(List.of(), peer.heads.stream().filter(head -> head.contains("Bearer waiting")).toList(), ways);
      assertEquals(1, callbacks.get(), ways);
      next.cancel(true);
    }
  }

  @Test
  void aWaitingCallCancelledWhileAnotherThreadCompletesItIsNeverSent() throws Exception {
    waitingCallIsNeverSent("complete(Object)", "cancel(boolean)");
  }

  @Test
  void aWaitingCallCompletedWhileAnotherThreadCancelsItIsNeverSent() throws Exception {
    waitingCallIsNeverSent("cancel(boolean)", "complete(Object)");
  }
}
