package caravan.rpc.internal.server;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotSame;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.List;
import java.util.Queue;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CyclicBarrier;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicReference;
import org.junit.jupiter.api.Test;

/** The requests in flight and the waits for them, with no server: see {@link InFlight}. */
class InFlightTest {
  private final InFlight inFlight = new InFlight(Runnable::run);

  @Test
  void aWaitWithNothingOutstandingIsDoneAtOnce() {
    assertEquals(0, inFlight.count());
    assertTrue(inFlight.outstanding().isDone());
  }

  @Test
  void aWaitIsForTheRequestsOutstandingWhenItWasAskedFor() {
    InFlight.Request before = inFlight.admit();
    CompletableFuture<Void> wait = inFlight.outstanding();
    InFlight.Request after = inFlight.admit();
    assertFalse(wait.isDone());
    before.release();
    assertTrue(wait.isDone(), "a later request does not hold it");
    assertEquals(1, inFlight.count());
    CompletableFuture<Void> second = inFlight.outstanding();
    assertFalse(second.isDone());
    after.release();
    assertTrue(second.isDone());
    assertEquals(0, inFlight.count());
  }

  @Test
  void overlappingWaitsEndEachWithItsOwnRequests() {
    InFlight.Request a = inFlight.admit();
    CompletableFuture<Void> forA = inFlight.outstanding();
    InFlight.Request b = inFlight.admit();
    CompletableFuture<Void> forAB = inFlight.outstanding();
    InFlight.Request c = inFlight.admit();
    CompletableFuture<Void> forABC = inFlight.outstanding();
    b.release();
    assertEquals(List.of(false, false, false), List.of(forA.isDone(), forAB.isDone(), forABC.isDone()));
    a.release();
    assertEquals(List.of(true, true, false), List.of(forA.isDone(), forAB.isDone(), forABC.isDone()));
    c.release();
    assertTrue(forABC.isDone());
  }

  @Test
  void aRequestIsReleasedOnce() {
    InFlight.Request twice = inFlight.admit();
    InFlight.Request other = inFlight.admit();
    CompletableFuture<Void> wait = inFlight.outstanding();
    twice.release();
    twice.release();
    assertEquals(1, inFlight.count());
    assertFalse(wait.isDone(), "the second release released nothing else");
    other.release();
    assertTrue(wait.isDone());
  }

  @Test
  void aWaitIsItsCallersOwn() {
    InFlight.Request request = inFlight.admit();
    CompletableFuture<Void> cancelled = inFlight.outstanding();
    CompletableFuture<Void> kept = inFlight.outstanding();
    assertNotSame(cancelled, kept);
    cancelled.cancel(true);
    assertFalse(kept.isDone());
    request.release();
    assertTrue(kept.isDone() && !kept.isCompletedExceptionally());
  }

  @Test
  void eachWaitEndsThroughTheExecutorNeverOnTheReleasingThread() {
    Queue<Runnable> ends = new ArrayDeque<>();
    InFlight handed = new InFlight(ends::add);
    InFlight.Request request = handed.admit();
    AtomicReference<String> ran = new AtomicReference<>("");
    CompletableFuture<Void> first = handed.outstanding().thenRun(() -> ran.set(ran.get() + "first "));
    CompletableFuture<Void> second = handed.outstanding().thenRun(() -> ran.set(ran.get() + "second "));
    request.release();
    assertEquals("", ran.get(), "nothing a waiter attached ran in the release");
    assertFalse(first.isDone() || second.isDone());
    assertEquals(2, ends.size(), "one end for each wait");
    ends.remove().run();
    assertTrue(first.isDone() ^ second.isDone(), "each ends on its own");
    ends.remove().run();
    assertTrue(first.isDone() && second.isDone());
  }

  @Test
  void admissionsReleasesAndWaitsRacingLoseNothing() throws Exception {
    int threads = 8;
    int each = 2000;
    CyclicBarrier go = new CyclicBarrier(threads);
    List<CompletableFuture<Void>> waits = java.util.Collections.synchronizedList(new ArrayList<>());
    List<CompletableFuture<Void>> done = new ArrayList<>();
    for (int t = 0; t < threads; t++) {
      CompletableFuture<Void> end = new CompletableFuture<>();
      done.add(end);
      Thread thread = new Thread(() -> {
        try {
          go.await(10, TimeUnit.SECONDS);
          for (int i = 0; i < each; i++) {
            InFlight.Request request = inFlight.admit();
            if (i % 10 == 0) {
              waits.add(inFlight.outstanding());
            }
            request.release();
          }
          end.complete(null);
        } catch (Throwable e) {
          end.completeExceptionally(e);
        }
      }, "in-flight-racer");
      thread.setDaemon(true);
      thread.start();
    }
    CompletableFuture.allOf(done.toArray(CompletableFuture<?>[]::new)).get(30, TimeUnit.SECONDS);
    assertEquals(0, inFlight.count());
    assertEquals(threads * each / 10, waits.size());
    assertTrue(waits.stream().allMatch(w -> w.isDone() && !w.isCompletedExceptionally()));
  }
}
