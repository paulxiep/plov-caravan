package caravan.rpc.internal.server;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import caravan.rpc.internal.dispatch.Dispatcher;
import java.io.IOException;
import java.net.InetAddress;
import java.net.InetSocketAddress;
import java.net.ServerSocket;
import java.util.List;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicReference;
import java.util.function.Supplier;
import org.junit.jupiter.api.Test;

/**
 * The listener's states and its HTTP/1.1 ({@code wire/startup-v2.md} §9.1, RFC 9112): starting
 * until {@link Listener#serve()}, ready, ownership taken once and given back once, a start that fails
 * owning nothing and leaving nothing behind, {@code close} not waiting for providers, keep-alive, {@code 100 Continue}
 * only after step 5 and only when asked for, and the HTTP layer's own refusals.
 */
class ListenerLifecycleTest {
  private final Fixture fixture = new Fixture();

  private static RawClient exchange(int port, String request) {
    RawClient c = new RawClient(port).reading();
    c.send(request);
    c.awaitAnswer(3000);
    return c;
  }

  @Test
  void startingAnswers503UntilServeThenReady() throws Exception {
    try (Listener l = Listener.start(Fixture.LOOPBACK, fixture.options(), Fixture.PROBE, fixture.ownership())) {
      int port = l.address().getPort();
      assertFalse(l.ready());
      try (RawClient health = exchange(port, Fixture.HEALTH); RawClient call = exchange(port, Fixture.ping(Fixture.TOKEN));
          RawClient wrong = exchange(port, Fixture.ping("wrong"))) {
        assertEquals(503, health.status());
        assertEquals(503, call.status());
        assertEquals(401, wrong.status());
        assertFalse(health.finals().get(0).closes(), "starting is not draining: the connection is kept");
      }
      l.serve();
      assertTrue(l.ready());
      try (RawClient health = exchange(port, Fixture.HEALTH)) {
        assertEquals(200, health.status());
      }
      assertEquals(0, fixture.provider.runs.get());
    }
  }

  @Test
  void ownershipIsTakenOnceAndGivenBackOnceWhenClosed() throws Exception {
    Listener l = fixture.listen(Fixture.PROBE);
    assertEquals(1, fixture.owned.get());
    assertEquals(0, fixture.released.get());
    l.drain().get(2, TimeUnit.SECONDS);
    l.closed().get(2, TimeUnit.SECONDS);
    l.drain().get(2, TimeUnit.SECONDS);
    l.close();
    assertEquals(1, fixture.released.get());
    assertTrue(l.draining());
    assertFalse(l.ready());
    l.serve();
    assertFalse(l.ready(), "a drained listener does not serve again");
    l.closed().complete(null);
    assertTrue(l.closed().isDone());
  }

  @Test
  void aStartThatFailsOwnsNothingAndLeavesNothingOpen() throws Exception {
    try (Listener first = fixture.listen(Fixture.PROBE)) {
      Fixture other = new Fixture();
      InetSocketAddress taken = first.address();
      assertThrows(IOException.class, () -> Listener.start(taken, other.options(), Fixture.PROBE, other.ownership()));
      assertEquals(0, other.owned.get(), "a start that did not bind owned its interfaces");
    }
    Fixture threadless = new Fixture();
    InetSocketAddress free = new InetSocketAddress(InetAddress.getLoopbackAddress(), freePort());
    assertThrows(OutOfMemoryError.class, () -> Listener.start(free, threadless.options(), Fixture.PROBE, threadless.ownership(), DeadlineTimer.JVM, (name, task) -> {
      throw new OutOfMemoryError("unable to create native thread");
    }));
    assertEquals(0, threadless.owned.get(), "a start without its accept thread owned its interfaces");
    try (ServerSocket again = new ServerSocket()) {
      again.bind(free);
    }
    Fixture twice = new Fixture();
    Dispatcher.Options bad = new Dispatcher.Options(List.of(twice.options().served().get(0), twice.options().served().get(0)), "bearer", Fixture.TOKEN,
        Fixture.LIMIT, () -> true, twice.reports::add);
    assertThrows(IllegalArgumentException.class, () -> Listener.start(Fixture.LOOPBACK, bad, Fixture.PROBE, twice.ownership()));
    assertEquals(0, twice.owned.get(), "a bad option is refused before anything is owned");
  }

  /** A checked exception the compiler knows nothing of, as a class written in Kotlin or Scala can throw it. */
  @Test
  void anUndeclaredExceptionLeavesNoMoreBehindThanAnyOther() throws Exception {
    Exception undeclared = new Exception("undeclared");
    for (String step : List.of("the accept thread", "the ownership")) {
      InetSocketAddress address = new InetSocketAddress(InetAddress.getLoopbackAddress(), freePort());
      AtomicReference<Thread> accepting = new AtomicReference<>();
      Exception thrown = assertThrows(Exception.class, () -> Listener.start(address, fixture.options(), Fixture.PROBE, () -> {
        if (step.equals("the ownership")) {
          throw ListenerLifecycleTest.<RuntimeException>unchecked(undeclared);
        }
        return fixture.ownership().own();
      }, DeadlineTimer.JVM, (name, task) -> {
        if (step.equals("the accept thread")) {
          throw ListenerLifecycleTest.<RuntimeException>unchecked(undeclared);
        }
        accepting.set(ServerThreads.startPlatform(name, task));
      }));
      assertSame(undeclared, thrown, step);
      try (ServerSocket again = new ServerSocket()) {
        again.bind(address);
      } catch (IOException held) {
        throw new AssertionError(step + ": the port is not free at once", held);
      }
      assertEquals(0, fixture.owned.get(), step + ": the failed start owned its interfaces");
      assertEquals(step.equals("the ownership"), accepting.get() != null, step + ": the accept thread was started");
      if (accepting.get() != null) {
        accepting.get().join(5000);
        assertEquals(Thread.State.TERMINATED, accepting.get().getState(), step + ": the accept thread ends");
      }
    }
  }

  @SuppressWarnings("unchecked")
  private static <E extends Throwable> E unchecked(Throwable thrown) throws E {
    throw (E) thrown;
  }

  private static int freePort() throws IOException {
    try (ServerSocket s = new ServerSocket()) {
      s.bind(Fixture.LOOPBACK);
      return s.getLocalPort();
    }
  }

  @Test
  void nothingIsAcceptedBeforeTheOwnershipHasBegun() throws Exception {
    InetSocketAddress address = new InetSocketAddress(InetAddress.getLoopbackAddress(), freePort());
    AtomicReference<RawClient> early = new AtomicReference<>();
    AtomicReference<String> seen = new AtomicReference<>();
    Listener l = Listener.start(address, fixture.options(), Fixture.PROBE, () -> {
      // Bound, so a caller connects; the accept thread is there, and waits for this to return.
      RawClient client = new RawClient(address.getPort()).reading();
      early.set(client);
      client.send(Fixture.HEALTH);
      Thread accepting = accepting(address.getPort());
      seen.set("connected=" + !client.refused + " accept thread=" + (accepting == null ? "none" : accepting.getState()) + " answered=" + !client.answers().isEmpty());
      return () -> {};
    });
    try (l; RawClient client = early.get()) {
      assertEquals("connected=true accept thread=WAITING answered=false", seen.get());
      assertEquals(503, client.awaitAnswer(3000), "accepted once the ownership has begun");
    }
  }

  /** The accept thread of the listener on {@code port}, once it is waiting; as it is after 5 s otherwise, or null. */
  private static Thread accepting(int port) {
    Supplier<Thread> find = () -> Thread.getAllStackTraces().keySet().stream().filter(t -> t.getName().equals(ServerThreads.PREFIX + "accept-" + port)).findFirst()
        .orElse(null);
    Fixture.waitFor(() -> find.get() != null && find.get().getState() == Thread.State.WAITING, 5000);
    return find.get();
  }

  @Test
  void closeDoesNotWaitForAProvider() throws Exception {
    Listener l = fixture.listen(Fixture.PROBE);
    try (RawClient held = new RawClient(l.address().getPort()).reading()) {
      held.send(Fixture.held(3000));
      assertTrue(Fixture.waitFor(() -> fixture.provider.runs.get() == 1, 1000));
      long t0 = System.nanoTime();
      l.close();
      l.closed().get(2, TimeUnit.SECONDS);
      held.awaitEnded(1000);
      Timing.prompt("close.with-held-call", Fixture.since(t0), "held=" + held.how + " " + Fixture.state(l));
      assertEquals("nothing", held.outcome());
      assertEquals(1, fixture.released.get());
    }
  }

  @Test
  void aConnectionCarriesRequestsUntilItSaysClose() throws Exception {
    try (Listener l = fixture.listen(Fixture.PROBE); RawClient c = new RawClient(l.address().getPort()).reading()) {
      c.send(Fixture.ping(Fixture.TOKEN) + Fixture.HEALTH);
      Fixture.waitFor(() -> c.finals().size() == 2, 2000);
      c.send("GET /_caravan/health HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n");
      Fixture.waitFor(() -> c.finals().size() == 3 && c.endedNanos >= 0, 2000);
      List<RawClient.Answer> answers = c.finals();
      assertEquals(3, answers.size(), c.text());
      assertEquals(200, answers.get(0).status());
      assertEquals(200, answers.get(1).status());
      assertFalse(answers.get(1).closes());
      assertTrue(answers.get(2).closes());
      assertEquals("EOF", c.how);
    }
  }

  @Test
  void http10AndHeadAreAnsweredAsHttpSays() throws Exception {
    try (Listener l = fixture.listen(Fixture.PROBE)) {
      int port = l.address().getPort();
      try (RawClient c = exchange(port, "GET /_caravan/health HTTP/1.0\r\n\r\n")) {
        assertEquals(200, c.status(), c.text());
        assertTrue(c.finals().get(0).closes());
        assertTrue(c.awaitEnded(1000));
      }
      try (RawClient c = new RawClient(port).reading()) {
        c.send("HEAD /_caravan/health HTTP/1.1\r\nHost: x\r\n\r\n" + Fixture.HEALTH);
        Fixture.waitFor(() -> c.text().contains("{\"ok\":true}"), 2000);
        String text = c.text();
        assertTrue(text.startsWith("HTTP/1.1 405 "), text);
        int second = text.indexOf("HTTP/1.1 200 ");
        assertTrue(second > 0, text);
        assertFalse(text.substring(0, second).contains("{"), "the answer to HEAD has no body: " + text);
      }
    }
  }

  @Test
  void continueIsSentOnlyAfterStepFiveAndOnlyWhenAskedFor() throws Exception {
    try (Listener l = fixture.listen(Fixture.PROBE)) {
      int port = l.address().getPort();
      String body = "{\"args\":{}}";
      try (RawClient c = new RawClient(port).reading()) {
        c.send(Fixture.head("POST", "/_caravan/rpc/Conformance/ping", Fixture.TOKEN, Fixture.IDENTITY,
            "Content-Length: " + body.length() + "\r\nExpect: 100-continue\r\n"));
        assertTrue(Fixture.waitFor(() -> !c.answers().isEmpty(), 2000));
        assertEquals(100, c.answers().get(0).status(), c.text());
        c.send(body);
        assertEquals(200, c.awaitAnswer(2000));
      }
      try (RawClient c = exchange(port, Fixture.head("POST", "/_caravan/rpc/Conformance/ping", "wrong", Fixture.IDENTITY,
          "Content-Length: " + body.length() + "\r\nExpect: 100-continue\r\n"))) {
        assertEquals(401, c.status());
        assertEquals(1, c.answers().size(), "no 100 Continue before a refusal: " + c.text());
      }
      try (RawClient c = exchange(port, Fixture.head("POST", "/_caravan/rpc/Conformance/ping", Fixture.TOKEN, "Conformance@1.3.0",
          "Content-Length: " + body.length() + "\r\nExpect: 100-continue\r\n"))) {
        assertEquals(400, c.status());
        assertEquals(1, c.answers().size(), "no 100 Continue before a step-5 refusal: " + c.text());
      }
      try (RawClient c = exchange(port, Fixture.ping(Fixture.TOKEN))) {
        assertEquals(1, c.answers().size(), "no 100 Continue when not asked for: " + c.text());
      }
    }
  }

  @Test
  void theHttpLayerRefusesWhatItCannotPassOn() throws Exception {
    try (Listener l = fixture.listen(Fixture.PROBE)) {
      int port = l.address().getPort();
      String[][] cases = {
        {"POST /_caravan/health HTTP/1.1\r\nX-Caravan-Rpc-Version: 2\r\n\r\n", "400"},
        {"GET /_caravan/health HTTP/1.1\r\nHost: a\r\nHost: b\r\n\r\n", "400"},
        {"GET  /_caravan/health HTTP/1.1\r\nHost: x\r\n\r\n", "400"},
        {"GET /_caravan/health HTTP/2.0\r\nHost: x\r\n\r\n", "505"},
        {"GET /_caravan/health HTTP/1.1\r\nHost: x\r\n folded\r\n\r\n", "400"},
        {"POST /_caravan/rpc/Conformance/ping HTTP/1.1\r\nHost: x\r\nTransfer-Encoding: gzip\r\n\r\n", "400"},
        {"GET http://example.test/_caravan/health HTTP/1.1\r\nHost: example.test\r\n\r\n", "200"},
      };
      for (String[] c : cases) {
        try (RawClient r = exchange(port, c[0])) {
          assertEquals(Integer.parseInt(c[1]), r.status(), c[0] + " -> " + r.text());
          if (!c[1].equals("200")) {
            assertTrue(r.finals().get(0).closes(), r.text());
            assertTrue(r.finals().get(0).body().startsWith("{\"ok\":false,\"error\":{\"code\":\"bad-request\""), r.text());
          }
        }
      }
      try (RawClient r = exchange(port, "GET /_caravan/health HTTP/1.1\r\nHost: x\r\nX-Long: " + "a".repeat(70 * 1024) + "\r\n\r\n")) {
        assertEquals(400, r.status(), "a head over the bound");
      }
    }
  }

  @Test
  void theServingHandleIsOneShape() {
    assertSame(Serving.class, Listener.class.getInterfaces()[0]);
    assertSame(Serving.class, Mount.class.getInterfaces()[0]);
  }
}
