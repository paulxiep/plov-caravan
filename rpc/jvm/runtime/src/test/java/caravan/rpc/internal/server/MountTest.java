package caravan.rpc.internal.server;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.util.ArrayList;
import java.util.List;
import java.util.Set;
import java.util.TreeSet;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicLong;
import org.junit.jupiter.api.Test;

/**
 * The mount in an application's own {@code HttpServer} (see {@link Mount}; {@code
 * wire/startup-v2.md} §10): it answers beside the application's route, refuses a path that is not
 * canonical, sets no system property, owns its interfaces from mounting until close, and drains on
 * the host's request with admitted calls answered whole.
 */
class MountTest {
  private final Fixture fixture = new Fixture();

  private static RawClient exchange(int port, String request) {
    RawClient c = new RawClient(port).reading();
    c.send(request);
    c.awaitAnswer(3000);
    return c;
  }

  private static Set<String> properties() {
    return new TreeSet<>(System.getProperties().stringPropertyNames());
  }

  @Test
  void itAnswersBesideTheApplicationsRouteAndSetsNoSystemProperty() throws Exception {
    Set<String> before = properties();
    try (Host host = new Host(fixture)) {
      int port = host.port();
      try (RawClient about = exchange(port, "GET /about HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n");
          RawClient health = exchange(port, Fixture.HEALTH);
          RawClient ping = exchange(port, Fixture.ping(Fixture.TOKEN))) {
        assertEquals(200, about.status());
        assertEquals("about", about.finals().get(0).body());
        assertEquals(200, health.status(), health.text());
        assertEquals("{\"ok\":true}", health.finals().get(0).body());
        assertEquals(200, ping.status(), ping.text());
      }
      assertTrue(host.mount.ready());
      assertFalse(host.mount.draining());
    }
    Set<String> after = properties();
    assertEquals(before, after, "the mount set or cleared a system property");
    for (String name : after) {
      assertFalse(name.startsWith("sun.net.httpserver."), name);
    }
    System.out.println("PASS mount beside /about; system properties before and after: " + before.size() + " names, equal, none sun.net.httpserver.*");
  }

  @Test
  void aPathThatIsNotCanonicalIsRefusedUnread() throws Exception {
    try (Host host = new Host(fixture)) {
      int port = host.port();
      List<String> paths = List.of("/_caravan/../about", "/_caravan/rpc/../health", "/_caravan/./health", "/_caravan//health", "/_caravan/rpc/Conformance/%70ing",
          "/_caravan/rpc/Conformance%2Fping");
      for (String path : paths) {
        String request = Fixture.head("POST", path, Fixture.TOKEN, Fixture.IDENTITY, "Content-Length: 11\r\n") + "{\"args\":{}}";
        try (RawClient c = exchange(port, request)) {
          assertEquals(400, c.status(), path + ": " + c.text());
          assertTrue(c.finals().get(0).body().contains("not a canonical wire route"), c.text());
        }
      }
      assertEquals(0, fixture.provider.runs.get());
    }
    assertFalse(Requests.isCanonicalRoute("/about"));
    assertTrue(Requests.isCanonicalRoute("/_caravan/rpc/Conformance/ping"));
    assertTrue(Requests.isCanonicalRoute("/_caravan/health"));
  }

  @Test
  void theMountOwnsItsInterfacesFromMountingUntilClose() throws Exception {
    Host host = new Host(fixture);
    try {
      assertEquals(1, fixture.owned.get());
      assertEquals(0, fixture.released.get());
      host.mount.close();
      assertEquals(1, fixture.released.get());
      host.mount.close();
      assertEquals(1, fixture.released.get(), "given back once");
      assertTrue(host.mount.draining());
      assertFalse(host.mount.ready());
      host.mount.resume();
      assertTrue(host.mount.draining(), "a closed mount stays draining");
      try (RawClient health = exchange(host.port(), Fixture.HEALTH); RawClient ping = exchange(host.port(), Fixture.ping(Fixture.TOKEN))) {
        assertEquals(503, health.status());
        assertEquals(503, ping.status());
      }
    } finally {
      host.close();
    }
    // Two owners of one interface: each gives back its own, once.
    Fixture shared = new Fixture();
    Mount first = Mount.open(shared.options(), MountLimits.defaults(), shared.ownership());
    Mount second = Mount.open(shared.options(), MountLimits.defaults(), shared.ownership());
    assertEquals(2, shared.owned.get());
    first.close();
    assertEquals(1, shared.released.get());
    assertTrue(second.ready());
    second.close();
    assertEquals(2, shared.released.get());
  }

  @Test
  void aDrainAnswersAdmittedCallsWholeAndNewOnes503() throws Exception {
    try (Host host = new Host(fixture)) {
      int port = host.port();
      try (RawClient held = new RawClient(port).reading()) {
        held.send(Fixture.held(1200));
        assertTrue(Fixture.waitFor(() -> fixture.provider.runs.get() == 1, 2000));
        long t0 = System.nanoTime();
        AtomicLong doneAt = new AtomicLong(-1);
        CompletableFuture<Void> drained = host.mount.drain().thenRun(() -> doneAt.set(System.nanoTime()));
        assertFalse(drained.isDone());
        List<RawClient> during = new ArrayList<>();
        try {
          during.add(exchange(port, Fixture.ping(Fixture.TOKEN)));
          during.add(exchange(port, Fixture.ping("wrong")));
          during.add(exchange(port, Fixture.HEALTH));
          assertEquals(503, during.get(0).status(), during.get(0).text());
          assertEquals(401, during.get(1).status());
          assertEquals(503, during.get(2).status());
          assertTrue(held.firstAnswerNanos < 0, "the three were answered before the held call");
        } finally {
          during.forEach(RawClient::close);
        }
        drained.get(5, TimeUnit.SECONDS);
        assertEquals(200, held.awaitAnswer(1000));
        assertEquals("{\"ok\":true,\"result\":\"held\"}", held.finals().get(0).body());
        long answered = Fixture.ms(t0, held.firstAnswerNanos);
        long done = Fixture.ms(t0, doneAt.get());
        Timing.prompt("mount.drain.after-answer", Math.abs(done - answered), "heldAnsweredMs=" + answered + " drainDoneMs=" + done);
        assertEquals(1, fixture.provider.runs.get());
      }
      host.mount.resume();
      try (RawClient health = exchange(port, Fixture.HEALTH)) {
        assertEquals(200, health.status(), "the host took its drain request back");
      }
      long t1 = System.nanoTime();
      host.mount.drain().get(1, TimeUnit.SECONDS);
      Timing.prompt("mount.drain.nothing-in-flight", Fixture.since(t1), "");
      assertEquals(0, fixture.released.get(), "draining gives nothing back; close does");
    }
  }

  @Test
  void anEarlyRefusalOnTheMountSaysCloseAndIsReadWhole() throws Exception {
    try (Host host = new Host(fixture); RawClient c = new RawClient(host.port()).reading()) {
      c.send(Fixture.head("POST", "/_caravan/rpc/Conformance/ping", "wrong", Fixture.IDENTITY, "Content-Length: 4194304\r\n"));
      int status = c.awaitAnswer(3000);
      assertEquals(401, status, c.text());
      assertTrue(c.finals().get(0).closes(), c.text());
      Timing.prompt("mount.early-refusal.answer", Fixture.ms(c.startNanos, c.firstAnswerNanos), "bodyUnsent=4194304");
    }
  }
}
