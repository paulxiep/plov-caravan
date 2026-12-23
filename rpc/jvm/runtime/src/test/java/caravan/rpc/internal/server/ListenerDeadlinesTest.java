package caravan.rpc.internal.server;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.time.Duration;
import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.TimeUnit;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;

/**
 * A deadline against what it bounds (see {@link Listener}): the first of the two stands, whatever
 * the timer's thread was doing. {@link HandTimer} gives each order for certain: an expiry that began
 * in time and goes on after its phase is over ends nothing, one that takes effect first ends the
 * request unserved, and a request whose deadline has passed is not admitted though its timer is
 * late. The last test runs the JVM's own timer against the release of a worker.
 */
class ListenerDeadlinesTest {
  private static final Duration HEAD = Duration.ofSeconds(60);
  private static final Duration BODY = Duration.ofSeconds(50);
  private static final Duration WRITE = Duration.ofSeconds(40);
  private static final Duration DISCARD = Duration.ofSeconds(30);
  /** Every bound is another length, so an expiry says by its length what it is for. */
  private static final ListenerLimits LIMITS = ListenerLimits.defaults()
      .withHead(HEAD)
      .withBodyTotal(BODY)
      .withBodyStall(Duration.ofSeconds(25))
      .withWriteTotal(WRITE)
      .withDiscard(DISCARD, 16L << 20)
      .withCloseWait(Duration.ofSeconds(20))
      .withWorkers(1);
  /** Longer than any bound. */
  private static final Duration LONG = Duration.ofSeconds(61);
  private static final long WAIT_MS = 5000;

  private final Fixture fixture = new Fixture();
  private final HandTimer timer = new HandTimer();
  private final List<RawClient> clients = new ArrayList<>();

  @AfterEach
  void nothingWasReported() {
    clients.forEach(RawClient::close);
    assertTrue(fixture.reports.isEmpty(), "a caller's behaviour is no fault to report: " + fixture.reports);
  }

  private RawClient caller(Listener l, String text) {
    RawClient c = new RawClient(l.address().getPort()).reading();
    clients.add(c);
    c.send(text);
    return c;
  }

  private static void until(Listener l, java.util.function.BooleanSupplier condition) {
    assertTrue(Fixture.waitFor(condition, WAIT_MS), Fixture.state(l));
  }

  /** A caller whose gated call, the {@code nth} of the provider's, is running. */
  private RawClient running(Listener l, String name, int nth) {
    RawClient c = caller(l, Fixture.gated(name));
    until(l, () -> fixture.provider.started.size() == nth);
    return c;
  }

  /** A caller whose whole request waits for a worker. */
  private RawClient queued(Listener l, String request) {
    int before = l.waitingCount();
    RawClient c = caller(l, request);
    until(l, () -> l.waitingCount() == before + 1);
    return c;
  }

  private void answered(Listener l, RawClient c, String name) {
    fixture.provider.gate(name).complete(null);
    assertEquals(200, c.awaitAnswer(WAIT_MS), "the admitted request " + name + " is answered: " + c.outcome() + "/" + c.how + " " + Fixture.state(l));
  }

  private static void ended(Listener l, RawClient c) {
    assertTrue(c.awaitEnded(WAIT_MS), "the connection is closed: " + Fixture.state(l));
    assertEquals("nothing", c.outcome());
  }

  private static void atRest(Listener l) {
    until(l, () -> l.workersBusy() == 0 && l.heldCount() == 0 && l.waitingCount() == 0);
  }

  /** What {@code c} is told of once more, over the same connection: it is still there and has its place. */
  private static void carriesAnother(Listener l, RawClient c) {
    int before = c.finals().size();
    c.send(Fixture.HEALTH);
    until(l, () -> c.finals().size() == before + 1 || c.endedNanos >= 0);
    assertEquals(before + 1, c.finals().size(), "the connection carries another request: " + c.how);
  }

  @Test
  void anExpiryThatGoesOnAfterItsRequestWasAdmittedEndsNothing() throws Exception {
    try (Listener l = fixture.listen(LIMITS, timer)) {
      RawClient c = running(l, "one", 1);
      timer.pass(LONG);
      timer.of(HEAD).get(0).goOff();
      assertEquals(1, l.heldCount(), "the admitted request is still held: " + Fixture.state(l));
      answered(l, c, "one");
      carriesAnother(l, c);
      atRest(l);
    }
  }

  @Test
  void anExpiryThatGoesOnAfterItsWaitingRequestWasGivenAWorkerEndsNothing() throws Exception {
    try (Listener l = fixture.listen(LIMITS, timer)) {
      RawClient first = running(l, "one", 1);
      RawClient second = queued(l, Fixture.gated("two"));
      HandTimer.Expiry head = timer.of(HEAD).get(1);
      answered(l, first, "one");
      until(l, () -> fixture.provider.started.size() == 2);
      timer.pass(LONG);
      head.goOff();
      assertEquals(1, l.heldCount(), "the admitted request is still held: " + Fixture.state(l));
      answered(l, second, "two");
      carriesAnother(l, second);
      atRest(l);
    }
  }

  @Test
  void anExpiryThatTakesEffectFirstEndsItsRequestUnserved() throws Exception {
    try (Listener l = fixture.listen(LIMITS, timer)) {
      RawClient busy = running(l, "one", 1);
      RawClient waiting = queued(l, Fixture.ping(Fixture.TOKEN));
      String ping = Fixture.ping(Fixture.TOKEN);
      RawClient partial = caller(l, ping.substring(0, 20));
      until(l, () -> l.countIn(Connection.Phase.HEAD) == 2);
      List<HandTimer.Expiry> heads = timer.of(HEAD);
      heads.get(1).goOff();
      heads.get(2).goOff();
      assertEquals(2, l.countIn(Connection.Phase.HEAD), "no expiry counts before its time");
      timer.pass(LONG);
      heads.get(1).goOff();
      heads.get(2).goOff();
      assertEquals(0, l.waitingCount(), "it waits for no worker any more");
      partial.send(ping.substring(20));
      ended(l, waiting);
      ended(l, partial);
      answered(l, busy, "one");
      atRest(l);
      assertEquals(1, fixture.provider.runs.get(), "neither request ran");
    }
  }

  @Test
  void aHeadThatIsWholeOnlyAfterItsDeadlineIsNotAdmittedThoughTheTimerIsLate() throws Exception {
    try (Listener l = fixture.listen(LIMITS, timer)) {
      String ping = Fixture.ping(Fixture.TOKEN);
      RawClient c = caller(l, ping.substring(0, 20));
      until(l, () -> l.countIn(Connection.Phase.HEAD) == 1);
      timer.pass(LONG);
      c.send(ping.substring(20));
      ended(l, c);
      atRest(l);
      assertEquals(0, fixture.provider.runs.get());
    }
  }

  @Test
  void aFreedWorkerPassesOverARequestWhoseDeadlineHasPassedThoughTheTimerIsLate() throws Exception {
    try (Listener l = fixture.listen(LIMITS, timer)) {
      RawClient busy = running(l, "one", 1);
      RawClient late = queued(l, Fixture.gated("late"));
      timer.pass(LONG);
      RawClient next = queued(l, Fixture.gated("next"));
      answered(l, busy, "one");
      ended(l, late);
      answered(l, next, "next");
      atRest(l);
      assertEquals(List.of("gated-one", "gated-next"), fixture.provider.started);
    }
  }

  @Test
  void noExpiryOfAFinishedPhaseEndsALaterPhaseOrALaterRequest() throws Exception {
    try (Listener l = fixture.listen(LIMITS, timer)) {
      String body = "{\"args\":{\"text\":\"gated-one\",\"delay_ms\":0}}";
      RawClient c = caller(l, Fixture.head("POST", "/_caravan/rpc/Conformance/async_echo", Fixture.TOKEN, Fixture.IDENTITY,
          "Expect: 100-continue\r\nContent-Length: " + body.length() + "\r\n"));
      until(l, () -> !timer.of(BODY).isEmpty() && c.answers().size() == 1);
      // The body is awaited: the head and the 100 Continue are over.
      List<HandTimer.Expiry> over = timer.cancelled();
      assertEquals(2, over.size(), "the head's deadline and the interim answer's");
      timer.pass(DISCARD);
      over.forEach(HandTimer.Expiry::goOff);
      c.send(body);
      until(l, () -> fixture.provider.started.size() == 1);
      // The provider runs: the body is over too.
      timer.pass(LONG);
      over = timer.cancelled();
      assertEquals(3, over.size());
      over.forEach(HandTimer.Expiry::goOff);
      answered(l, c, "one");
      until(l, () -> timer.of(HEAD).size() == 2);
      // Idle under a deadline of its own: the answer is over too.
      over = timer.cancelled();
      assertEquals(4, over.size());
      timer.pass(Duration.ofSeconds(1));
      over.forEach(HandTimer.Expiry::goOff);
      assertEquals(1, l.countIn(Connection.Phase.IDLE), Fixture.state(l));
      c.send(Fixture.gated("two"));
      until(l, () -> fixture.provider.started.size() == 2 || c.endedNanos >= 0);
      // The second request runs: every deadline there was is over.
      timer.pass(LONG);
      over = timer.cancelled();
      assertEquals(6, over.size());
      over.forEach(HandTimer.Expiry::goOff);
      fixture.provider.gate("two").complete(null);
      until(l, () -> c.finals().size() == 2 || c.endedNanos >= 0);
      assertEquals(2, c.finals().size(), "both requests are answered: " + c.how);
      carriesAnother(l, c);
      atRest(l);
    }
  }

  @Test
  void theWriteDeadlineIsOverWhenTheDiscardBegins() throws Exception {
    try (Listener l = fixture.listen(LIMITS, timer)) {
      RawClient c = caller(l, Fixture.head("POST", "/_caravan/rpc/Conformance/ping", "wrong", Fixture.IDENTITY, "Content-Length: 11\r\n"));
      assertEquals(401, c.awaitAnswer(WAIT_MS));
      until(l, () -> timer.of(DISCARD).size() == 1);
      timer.pass(LONG);
      timer.cancelled().forEach(HandTimer.Expiry::goOff);
      assertEquals(1, l.countIn(Connection.Phase.CLOSING), "what the caller still sends is being dropped: " + Fixture.state(l));
      timer.of(DISCARD).get(0).goOff();
      assertEquals(0, l.connectionCount(), "the discard's own deadline ends it: " + Fixture.state(l));
    }
  }

  @Test
  void aRequestRefusedAsADrainBeginsIsUnderItsHeadDeadlineNoMore() throws Exception {
    try (Listener l = fixture.listen(LIMITS, timer)) {
      RawClient busy = running(l, "one", 1);
      RawClient refused = queued(l, Fixture.head("POST", "/_caravan/rpc/Conformance/ping", Fixture.TOKEN, Fixture.IDENTITY, "Content-Length: 11\r\n"));
      HandTimer.Expiry head = timer.of(HEAD).get(1);
      CompletableFuture<Void> drained = l.drain();
      assertEquals(503, refused.awaitAnswer(WAIT_MS));
      until(l, () -> timer.of(DISCARD).size() == 1);
      timer.pass(LONG);
      head.goOff();
      assertEquals(1, l.countIn(Connection.Phase.CLOSING), "its discard goes on: " + Fixture.state(l));
      timer.of(DISCARD).get(0).goOff();
      answered(l, busy, "one");
      drained.get(WAIT_MS, TimeUnit.MILLISECONDS);
      assertEquals(1, fixture.released.get());
    }
  }

  @Test
  void aBodyThatIsWholeOnlyAfterItsTotalReachesNoProviderThoughTheTimerIsLate() throws Exception {
    try (Listener l = fixture.listen(LIMITS, timer)) {
      String ping = Fixture.ping(Fixture.TOKEN);
      RawClient c = caller(l, ping.substring(0, ping.length() - 5));
      until(l, () -> timer.of(BODY).size() == 1);
      timer.pass(LONG);
      c.send(ping.substring(ping.length() - 5));
      ended(l, c);
      atRest(l);
      assertEquals(0, fixture.provider.runs.get());
      assertEquals(200, caller(l, ping).awaitAnswer(WAIT_MS), "the worker is free for the next");
    }
  }

  @Test
  void withTheJvmsTimerEveryRequestWhoseProviderRanIsAnswered() throws Exception {
    int reps = 400;
    long headMs = 30;
    int ran = 0;
    int unserved = 0;
    int unanswered = 0;
    ListenerLimits limits = LIMITS.withHead(Duration.ofMillis(headMs));
    try (Listener l = fixture.listen(limits)) {
      for (int rep = 0; rep < reps; rep++) {
        String name = "one-" + rep;
        String second = Fixture.Provider.GATED + "two-" + rep;
        fixture.provider.gate("two-" + rep).complete(null);
        // The holder has the head deadline too: on a machine that pauses here it may miss it, and is sent again.
        RawClient one = null;
        for (int tries = 0; tries < 50 && !fixture.provider.started.contains(Fixture.Provider.GATED + name); tries++) {
          RawClient holder = caller(l, Fixture.gated(name));
          Fixture.waitFor(() -> fixture.provider.started.contains(Fixture.Provider.GATED + name) || holder.endedNanos >= 0, WAIT_MS);
          one = holder;
        }
        long t0 = System.nanoTime();
        RawClient two = caller(l, Fixture.gated("two-" + rep));
        // The only worker is released as the head deadline of the request that waits for it passes, 0.3 ms before to 0.3 ms after in steps of 10 us.
        long until = t0 + TimeUnit.MILLISECONDS.toNanos(headMs) + (rep % 60 - 30) * 10_000L;
        while (System.nanoTime() - until < 0) {
          Thread.onSpinWait();
        }
        fixture.provider.gate(name).complete(null);
        assertEquals(200, one.awaitAnswer(WAIT_MS), one.outcome());
        until(l, () -> two.status() > 0 || two.endedNanos >= 0);
        atRest(l);
        boolean served = fixture.provider.started.contains(second);
        if (served) {
          ran++;
        } else {
          unserved++;
        }
        if (served && two.status() != 200) {
          unanswered++;
        }
        assertFalse(!served && two.status() == 200, "no answer without its provider");
        one.close();
        two.close();
      }
    }
    System.out.println("RESULT case=deadline-against-release jdk=" + Fixture.jdk() + " reps=" + reps + " headMs=" + headMs + " ran=" + ran + " notAdmitted="
        + unserved + " ranButUnanswered=" + unanswered);
    assertEquals(0, unanswered, "a request whose provider ran is answered; ran=" + ran + " of " + reps);
  }
}
