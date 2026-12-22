package caravan.rpc.internal.server;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.time.Duration;
import java.util.ArrayList;
import java.util.Collections;
import java.util.List;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.Future;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.concurrent.atomic.AtomicLong;
import org.junit.jupiter.api.Test;

/**
 * The drain rule (see {@link Listener}): with no call
 * in flight a drain completes within the tolerance whatever connections are open; a held call is
 * answered whole while new calls and health get {@code 503}, and the drain completes when its answer
 * is written; a request in progress is cut at the close wait; calls arriving as the drain begins
 * lose no admitted call; the head deadline plays no part. Short limits, 4 workers, the default 60 s
 * head where the case says so.
 */
class ListenerDrainTest {
  private final Fixture fixture = new Fixture();

  /** Drains and returns the time from {@code t0} at which the drain's future completed, or -1. */
  private static long drain(Listener l, long t0, long ms) {
    AtomicLong at = new AtomicLong(-1);
    CompletableFuture<Void> f = l.drain().thenRun(() -> at.set(System.nanoTime()));
    try {
      f.get(ms, TimeUnit.MILLISECONDS);
    } catch (Exception e) {
      return -1;
    }
    return Fixture.ms(t0, at.get());
  }

  @org.junit.jupiter.api.AfterEach
  void nothingWasReported() {
    assertTrue(fixture.reports.isEmpty(), "a caller's behaviour is no fault to report: " + fixture.reports);
  }

  private static void stopped(Listener l) {
    assertTrue(l.socketClosed() && l.connectionCount() == 0 && l.threadsRunning() == 0 && l.heldCount() == 0, Fixture.state(l));
  }

  private static ListenerLimits headOf60s() {
    return Fixture.PROBE.withHead(ListenerLimits.HEAD);
  }

  @Test
  void withNoConnectionTheDrainIsDoneAtOnce() throws Exception {
    try (Listener l = fixture.listen(Fixture.PROBE)) {
      long t0 = System.nanoTime();
      Timing.prompt("drain.no-connection", drain(l, t0, 5000), Fixture.state(l));
      stopped(l);
      assertEquals(1, fixture.released.get());
    }
  }

  @Test
  void aConnectionThatSentNothingDoesNotHoldTheDrain() throws Exception {
    try (Listener l = fixture.listen(headOf60s()); RawClient c = new RawClient(l.address().getPort()).reading()) {
      assertTrue(Fixture.waitFor(() -> l.threadsRunning() == 1, 1000));
      long t0 = System.nanoTime();
      long done = drain(l, t0, 5000);
      c.awaitEnded(1000);
      Timing.prompt("drain.one-silent", done, "headMs=60000 silent=" + c.how + "@" + Fixture.ms(t0, c.endedNanos) + "ms " + Fixture.state(l));
      stopped(l);
    }
  }

  @Test
  void twentyConnectionsThatSentNothingDoNotHoldTheDrain() throws Exception {
    List<RawClient> clients = new ArrayList<>();
    try (Listener l = fixture.listen(headOf60s())) {
      for (int i = 0; i < 20; i++) {
        clients.add(new RawClient(l.address().getPort()).reading());
      }
      assertTrue(Fixture.waitFor(() -> l.connectionCount() == 20 && l.threadsRunning() == 20, 1000), Fixture.state(l));
      int busy = l.workersBusy();
      long t0 = System.nanoTime();
      long done = drain(l, t0, 5000);
      int closed = 0;
      for (RawClient c : clients) {
        if (c.awaitEnded(1000)) {
          closed++;
        }
      }
      assertEquals(20, closed);
      assertEquals(0, busy, "a connection that sent nothing holds no worker");
      Timing.prompt("drain.twenty-silent", done, "headMs=60000 workersBusyAtDrain=" + busy + " closed=" + closed + "/20 " + Fixture.state(l));
      stopped(l);
    } finally {
      clients.forEach(RawClient::close);
    }
  }

  @Test
  void anIdleKeptAliveConnectionDoesNotHoldTheDrain() throws Exception {
    try (Listener l = fixture.listen(headOf60s()); RawClient c = new RawClient(l.address().getPort()).reading()) {
      c.send(Fixture.ping(Fixture.TOKEN));
      assertEquals(200, c.awaitAnswer(2000));
      assertFalse(c.finals().get(0).closes(), "kept alive");
      Fixture.sleep(100);
      assertTrue(c.endedNanos < 0, "still open before the drain");
      long t0 = System.nanoTime();
      long done = drain(l, t0, 5000);
      c.awaitEnded(1000);
      Timing.prompt("drain.idle-kept-alive", done, "client=" + c.how + "@" + Fixture.ms(t0, c.endedNanos) + "ms " + Fixture.state(l));
      stopped(l);
    }
  }

  @Test
  void aHeldCallIsAnsweredWholeWhileNewCallsAndHealthGet503AndTheDrainEndsWithItsAnswer() throws Exception {
    List<RawClient> all = new ArrayList<>();
    try (Listener l = fixture.listen(headOf60s())) {
      RawClient held = new RawClient(l.address().getPort()).reading();
      all.add(held);
      held.send(Fixture.held(1500));
      RawClient silent = new RawClient(l.address().getPort()).reading();
      all.add(silent);
      assertTrue(Fixture.waitFor(() -> fixture.provider.runs.get() == 1 && l.threadsRunning() == 2, 1000), Fixture.state(l));
      long t0 = System.nanoTime();
      AtomicLong doneAt = new AtomicLong(-1);
      CompletableFuture<Void> drained = l.drain().thenRun(() -> doneAt.set(System.nanoTime()));
      assertFalse(drained.isDone(), "the held call holds the drain");
      RawClient fresh = new RawClient(l.address().getPort()).reading();
      RawClient wrong = new RawClient(l.address().getPort()).reading();
      RawClient health = new RawClient(l.address().getPort()).reading();
      all.addAll(List.of(fresh, wrong, health));
      fresh.send(Fixture.ping(Fixture.TOKEN));
      wrong.send(Fixture.ping("wrong"));
      health.send(Fixture.HEALTH);
      int s1 = fresh.awaitAnswer(1000);
      int s2 = wrong.awaitAnswer(1000);
      int s3 = health.awaitAnswer(1000);
      boolean heldOpenThen = held.firstAnswerNanos < 0 && held.endedNanos < 0;
      drained.get(5, TimeUnit.SECONDS);
      held.awaitAnswer(100);
      silent.awaitEnded(1000);
      assertEquals(503, s1, fresh.text());
      assertEquals(401, s2, wrong.text());
      assertEquals(503, s3, health.text());
      assertTrue(fresh.text().contains("\"unavailable\"") && health.text().contains("\"unavailable\""));
      assertTrue(fresh.finals().get(0).closes() && wrong.finals().get(0).closes() && health.finals().get(0).closes(), "connections that then close");
      assertTrue(heldOpenThen, "the three were answered before the held call");
      assertEquals("200", held.outcome());
      assertEquals("{\"ok\":true,\"result\":\"held\"}", held.finals().get(0).body());
      assertEquals(1, fixture.provider.runs.get(), "no call ran but the held one");
      long answered = Fixture.ms(t0, held.firstAnswerNanos);
      long done = Fixture.ms(t0, doneAt.get());
      Timing.prompt("drain.held.after-answer", done - answered, "heldAnsweredMs=" + answered + " drainDoneMs=" + done + " newCall=" + s1 + " wrongToken="
          + s2 + " health=" + s3);
      Timing.within("drain.held.silent-closed-with-it", Fixture.ms(t0, silent.endedNanos), 0, answered + Timing.TOLERANCE_MS,
          "headMs=60000 silent=" + silent.how);
      stopped(l);
      assertEquals(1, fixture.released.get());
    } finally {
      all.forEach(RawClient::close);
    }
  }

  @Test
  void aRequestInProgressIsCutAtTheCloseWait() throws Exception {
    for (long wait : new long[] {1000, 300}) {
      try (Listener l = fixture.listen(headOf60s().withCloseWait(Duration.ofMillis(wait)));
          RawClient c = new RawClient(l.address().getPort()).reading()) {
        c.send("POST /_car");
        assertTrue(Fixture.waitFor(() -> l.threadsRunning() == 1, 1000));
        Fixture.sleep(200);
        long t0 = System.nanoTime();
        long done = drain(l, t0, 5000);
        c.awaitEnded(1000);
        Timing.due("drain.in-progress.closeWait" + wait, done, wait, "headMs=60000 client=" + c.how + " got=" + c.outcome());
        stopped(l);
      }
    }
  }

  @Test
  void callsArrivingAsTheDrainBeginsLoseNoAdmittedCall() throws Exception {
    int reps = 20;
    int failed = 0;
    long total200 = 0;
    long total503 = 0;
    long maxDrain = 0;
    for (int rep = 0; rep < reps; rep++) {
      Fixture f = new Fixture();
      List<RawClient> clients = Collections.synchronizedList(new ArrayList<>());
      AtomicInteger sent = new AtomicInteger();
      ExecutorService senders = Executors.newFixedThreadPool(20);
      try (Listener l = f.listen(Fixture.PROBE)) {
        CountDownLatch go = new CountDownLatch(1);
        List<Future<?>> tasks = new ArrayList<>();
        for (int t = 0; t < 20; t++) {
          tasks.add(senders.submit(() -> {
            go.await();
            for (int j = 0; j < 3; j++) {
              RawClient c = new RawClient(l.address().getPort()).reading();
              clients.add(c);
              c.send(Fixture.ping(Fixture.TOKEN));
              sent.incrementAndGet();
            }
            return null;
          }));
        }
        int at = 3 * rep;
        go.countDown();
        Fixture.waitFor(() -> sent.get() >= at, 5000);
        long t0 = System.nanoTime();
        AtomicLong doneAt = new AtomicLong(-1);
        CompletableFuture<Void> drained = l.drain().thenRun(() -> doneAt.set(System.nanoTime()));
        for (Future<?> t : tasks) {
          t.get(10, TimeUnit.SECONDS);
        }
        drained.get(10, TimeUnit.SECONDS);
        int ok = 0;
        int unavailable = 0;
        int silent = 0;
        List<String> other = new ArrayList<>();
        for (RawClient c : new ArrayList<>(clients)) {
          c.awaitAnswer(2000);
          c.awaitEnded(2000);
          String o = c.outcome();
          if (o.equals("200")) {
            ok++;
          } else if (o.equals("503")) {
            unavailable++;
          } else if (o.equals("nothing") || o.equals("refused")) {
            silent++;
          } else {
            other.add(o + "/" + c.how);
          }
        }
        long drainMs = Fixture.ms(t0, doneAt.get());
        maxDrain = Math.max(maxDrain, drainMs);
        boolean pass = other.isEmpty() && ok == f.provider.runs.get() && clients.size() == 60 && l.connectionCount() == 0 && l.threadsRunning() == 0;
        if (!pass) {
          failed++;
        }
        total200 += ok;
        total503 += unavailable;
        System.out.println("REP case=drain-race jdk=" + Fixture.jdk() + " rep=" + rep + " drainAfterSent=" + at + " ok200=" + ok + " providerRuns="
            + f.provider.runs.get() + " r503=" + unavailable + " closedUnanswered=" + silent + " other=" + other + " drainDoneMs=" + drainMs + " "
            + Fixture.state(l) + (pass ? " PASS" : " FAIL"));
      } finally {
        senders.shutdownNow();
        new ArrayList<>(clients).forEach(RawClient::close);
      }
    }
    System.out.println("RESULT case=drain-race jdk=" + Fixture.jdk() + " reps=" + reps + " failedReps=" + failed + " total200=" + total200 + " total503="
        + total503 + " maxDrainDoneMs=" + maxDrain);
    assertEquals(0, failed);
  }

  @Test
  void connectionsAfterTheDrainAreRefusedOrClosedUnanswered() throws Exception {
    List<RawClient> late = Collections.synchronizedList(new ArrayList<>());
    List<Long> starts = Collections.synchronizedList(new ArrayList<>());
    try (Listener l = fixture.listen(Fixture.PROBE); RawClient held = new RawClient(l.address().getPort()).reading()) {
      held.send(Fixture.held(600));
      assertTrue(Fixture.waitFor(() -> fixture.provider.runs.get() == 1, 1000));
      AtomicLong doneAt = new AtomicLong(-1);
      CompletableFuture<Void> drained = l.drain().thenRun(() -> doneAt.set(System.nanoTime()));
      AtomicBoolean stop = new AtomicBoolean();
      List<Thread> threads = new ArrayList<>();
      for (int i = 0; i < 4; i++) {
        Thread t = new Thread(() -> {
          while (!stop.get()) {
            long s = System.nanoTime();
            RawClient c = new RawClient(l.address().getPort()).reading();
            c.send(Fixture.ping(Fixture.TOKEN));
            synchronized (late) {
              late.add(c);
              starts.add(s);
            }
            Fixture.sleep(5);
          }
        });
        t.setDaemon(true);
        t.start();
        threads.add(t);
      }
      drained.get(5, TimeUnit.SECONDS);
      Fixture.sleep(300);
      stop.set(true);
      for (Thread t : threads) {
        t.join(3000);
      }
      assertEquals(200, held.awaitAnswer(100));
      int after = 0;
      int afterSilent = 0;
      List<String> wrong = new ArrayList<>();
      List<RawClient> snapshot;
      List<Long> begun;
      synchronized (late) {
        snapshot = new ArrayList<>(late);
        begun = new ArrayList<>(starts);
      }
      for (int i = 0; i < snapshot.size(); i++) {
        RawClient c = snapshot.get(i);
        c.awaitAnswer(1000);
        c.awaitEnded(1000);
        String o = c.outcome();
        boolean silent = o.equals("refused") || o.equals("nothing");
        if (begun.get(i) - doneAt.get() > 0) {
          after++;
          if (silent) {
            afterSilent++;
          }
        }
        if (!silent && !o.equals("503")) {
          wrong.add(o);
        }
      }
      Fixture.sleep(100);
      System.out.println("RESULT case=drain-late-callers jdk=" + Fixture.jdk() + " callers=" + snapshot.size() + " startedAfterDrainDone=" + after
          + " refusedOrClosedSilently=" + afterSilent + " other=" + wrong + " " + Fixture.state(l));
      assertTrue(after > 0);
      assertEquals(after, afterSilent);
      assertTrue(wrong.isEmpty(), wrong.toString());
      stopped(l);
      assertEquals(1, fixture.provider.runs.get());
    } finally {
      new ArrayList<>(late).forEach(RawClient::close);
    }
  }

  @Test
  void theHeadDeadlineStillClosesASilentConnectionWhenNotDraining() throws Exception {
    try (Listener l = fixture.listen(Fixture.PROBE.withHead(Duration.ofMillis(1000))); RawClient c = new RawClient(l.address().getPort()).reading()) {
      c.awaitEnded(3000);
      Timing.due("head.not-draining", Fixture.ms(c.startNanos, c.endedNanos), 1000, "headMs=1000 draining=false client=" + c.how);
    }
  }
}
