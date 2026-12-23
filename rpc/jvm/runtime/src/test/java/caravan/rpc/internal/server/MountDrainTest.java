package caravan.rpc.internal.server;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;

/**
 * What a mount's drain waits for (see {@link Mount}): the requests in flight when it was asked for
 * and no other, each until its answer is written, whatever its caller does with its body
 * afterwards. The held calls are held by gates, so nothing here is a matter of time but the bounds
 * that are stated and printed.
 */
class MountDrainTest {
  /** How long a drain with nothing left to wait for may take; it is measured and printed. */
  private static final long DONE_MS = 2000;

  private final Fixture fixture = new Fixture();
  private final List<RawClient> clients = new ArrayList<>();

  @AfterEach
  void closeCallers() {
    clients.forEach(RawClient::close);
  }

  private RawClient caller(Host host, String request) {
    RawClient c = new RawClient(host.port()).reading();
    clients.add(c);
    c.send(request);
    return c;
  }

  /** A call the mount has admitted and whose provider holds it until its gate is opened. */
  private RawClient held(Host host, String name) {
    int before = fixture.provider.started.size();
    RawClient c = caller(host, Fixture.gated(name));
    assertTrue(Fixture.waitFor(() -> fixture.provider.started.size() == before + 1, 5000), "the call " + name + " is held: " + c.outcome());
    return c;
  }

  private void answered(RawClient c, String name) {
    fixture.provider.gate(name).complete(null);
    assertEquals(200, c.awaitAnswer(5000), c.text());
    assertEquals("{\"ok\":true,\"result\":\"gated-" + name + "\"}", c.finals().get(0).body());
  }

  /** Whether {@code drain} is done within the stated time; the time it took is printed. */
  private static void done(String name, CompletableFuture<Void> drain, String more) {
    long t0 = System.nanoTime();
    // Asked, not waited on: a thread in get() helps to run what else hangs on the future, so also what a test lets block.
    boolean done = Fixture.waitFor(drain::isDone, DONE_MS);
    System.out.println("TIMING case=" + name + " jdk=" + Fixture.jdk() + " boundMs=[0," + DONE_MS + "] measuredMs=" + Fixture.since(t0) + " done=" + done + " " + more);
    assertTrue(done, name + ": the drain is not done after " + DONE_MS + " ms, " + more);
    drain.getNow(null); // done, and without an error
  }

  @Test
  void aCallAdmittedAfterAResumeDoesNotHoldTheDrainBeforeIt() throws Exception {
    try (Host host = new Host(fixture)) {
      RawClient a = held(host, "a");
      CompletableFuture<Void> first = host.mount.drain();
      assertFalse(first.isDone());
      host.mount.resume();
      RawClient b = held(host, "b");
      answered(a, "a");
      done("mount.drain.resumed", first, "while a later call is held");
      assertEquals("nothing", b.outcome(), "the later call is still held");
      CompletableFuture<Void> second = host.mount.drain();
      assertFalse(second.isDone(), "a drain asked for now waits for it");
      answered(b, "b");
      done("mount.drain.second", second, "after the later call's answer");
    }
  }

  @Test
  void overlappingDrainsEachWaitForTheirOwnRequests() throws Exception {
    try (Host host = new Host(fixture)) {
      RawClient a = held(host, "a");
      CompletableFuture<Void> forA = host.mount.drain();
      host.mount.resume();
      RawClient b = held(host, "b");
      CompletableFuture<Void> forAB = host.mount.drain();
      host.mount.resume();
      RawClient c = held(host, "c");
      CompletableFuture<Void> forABC = host.mount.drain();
      assertEquals(List.of(false, false, false), List.of(forA.isDone(), forAB.isDone(), forABC.isDone()));
      // What waits on one drain blocks its own thread and no other drain.
      CountDownLatch letGo = new CountDownLatch(1);
      CompletableFuture<Void> blocked = forA.thenRun(() -> {
        try {
          letGo.await(20, TimeUnit.SECONDS);
        } catch (InterruptedException e) {
          Thread.currentThread().interrupt();
        }
      });
      try {
        answered(a, "a");
        done("mount.drain.of-a", forA, "b and c held");
        answered(c, "c");
        assertFalse(forAB.isDone() || forABC.isDone(), "b is held");
        answered(b, "b");
        done("mount.drain.of-a-b", forAB, "");
        done("mount.drain.of-a-b-c", forABC, "");
        assertFalse(blocked.isDone());
      } finally {
        letGo.countDown();
      }
      blocked.get(5, TimeUnit.SECONDS);
      assertTrue(host.mount.draining());
    }
  }

  @Test
  void anAnsweredRefusalWhoseBodyIsWithheldDoesNotHoldTheDrain() throws Exception {
    try (Host host = new Host(fixture)) {
      RawClient c = caller(host, Fixture.head("POST", "/_caravan/rpc/Conformance/ping", "wrong", Fixture.IDENTITY, "Content-Length: 100\r\n"));
      assertEquals(401, c.awaitAnswer(5000), c.text());
      assertTrue(c.finals().get(0).closes(), c.text());
      done("mount.drain.withheld-body", host.mount.drain(), "caller=" + c.how);
      assertEquals("open", c.how, "the caller is still connected");
      // What becomes of the silent caller is the host's: printed, not asserted.
      long discard = MountLimits.defaults().discard().toMillis();
      Fixture.sleep(discard + 750);
      List<String> threads = Thread.getAllStackTraces().keySet().stream().map(Thread::getName).filter(n -> n.startsWith(ServerThreads.PREFIX + "mount-")).toList();
      System.out.println("OBSERVED case=mount.silent-after-refusal jdk=" + Fixture.jdk() + " discardMs=" + discard + " atMs=" + Fixture.ms(c.firstAnswerNanos, System.nanoTime())
          + " caller=" + c.how + " mountThreads=" + threads);
      assertEquals(List.of(), threads, "the mount leaves no thread of its own behind");
    }
  }

  @Test
  void aCallerThatTricklesAfterARefusalIsEndedAtTheDiscardTime() throws Exception {
    long discard = MountLimits.defaults().discard().toMillis();
    long every = 100;
    try (Host host = new Host(fixture); RawClient c = new RawClient(host.port()).reading()) {
      long t0 = System.nanoTime();
      c.send(Fixture.head("POST", "/_caravan/rpc/Conformance/ping", "wrong", Fixture.IDENTITY, "Content-Length: 4194304\r\n"));
      while (c.endedNanos < 0 && Fixture.since(t0) < 3 * discard) {
        c.send("0");
        Fixture.sleep(every);
      }
      assertEquals(401, c.status(), c.text());
      Timing.within("mount.trickle.ended", Fixture.ms(t0, c.endedNanos), discard, discard + every + Timing.TOLERANCE_MS, "byteEveryMs=" + every + " caller=" + c.how);
    }
  }

  @Test
  void aCallWhoseCallerLeavesDuringItsAnswerDoesNotHoldTheDrain() throws Exception {
    try (Host host = new Host(fixture)) {
      CompletableFuture<Void> drained;
      try (RawClient c = new RawClient(host.port(), 4096)) {
        // It reads nothing of an answer too large for the socket's buffers, so the write is under way until it leaves.
        c.send(Fixture.call("echo_bytes", Fixture.TOKEN, "{\"data\":\"\"}"));
        assertTrue(Fixture.waitFor(() -> fixture.provider.runs.get() == 1, 5000));
        drained = host.mount.drain();
        assertFalse(drained.isDone(), "its answer is not written");
      }
      done("mount.drain.caller-left", drained, "answerBytes>" + Fixture.Provider.BIG.length);
      host.mount.resume();
      RawClient after = held(host, "after");
      CompletableFuture<Void> next = host.mount.drain();
      assertFalse(next.isDone(), "the failed request was released once, and only itself");
      answered(after, "after");
      done("mount.drain.after-a-failure", next, "");
    }
  }
}
