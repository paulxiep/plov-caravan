package caravan.rpc.internal.server;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertInstanceOf;

import java.util.concurrent.Executor;
import java.util.concurrent.atomic.AtomicInteger;
import org.junit.jupiter.api.Test;

/**
 * The listener and the mount each build their dispatchers from the options they are given, and
 * every component is carried into them: an injected executor for the reports receives the reports
 * of both, rather than a reporting thread of each rebuilt dispatcher's own.
 */
class ReportsExecutorTest {
  private final AtomicInteger handedOn = new AtomicInteger();
  private final Executor counting = task -> {
    handedOn.incrementAndGet();
    task.run();
  };
  private final Fixture fixture = new Fixture(counting);

  private static String reported() {
    return Fixture.call("async_echo", Fixture.TOKEN, "{\"text\":\"" + Fixture.Provider.REPORTED + "\"}");
  }

  private void callAndAwaitReport(int port, int expected) {
    try (RawClient c = new RawClient(port).reading()) {
      c.send(reported());
      assertEquals(200, c.awaitAnswer(3000), c.text());
      assertEquals("{\"ok\":false,\"error\":{\"code\":\"IllegalStateException\",\"message\":\"an undeclared failure, for the reporter\"}}",
          c.finals().get(0).body());
    }
    Fixture.waitFor(() -> fixture.reports.size() >= expected, 2000);
  }

  @Test
  void theInjectedExecutorReceivesTheReportsOfTheListenerAndTheMount() throws Exception {
    try (Listener l = fixture.listen(Fixture.PROBE)) {
      callAndAwaitReport(l.address().getPort(), 1);
    }
    assertEquals(1, handedOn.get(), "the listener's report went through the injected executor");
    try (Host host = new Host(fixture)) {
      callAndAwaitReport(host.port(), 2);
    }
    assertEquals(2, handedOn.get(), "the mount's report went through the injected executor");
    assertEquals(2, fixture.reports.size());
    fixture.reports.forEach(r -> assertInstanceOf(IllegalStateException.class, r));
    System.out.println("PASS reports-executor jdk=" + Fixture.jdk() + " handedOn=" + handedOn.get() + " reports=" + fixture.reports.size());
  }
}
