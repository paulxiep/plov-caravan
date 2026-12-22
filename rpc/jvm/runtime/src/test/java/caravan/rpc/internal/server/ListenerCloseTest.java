package caravan.rpc.internal.server;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.time.Duration;
import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;

/**
 * Drain and close with a provider that keeps the thread it was called on (see {@link Listener}): a
 * drain waits for it, a close does not, also when the close comes during the drain or from the
 * provider itself. The ownership is given back once, before the end is told, and the provider's
 * return afterwards disturbs nothing.
 */
class ListenerCloseTest {
  private static final long WAIT_MS = 5000;

  private final Fixture fixture = new Fixture();
  private final CountDownLatch entered = new CountDownLatch(1);
  private final CompletableFuture<Void> gate = new CompletableFuture<>();

  /** A call whose provider holds the listener's thread until the gate is opened. */
  private RawClient blocked(Listener l) throws Exception {
    fixture.provider.acts.put("block", () -> {
      entered.countDown();
      gate.join();
    });
    RawClient c = new RawClient(l.address().getPort()).reading();
    c.send(Fixture.acting("block"));
    assertTrue(entered.await(WAIT_MS, TimeUnit.MILLISECONDS), Fixture.state(l));
    return c;
  }

  /** How many ownerships were given back when {@code end} completed. */
  private int releasedAtTheEnd(CompletableFuture<Void> end) throws Exception {
    return end.thenApply(done -> fixture.released.get()).get(WAIT_MS, TimeUnit.MILLISECONDS);
  }

  /** The provider returns to a listener that is closed. */
  private void returnsLate(Listener l) {
    assertEquals(1, l.threadsRunning(), "the provider still has its thread: " + Fixture.state(l));
    gate.complete(null);
    assertTrue(Fixture.waitFor(() -> l.threadsRunning() == 0, WAIT_MS), Fixture.state(l));
    assertEquals("connections=0 threads=0 workersBusy=0 waiting=0 held=0 socketClosed=true", Fixture.state(l));
    assertEquals(1, fixture.released.get(), "given back once");
  }

  @AfterEach
  void nothingWasReported() {
    gate.complete(null);
    assertTrue(fixture.reports.isEmpty(), "a caller's behaviour is no fault to report: " + fixture.reports);
  }

  @Test
  void closeWaitsForNoProviderThatKeepsItsThread() throws Exception {
    Listener l = fixture.listen(Fixture.PROBE);
    try (RawClient held = blocked(l)) {
      CompletableFuture<Void> end = l.closed();
      long t0 = System.nanoTime();
      l.close();
      assertEquals(1, releasedAtTheEnd(end), "the ownership is given back before the end is told");
      Timing.prompt("close.with-blocked-provider", Fixture.since(t0), Fixture.state(l));
      assertTrue(held.awaitEnded(WAIT_MS));
      returnsLate(l);
      assertEquals("nothing", held.outcome(), "its answer is lost");
    }
  }

  @Test
  void drainWaitsForAProviderThatKeepsItsThread() throws Exception {
    Listener l = fixture.listen(Fixture.PROBE);
    try (RawClient held = blocked(l)) {
      CompletableFuture<Void> drained = l.drain();
      try (RawClient other = new RawClient(l.address().getPort()).reading()) {
        other.send(Fixture.ping(Fixture.TOKEN));
        assertEquals(503, other.awaitAnswer(WAIT_MS));
      }
      assertFalse(drained.isDone(), Fixture.state(l));
      assertEquals(0, fixture.released.get());
      gate.complete(null);
      assertEquals(1, releasedAtTheEnd(drained));
      assertEquals(200, held.awaitAnswer(WAIT_MS));
      assertEquals("connections=0 threads=0 workersBusy=0 waiting=0 held=0 socketClosed=true", Fixture.state(l));
    }
  }

  @Test
  void closeDuringADrainEndsItsWaitForTheProvider() throws Exception {
    Listener l = fixture.listen(Fixture.PROBE);
    try (RawClient held = blocked(l)) {
      CompletableFuture<Void> drained = l.drain();
      assertFalse(drained.isDone());
      long t0 = System.nanoTime();
      l.close();
      assertEquals(1, releasedAtTheEnd(drained));
      Timing.prompt("close.during-drain", Fixture.since(t0), Fixture.state(l));
      assertTrue(l.closed().isDone());
      assertTrue(held.awaitEnded(WAIT_MS));
      returnsLate(l);
    }
  }

  @Test
  void aProviderMayCloseItsOwnListenerAndWaitForTheEnd() throws Exception {
    Listener l = fixture.listen(Fixture.PROBE);
    CompletableFuture<Integer> seen = new CompletableFuture<>();
    fixture.provider.acts.put("close", () -> {
      l.close();
      try {
        seen.complete(releasedAtTheEnd(l.closed()));
      } catch (Exception e) {
        seen.completeExceptionally(e);
      }
    });
    try (RawClient c = new RawClient(l.address().getPort()).reading()) {
      c.send(Fixture.acting("close"));
      assertEquals(1, seen.get(2 * WAIT_MS, TimeUnit.MILLISECONDS));
      assertTrue(Fixture.waitFor(() -> l.threadsRunning() == 0, WAIT_MS), Fixture.state(l));
      assertEquals("connections=0 threads=0 workersBusy=0 waiting=0 held=0 socketClosed=true", Fixture.state(l));
      assertEquals(1, fixture.released.get());
    }
  }

  @Test
  void closeEndsTheCloseWaitOfADrain() throws Exception {
    Listener l = fixture.listen(Fixture.PROBE.withHead(ListenerLimits.HEAD).withCloseWait(Duration.ofSeconds(60)));
    try (RawClient partial = new RawClient(l.address().getPort()).reading()) {
      partial.send("POST /_car");
      assertTrue(Fixture.waitFor(() -> l.countIn(Connection.Phase.HEAD) == 1, WAIT_MS), Fixture.state(l));
      CompletableFuture<Void> drained = l.drain();
      assertTrue(l.socketClosed() && !drained.isDone(), "the request in progress has its close wait: " + Fixture.state(l));
      long t0 = System.nanoTime();
      l.close();
      assertEquals(1, releasedAtTheEnd(drained));
      Timing.prompt("close.during-close-wait", Fixture.since(t0), "closeWaitMs=60000 " + Fixture.state(l));
      assertTrue(partial.awaitEnded(WAIT_MS));
    }
  }

  @Test
  void whatOneCallerAttachedToTheEndHoldsUpNoOther() throws Exception {
    Listener l = fixture.listen(Fixture.PROBE);
    CountDownLatch blocked = new CountDownLatch(3);
    List<CompletableFuture<Void>> free = new ArrayList<>();
    for (int i = 0; i < 3; i++) {
      CompletableFuture<Void> end = i == 1 ? l.drain() : l.closed();
      end.thenRun(() -> {
        blocked.countDown();
        gate.join();
      });
      free.add(l.closed());
    }
    for (CompletableFuture<Void> end : free) {
      end.get(WAIT_MS, TimeUnit.MILLISECONDS);
    }
    assertTrue(blocked.await(WAIT_MS, TimeUnit.MILLISECONDS), "each of the others began too");
    l.awaitClosed();
    assertTrue(l.closed().isDone(), "done already, there is nothing to wait for");
  }
}
