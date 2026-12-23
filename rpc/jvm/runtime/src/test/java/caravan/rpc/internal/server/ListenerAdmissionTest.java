package caravan.rpc.internal.server;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotEquals;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.time.Duration;
import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CyclicBarrier;
import java.util.concurrent.TimeUnit;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;

/**
 * Admission with every worker busy (see {@link Listener}): a request is admitted when a worker is
 * given to it. Until a drain begins, a whole head waits its turn; when one begins, every whole head
 * still waiting and every request after it is refused at once, with no worker, while the calls
 * already admitted are answered whole. The held calls are held by gates, so what comes before a held
 * call's answer does so by order, not by time.
 */
class ListenerAdmissionTest {
  /** How long an answer that needs no worker may take; it is measured and printed. */
  private static final long REFUSAL_MS = 2000;

  private final Fixture fixture = new Fixture();
  private final List<RawClient> clients = new ArrayList<>();

  @AfterEach
  void nothingWasReported() {
    clients.forEach(RawClient::close);
    assertTrue(fixture.reports.isEmpty(), "a caller's behaviour is no fault to report: " + fixture.reports);
  }

  private static ListenerLimits oneWorker() {
    return Fixture.PROBE.withWorkers(1).withHead(ListenerLimits.HEAD);
  }

  private RawClient caller(Listener l, String request) {
    RawClient c = new RawClient(l.address().getPort()).reading();
    clients.add(c);
    c.send(request);
    return c;
  }

  /** A call that has a worker and keeps it until its gate is opened. */
  private RawClient occupy(Listener l, String name) {
    int before = fixture.provider.started.size();
    RawClient c = caller(l, Fixture.gated(name));
    assertTrue(Fixture.waitFor(() -> fixture.provider.started.size() == before + 1, 5000), Fixture.state(l));
    return c;
  }

  /** A caller whose whole head waits for a worker. */
  private RawClient queue(Listener l, String request) {
    int before = l.waitingCount();
    RawClient c = caller(l, request);
    assertTrue(Fixture.waitFor(() -> l.waitingCount() == before + 1, 5000), Fixture.state(l));
    return c;
  }

  private static void free(Listener l) {
    assertTrue(Fixture.waitFor(() -> l.workersBusy() == 0 && l.heldCount() == 0 && l.waitingCount() == 0, 5000), Fixture.state(l));
  }

  private static String announced(String token, String more) {
    return Fixture.head("POST", "/_caravan/rpc/Conformance/ping", token, Fixture.IDENTITY, "Content-Length: 11\r\n" + more);
  }

  @Test
  void aDrainRefusesWhatWaitsForAWorkerAndWhatComesAfterBeforeTheHeldCallEnds() throws Exception {
    try (Listener l = fixture.listen(oneWorker())) {
      RawClient held = occupy(l, "held");
      List<String> names = List.of("queued health", "queued ping", "queued wrong token", "new health", "new ping", "new wrong token");
      List<String> requests = List.of(Fixture.HEALTH, Fixture.ping(Fixture.TOKEN), Fixture.ping("wrong"));
      List<Integer> expected = List.of(503, 503, 401, 503, 503, 401);
      List<RawClient> refused = new ArrayList<>();
      for (String request : requests) {
        refused.add(queue(l, request));
      }
      long t0 = System.nanoTime();
      CompletableFuture<Void> drained = l.drain();
      int waiting = l.waitingCount();
      for (String request : requests) {
        refused.add(caller(l, request));
      }
      for (int i = 0; i < refused.size(); i++) {
        RawClient c = refused.get(i);
        assertEquals(expected.get(i), c.awaitAnswer(REFUSAL_MS), names.get(i) + " while the held call runs: " + c.outcome() + "/" + c.how + " " + Fixture.state(l));
        assertTrue(c.finals().get(0).closes(), names.get(i) + " says close: " + c.text());
        if (expected.get(i) == 503) {
          assertTrue(c.text().contains("\"unavailable\""), c.text());
        }
        Timing.within("admission.refused " + names.get(i), Fixture.ms(t0, c.firstAnswerNanos), 0, REFUSAL_MS, "status=" + c.status() + " workers=1 " + Fixture.state(l));
      }
      assertEquals(0, waiting, "the drain began and emptied the queue in one step");
      assertEquals("nothing", held.outcome(), "the held call is still held");
      assertFalse(drained.isDone(), "the held call holds the drain");
      assertEquals(1, l.workersBusy(), "a refusal takes no worker");
      assertEquals(1, fixture.provider.runs.get(), "only the held call ran");

      fixture.provider.gate("held").complete(null);
      drained.get(5, TimeUnit.SECONDS);
      assertEquals(200, held.awaitAnswer(1000));
      assertEquals("{\"ok\":true,\"result\":\"gated-held\"}", held.finals().get(0).body());
      assertTrue(held.finals().get(0).closes(), held.text());
      assertEquals(1, fixture.provider.runs.get(), "no call ran but the held one");
      assertEquals(1, fixture.released.get());
      free(l);
      assertEquals(0, l.connectionCount());
    }
  }

  @Test
  void aRefusalAsksForNoBody() throws Exception {
    try (Listener l = fixture.listen(oneWorker())) {
      RawClient held = occupy(l, "held");
      String expect = "Expect: 100-continue\r\n";
      List<String> requests = List.of(announced(Fixture.TOKEN, expect), announced("wrong", expect), announced(Fixture.TOKEN, ""));
      List<Integer> expected = List.of(503, 401, 503);
      List<RawClient> refused = new ArrayList<>();
      for (String request : requests) {
        refused.add(queue(l, request));
      }
      CompletableFuture<Void> drained = l.drain();
      for (String request : requests) {
        refused.add(caller(l, request));
      }
      for (int i = 0; i < refused.size(); i++) {
        RawClient c = refused.get(i);
        String name = (i < 3 ? "queued " : "new ") + i % 3;
        assertEquals(expected.get(i % 3), c.awaitAnswer(REFUSAL_MS), name + " with its body unsent: " + c.outcome() + "/" + c.how);
        assertEquals(1, c.answers().size(), name + ": no 100 Continue before a refusal: " + c.text());
        assertTrue(c.finals().get(0).closes(), c.text());
        if (i % 3 < 2) {
          assertTrue(c.awaitEnded(REFUSAL_MS), name + ": a caller never told to send is closed after its answer");
        }
      }
      assertEquals("nothing", held.outcome());
      fixture.provider.gate("held").complete(null);
      drained.get(5, TimeUnit.SECONDS);
      assertEquals(200, held.awaitAnswer(1000));
      assertEquals(1, fixture.provider.runs.get());
      free(l);
    }
  }

  @Test
  void withNoDrainWholeHeadsAreServedInTheOrderTheyCame() throws Exception {
    try (Listener l = fixture.listen(oneWorker())) {
      List<RawClient> callers = new ArrayList<>(List.of(occupy(l, "0")));
      for (int i = 1; i < 5; i++) {
        callers.add(queue(l, Fixture.gated("" + i)));
      }
      for (int i = 0; i < callers.size(); i++) {
        int started = i + 1;
        assertTrue(Fixture.waitFor(() -> fixture.provider.started.size() == started, 5000), Fixture.state(l));
        assertEquals(1, l.heldCount(), "the worker and the admission come together");
        assertEquals(1, l.workersBusy());
        fixture.provider.gate("" + i).complete(null);
        assertEquals(200, callers.get(i).awaitAnswer(5000), callers.get(i).text());
      }
      assertEquals(List.of("gated-0", "gated-1", "gated-2", "gated-3", "gated-4"), fixture.provider.started);
      free(l);
    }
  }

  @Test
  void aGrantRacingADrainServesOrRefusesEveryWaitingHeadOnce() throws Exception {
    int reps = 200;
    int waiters = 6;
    long total200 = 0;
    long total503 = 0;
    int mixed = 0;
    for (int rep = 0; rep < reps; rep++) {
      int workers = 1 + rep % 2;
      Fixture f = new Fixture();
      List<RawClient> all = new ArrayList<>();
      // A refused caller here leaves its connection open, so a short discard keeps each repetition short.
      ListenerLimits limits = oneWorker().withWorkers(workers).withDiscard(Duration.ofMillis(50), 1 << 20);
      try (Listener l = f.listen(limits)) {
        for (int i = 0; i < workers + waiters; i++) {
          RawClient c = new RawClient(l.address().getPort()).reading();
          all.add(c);
          c.send(i < workers ? Fixture.gated("" + i) : Fixture.ping(Fixture.TOKEN));
          int busy = Math.min(i + 1, workers);
          int waiting = Math.max(0, i + 1 - workers);
          assertTrue(Fixture.waitFor(() -> l.workersBusy() == busy && l.waitingCount() == waiting, 5000), "rep " + rep + " " + Fixture.state(l));
        }
        assertTrue(Fixture.waitFor(() -> f.provider.started.size() == workers, 5000));
        CyclicBarrier go = new CyclicBarrier(2);
        // From the drain well ahead of the grants to the drain well behind them, in steps of 5 us.
        long skew = (rep - reps / 2) * 5_000L;
        CompletableFuture<Void> releaser = new CompletableFuture<>();
        Thread t = new Thread(() -> {
          try {
            go.await(5, TimeUnit.SECONDS);
            spin(-skew);
            for (int i = 0; i < workers; i++) {
              f.provider.gate("" + i).complete(null);
            }
            releaser.complete(null);
          } catch (Throwable e) {
            releaser.completeExceptionally(e);
          }
        }, "releaser");
        t.setDaemon(true);
        t.start();
        go.await(5, TimeUnit.SECONDS);
        spin(skew);
        CompletableFuture<Void> drained = l.drain();
        releaser.get(5, TimeUnit.SECONDS);
        drained.get(10, TimeUnit.SECONDS);
        int ok = 0;
        int unavailable = 0;
        List<String> other = new ArrayList<>();
        for (RawClient c : all) {
          c.awaitAnswer(2000);
          switch (c.outcome()) {
            case "200":
              ok++;
              break;
            case "503":
              unavailable++;
              break;
            default:
              other.add(c.outcome() + "/" + c.how);
              break;
          }
        }
        String line = "rep=" + rep + " workers=" + workers + " skewUs=" + skew / 1000 + " ok200=" + ok + " r503=" + unavailable + " other=" + other + " runs="
            + f.provider.runs.get() + " " + Fixture.state(l);
        assertTrue(other.isEmpty(), "every whole head that waited is answered: " + line);
        assertEquals(f.provider.runs.get(), ok, "a provider ran for each 200 and for nothing else: " + line);
        assertTrue(ok >= workers, "the admitted calls are answered whole: " + line);
        assertEquals("0 0 0 0", l.workersBusy() + " " + l.heldCount() + " " + l.waitingCount() + " " + l.connectionCount(), line);
        assertEquals(1, f.released.get(), line);
        total200 += ok - workers;
        total503 += unavailable;
        if (ok > workers && unavailable > 0) {
          mixed++;
        }
      } finally {
        all.forEach(RawClient::close);
      }
    }
    System.out.println("RESULT case=grant-race jdk=" + Fixture.jdk() + " reps=" + reps + " waitersEach=" + waiters + " waiters200=" + total200 + " waiters503="
        + total503 + " repsWithBoth=" + mixed);
  }

  private static void spin(long nanos) {
    long until = System.nanoTime() + nanos;
    while (System.nanoTime() - until < 0) {
      Thread.onSpinWait();
    }
  }

  @Test
  void aWorkerGivenToAConnectionAsItEndsIsNeitherLostNorGivenTwice() throws Exception {
    int reps = 20;
    long headMs = 400;
    int served = 0;
    int ended = 0;
    try (Listener l = fixture.listen(oneWorker().withHead(Duration.ofMillis(headMs)))) {
      for (int rep = 0; rep < reps; rep++) {
        String name = "race-" + rep;
        RawClient held = occupy(l, name);
        List<RawClient> waiting = new ArrayList<>();
        long first = System.nanoTime();
        for (int i = 0; i < 4; i++) {
          waiting.add(caller(l, Fixture.ping(Fixture.TOKEN)));
        }
        // The worker passes down the queue as the waiting heads reach their deadline.
        spin(TimeUnit.MILLISECONDS.toNanos(headMs - 2 + rep % 5) - (System.nanoTime() - first));
        fixture.provider.gate(name).complete(null);
        assertEquals(200, held.awaitAnswer(5000), held.text());
        for (RawClient c : waiting) {
          assertTrue(Fixture.waitFor(() -> c.status() == 200 || c.endedNanos >= 0, 5000), "rep " + rep + " " + Fixture.state(l));
          if (c.status() == 200) {
            served++;
          } else {
            ended++;
          }
        }
        free(l);
      }
      // The one worker is still there.
      assertEquals(200, caller(l, Fixture.ping(Fixture.TOKEN)).awaitAnswer(5000), Fixture.state(l));
      free(l);
    }
    System.out.println("RESULT case=grant-as-it-ends jdk=" + Fixture.jdk() + " reps=" + reps + " headMs=" + headMs + " served=" + served + " endedAtDeadline=" + ended);
  }

  @Test
  void closeEndsWhatWaitsForAWorkerUnserved() throws Exception {
    Listener l = fixture.listen(oneWorker());
    RawClient held = occupy(l, "held");
    RawClient waiting = queue(l, Fixture.ping(Fixture.TOKEN));
    long t0 = System.nanoTime();
    l.close();
    l.closed().get(5, TimeUnit.SECONDS);
    Timing.within("admission.close", Fixture.since(t0), 0, REFUSAL_MS, Fixture.state(l));
    assertTrue(held.awaitEnded(1000) && waiting.awaitEnded(1000));
    assertEquals("nothing", held.outcome());
    assertNotEquals(200, waiting.status());
    assertEquals(1, fixture.provider.runs.get(), "the waiting call never ran");
    free(l);
    assertEquals(1, fixture.released.get());
  }
}
