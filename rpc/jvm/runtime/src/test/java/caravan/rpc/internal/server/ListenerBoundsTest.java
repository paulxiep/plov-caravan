package caravan.rpc.internal.server;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.time.Duration;
import java.util.ArrayList;
import java.util.List;
import org.junit.jupiter.api.Test;

/**
 * The listener's bounds on a caller: each phase's deadline ends a caller that holds it, measured
 * from the client's side on a monotonic clock with the worker count, at the short limits of the
 * timing tests (head 2 s, body 3 s, stall 1 s, write 2 s, discard 1 s, 4 workers).
 */
class ListenerBoundsTest {
  private final Fixture fixture = new Fixture();

  /** Waits until the listener has no connection and no worker running; the time from {@code t0}, or -1. */
  private static long released(Listener l, long t0, long ms) {
    boolean done = Fixture.waitFor(() -> l.connectionCount() == 0 && l.threadsRunning() == 0, ms);
    return done ? Fixture.since(t0) : -1;
  }

  @Test
  void aSilentRefusedCallerGetsItsAnswerAtOnceAndIsReleasedAtTheDiscardBound() throws Exception {
    try (Listener l = fixture.listen(Fixture.PROBE); RawClient c = new RawClient(l.address().getPort()).reading()) {
      long t0 = System.nanoTime();
      c.send(Fixture.head("POST", "/_caravan/rpc/Conformance/ping", "wrong", Fixture.IDENTITY, "Content-Length: 4194304\r\n"));
      int status = c.awaitAnswer(2000);
      long answered = Fixture.ms(t0, c.firstAnswerNanos);
      long free = released(l, t0, 3000);
      assertEquals(401, status);
      assertTrue(c.finals().get(0).closes(), "the refusal says Connection: close");
      Timing.prompt("silent-refused.answer", answered, "workers=" + Fixture.PROBE.workers());
      Timing.due("silent-refused.released", free, 1000, "discardMs=1000 " + Fixture.state(l));
      assertEquals(0, fixture.provider.runs.get());
    }
  }

  @Test
  void aSilentAuthorizedCallerIsReleasedAtTheBodyStall() throws Exception {
    try (Listener l = fixture.listen(Fixture.PROBE); RawClient c = new RawClient(l.address().getPort()).reading()) {
      long t0 = System.nanoTime();
      c.send(Fixture.head("POST", "/_caravan/rpc/Conformance/ping", Fixture.TOKEN, Fixture.IDENTITY, "Content-Length: 11\r\n"));
      c.awaitEnded(3000);
      long ended = Fixture.ms(t0, c.endedNanos);
      long free = released(l, t0, 3000);
      Timing.due("silent-authorized.closed", ended, 1000, "stallMs=1000 outcome=" + c.outcome() + " " + Fixture.state(l));
      Timing.due("silent-authorized.released", free, 1000, "threads=" + l.threadsRunning());
      assertEquals(0, fixture.provider.runs.get());
    }
  }

  @Test
  void aConnectionThatSendsNothingAndATrickledHeadAreClosedAtTheHeadDeadline() throws Exception {
    try (Listener l = fixture.listen(Fixture.PROBE); RawClient silent = new RawClient(l.address().getPort()).reading();
        RawClient slow = new RawClient(l.address().getPort()).reading()) {
      // From before each connect: the head deadline runs from the accept.
      long t0 = Math.min(silent.startNanos, slow.startNanos);
      String head = Fixture.ping(Fixture.TOKEN);
      for (int i = 0; i < head.length() && slow.endedNanos < 0; i++) {
        slow.send(head.substring(i, i + 1));
        Fixture.sleep(100);
      }
      silent.awaitEnded(3000);
      slow.awaitEnded(3000);
      Timing.due("head.silent", Fixture.ms(silent.startNanos, silent.endedNanos), 2000, "headMs=2000 got=" + silent.outcome());
      Timing.due("head.trickled", Fixture.ms(slow.startNanos, slow.endedNanos), 2000, "headMs=2000 byteEveryMs=100 got=" + slow.outcome());
      Timing.due("head.released", released(l, t0, 3000), 2000, Fixture.state(l));
    }
  }

  @Test
  void aTrickledBodyIsEndedAtTheBodyTotalWhetherFixedOrChunked() throws Exception {
    try (Listener l = fixture.listen(Fixture.PROBE); RawClient fixed = new RawClient(l.address().getPort()).reading();
        RawClient chunked = new RawClient(l.address().getPort()).reading()) {
      // From before the heads are sent: the body total runs from the moment the listener asks for the body.
      long t0 = System.nanoTime();
      fixed.send(Fixture.head("POST", "/_caravan/rpc/Conformance/ping", Fixture.TOKEN, Fixture.IDENTITY, "Content-Length: 100\r\n"));
      chunked.send(Fixture.head("POST", "/_caravan/rpc/Conformance/ping", Fixture.TOKEN, Fixture.IDENTITY, "Transfer-Encoding: chunked\r\n"));
      while (Fixture.since(t0) < 4000 && (fixed.endedNanos < 0 || chunked.endedNanos < 0)) {
        fixed.send(" ");
        chunked.send("1\r\n \r\n");
        Fixture.sleep(300);
      }
      Timing.due("body.trickled-fixed", Fixture.ms(t0, fixed.endedNanos), 3000, "bodyTotalMs=3000 stallMs=1000 byteEveryMs=300 got=" + fixed.outcome());
      Timing.due("body.trickled-chunked", Fixture.ms(t0, chunked.endedNanos), 3000, "got=" + chunked.outcome());
      released(l, t0, 1000);
      assertEquals(0, fixture.provider.runs.get());
    }
  }

  @Test
  void anEndlessChunkedBodyIsRefusedPastTheLimit() throws Exception {
    try (Listener l = fixture.listen(Fixture.PROBE); RawClient c = new RawClient(l.address().getPort()).reading()) {
      long t0 = System.nanoTime();
      c.send(Fixture.head("POST", "/_caravan/rpc/Conformance/ping", Fixture.TOKEN, Fixture.IDENTITY, "Transfer-Encoding: chunked\r\n"));
      String chunk = "2000\r\n" + new String(Fixture.zeros(0x2000), java.nio.charset.StandardCharsets.ISO_8859_1) + "\r\n";
      long sent = 0;
      while (c.status() < 0 && c.endedNanos < 0 && Fixture.since(t0) < 3000 && c.send(chunk)) {
        sent += 0x2000;
      }
      int status = c.awaitAnswer(2000);
      long answered = Fixture.ms(t0, c.firstAnswerNanos);
      assertEquals(413, status, c.text());
      assertTrue(c.text().contains("\"payload-too-large\""), c.text());
      Timing.prompt("body.endless-chunked.answer", answered, "limit=" + Fixture.LIMIT + " sentBeforeAnswer=" + sent);
      // The caller stops sending but keeps its connection open: the discard ends at its bound.
      Timing.within("body.endless-chunked.released", released(l, t0, 3000), 1000, answered + 1000 + Timing.TOLERANCE_MS,
          "discardMs=1000 " + Fixture.state(l));
      assertEquals(0, fixture.provider.runs.get());
    }
  }

  @Test
  void aCallerThatReadsNothingOfALargeAnswerIsReleasedAtTheWriteTotal() throws Exception {
    // The head's bound is of another length than the write's, so a deadline of the write's length is the write's.
    ListenerLimits limits = Fixture.PROBE.withHead(ListenerLimits.HEAD);
    WatchedTimer timer = new WatchedTimer();
    try (Listener l = fixture.listen(limits, timer); RawClient c = new RawClient(l.address().getPort(), 4096)) {
      long t0 = System.nanoTime();
      c.send(Fixture.call("echo_bytes", Fixture.TOKEN, "{\"data\":\"\"}"));
      assertTrue(Fixture.waitFor(() -> !timer.of(limits.writeTotal()).isEmpty(), 5000), "no write deadline was armed: " + Fixture.state(l));
      long free = released(l, t0, 10_000);
      assertTrue(free >= 0, "not released: " + Fixture.state(l));
      assertEquals(1, timer.of(limits.writeTotal()).size(), "one write, one deadline");
      WatchedTimer.Deadline write = timer.of(limits.writeTotal()).get(0);
      assertTrue(Fixture.waitFor(() -> write.endedNanos != 0, 1000), "released, but not by the write deadline: " + Fixture.state(l));
      // From the arming, not from the request: the provider's time and the making of a large answer are under no deadline.
      Timing.due("write.blocked", Fixture.ms(write.armedNanos, write.endedNanos), 2000, "writeTotalMs=2000 answerBytes>" + Fixture.Provider.BIG.length
          + " armedAfterMs=" + Fixture.ms(t0, write.armedNanos) + " wentOffAfterMs=" + Fixture.ms(write.armedNanos, write.wentOffNanos)
          + " releasedAfterCloseMs=" + (free - Fixture.ms(t0, write.endedNanos)) + " " + Fixture.state(l));
    }
  }

  @Test
  void anIdleKeptAliveConnectionHoldsNoWorker() throws Exception {
    ListenerLimits one = Fixture.PROBE.withWorkers(1).withHead(ListenerLimits.HEAD);
    try (Listener l = fixture.listen(one); RawClient idle = new RawClient(l.address().getPort()).reading()) {
      idle.send(Fixture.ping(Fixture.TOKEN));
      assertEquals(200, idle.awaitAnswer(2000));
      assertTrue(!idle.finals().get(0).closes() && idle.endedNanos < 0, "kept alive");
      try (RawClient other = new RawClient(l.address().getPort()).reading()) {
        long t0 = System.nanoTime();
        other.send(Fixture.ping(Fixture.TOKEN));
        assertEquals(200, other.awaitAnswer(2000), other.text());
        Timing.prompt("pool.idle-holds-no-worker", Fixture.ms(t0, other.firstAnswerNanos), "workers=1 headMs=60000 " + Fixture.state(l));
        // The idle connection was not closed for it, and carries its next request.
        idle.send(Fixture.ping(Fixture.TOKEN));
        assertTrue(Fixture.waitFor(() -> idle.finals().size() == 2, 2000), idle.text());
        assertEquals(200, idle.finals().get(1).status());
        assertTrue(idle.endedNanos < 0, "the idle connection stayed open: " + idle.how);
      }
    }
  }

  @Test
  void aWholeHeadWaitsForABusyWorkerAndIsServedWhenItIsFree() throws Exception {
    ListenerLimits one = Fixture.PROBE.withWorkers(1).withHead(ListenerLimits.HEAD);
    try (Listener l = fixture.listen(one); RawClient held = new RawClient(l.address().getPort()).reading();
        RawClient next = new RawClient(l.address().getPort()).reading()) {
      held.send(Fixture.held(1000));
      assertTrue(Fixture.waitFor(() -> fixture.provider.runs.get() == 1 && l.workersBusy() == 1, 1000), Fixture.state(l));
      next.send(Fixture.ping(Fixture.TOKEN));
      assertTrue(Fixture.waitFor(() -> l.waitingCount() == 1, 1000), Fixture.state(l));
      assertEquals(200, held.awaitAnswer(2000), held.text());
      assertEquals(200, next.awaitAnswer(2000), next.text());
      // Each time is taken by its caller's own reader thread, so two answers this close may be seen in either order; the next test shows the order.
      Timing.prompt("pool.busy.served-after-answer", Math.abs(Fixture.ms(held.firstAnswerNanos, next.firstAnswerNanos)), "workers=1 heldMs=1000 "
          + Fixture.state(l));
    }
  }

  @Test
  void aWorkerIsBusyUntilItsAnswerIsWritten() throws Exception {
    ListenerLimits one = Fixture.PROBE.withWorkers(1).withHead(ListenerLimits.HEAD).withWriteTotal(ListenerLimits.WRITE_TOTAL);
    // The first caller reads nothing of a large answer until it is told to, so its answer stays partly written until then.
    try (Listener l = fixture.listen(one); RawClient first = new RawClient(l.address().getPort(), 64 * 1024);
        RawClient next = new RawClient(l.address().getPort()).reading()) {
      first.send(Fixture.call("echo_bytes", Fixture.TOKEN, "{\"data\":\"\"}"));
      assertTrue(Fixture.waitFor(() -> fixture.provider.runs.get() == 1 && l.workersBusy() == 1, 1000), Fixture.state(l));
      next.send(Fixture.ping(Fixture.TOKEN));
      assertTrue(Fixture.waitFor(() -> l.waitingCount() == 1, 1000), Fixture.state(l));
      Fixture.sleep(300);
      assertEquals(1, l.waitingCount(), "it waits while the first answer is being written, the provider long done: " + Fixture.state(l));
      assertEquals(1, fixture.provider.runs.get());
      assertEquals("nothing", next.outcome());
      long t0 = System.nanoTime();
      first.reading();
      assertEquals(200, next.awaitAnswer(5000), next.text());
      Timing.within("pool.busy.served-once-written", Fixture.ms(t0, next.firstAnswerNanos), 0, 5000, "workers=1 answerBytes>" + Fixture.Provider.BIG.length + " "
          + Fixture.state(l));
      assertTrue(Fixture.waitFor(() -> first.bytes() > Fixture.Provider.BIG.length, 5000), "the first answer is whole: " + first.bytes());
      assertEquals(2, fixture.provider.runs.get());
    }
  }

  @Test
  void aWholeHeadWaitingForAWorkerIsClosedAtItsHeadDeadline() throws Exception {
    ListenerLimits one = Fixture.PROBE.withWorkers(1).withHead(Duration.ofMillis(1000));
    try (Listener l = fixture.listen(one); RawClient held = new RawClient(l.address().getPort()).reading()) {
      held.send(Fixture.held(2500));
      assertTrue(Fixture.waitFor(() -> fixture.provider.runs.get() == 1 && l.workersBusy() == 1, 1000), Fixture.state(l));
      try (RawClient next = new RawClient(l.address().getPort()).reading()) {
        next.send(Fixture.ping(Fixture.TOKEN));
        next.awaitEnded(2000);
        // From before it connected: its head deadline runs from its accept, also while it waits.
        Timing.due("pool.waiting.head-deadline", Fixture.ms(next.startNanos, next.endedNanos), 1000,
            "headMs=1000 workers=1 next=" + next.outcome() + " " + Fixture.state(l));
        assertEquals(0, l.waitingCount());
      }
      assertEquals(200, held.awaitAnswer(3000), held.text());
      assertEquals(1, fixture.provider.runs.get(), "the waiting call never ran");
    }
  }

  @org.junit.jupiter.api.AfterEach
  void nothingWasReported() {
    assertTrue(fixture.reports.isEmpty(), "a caller's behaviour is no fault to report: " + fixture.reports);
  }

  @Test
  void silentCallersHoldNoWorkerAndAreClosedAtTheirHeadDeadline() throws Exception {
    ListenerLimits limits = Fixture.PROBE.withHead(Duration.ofMillis(1000));
    List<RawClient> silent = new ArrayList<>();
    try (Listener l = fixture.listen(limits)) {
      for (int i = 0; i < 4 * limits.workers(); i++) {
        silent.add(new RawClient(l.address().getPort()).reading());
      }
      assertTrue(Fixture.waitFor(() -> l.threadsRunning() == silent.size(), 1000), Fixture.state(l));
      assertEquals(0, l.workersBusy());
      try (RawClient valid = new RawClient(l.address().getPort()).reading()) {
        long t0 = System.nanoTime();
        valid.send(Fixture.ping(Fixture.TOKEN));
        int status = valid.awaitAnswer(3000);
        assertEquals(200, status, valid.text());
        Timing.prompt("pool.silent.answered", Fixture.ms(t0, valid.firstAnswerNanos),
            "workers=" + limits.workers() + " silent=" + silent.size() + " headMs=1000");
      }
      // From before the first silent caller connected: its head deadline runs from its accept.
      RawClient first = silent.get(0);
      first.awaitEnded(2000);
      Timing.due("pool.silent.closed", Fixture.ms(first.startNanos, first.endedNanos), 1000, "headMs=1000 first=" + first.how);
      List<RawClient> more = new ArrayList<>();
      long t1 = System.nanoTime();
      for (int i = 0; i < 10; i++) {
        RawClient c = new RawClient(l.address().getPort()).reading();
        c.send(Fixture.ping(Fixture.TOKEN));
        more.add(c);
      }
      int ok = 0;
      for (RawClient c : more) {
        if (c.awaitAnswer(2000) == 200) {
          ok++;
        }
        c.close();
      }
      assertEquals(10, ok);
      Timing.prompt("pool.recovered.ten-calls", Fixture.since(t1), "ok=" + ok + "/10 workers=" + limits.workers());
    } finally {
      silent.forEach(RawClient::close);
    }
  }
}
