package caravan.rpc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.junit.jupiter.api.Assertions.fail;

import fixtures.conformance.Conformance;
import java.io.BufferedReader;
import java.io.InputStreamReader;
import java.nio.charset.StandardCharsets;
import java.nio.file.Path;
import java.time.Duration;
import java.time.Instant;
import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;
import org.junit.jupiter.api.Test;

/**
 * A remote call's one deadline, against a stalled peer over a socket: the error names the deadline
 * that ended the call (the client's timeout, the context's deadline, or a context deadline already
 * past), and the first call in a fresh JVM ends on time.
 */
class DeadlinesTest {
  private static RpcTransportError expired(CompletableFuture<?> call) throws Exception {
    try {
      call.get(15, TimeUnit.SECONDS);
    } catch (ExecutionException e) {
      Throwable failure = RpcError.unwrap(e);
      assertEquals(RpcTransportError.class, failure.getClass(), String.valueOf(failure));
      return (RpcTransportError) failure;
    }
    throw new AssertionError("the call did not fail");
  }

  private static Conformance client(String url, long timeoutMs) {
    return Caravan.inProcess().client(Conformance.WAGON, ClientOptions.defaults().withUrl(url).withToken("chk-token").withTimeout(Duration.ofMillis(timeoutMs)));
  }

  @Test
  void theContextsDeadlineUnderTheClientsTimeoutIsNamed() throws Exception {
    try (RawPeer peer = new RawPeer(RawPeer.stall())) {
      long t0 = System.nanoTime();
      RpcTransportError e = expired(client(peer.url(), 5000).ping(CallContext.background().withTimeout(Duration.ofMillis(300)), Conformance.PingArgs.of()));
      long ms = TimeUnit.NANOSECONDS.toMillis(System.nanoTime() - t0);
      System.out.println("DEADLINE context 300 ms under timeout 5000 ms: ended after " + ms + " ms: " + e.getMessage());
      assertTrue(e.timedOut());
      assertTrue(e.requestWritten());
      assertTrue(e.getMessage().matches("Conformance\\.ping: no complete answer from " + peer.url()
          + " by the call context's deadline, \\d+ ms after the call was made; the request may have been delivered"), e.getMessage());
      assertFalse(e.getMessage().contains("5000"), e.getMessage());
      assertTrue(ms >= 290 && ms < 1000, "ended after " + ms + " ms");
    }
  }

  @Test
  void theClientsTimeoutUnderTheContextsDeadlineIsNamed() throws Exception {
    try (RawPeer peer = new RawPeer(RawPeer.stall())) {
      RpcTransportError e = expired(client(peer.url(), 300).ping(CallContext.background().withTimeout(Duration.ofMillis(5000)), Conformance.PingArgs.of()));
      System.out.println("DEADLINE timeout 300 ms under context 5000 ms: " + e.getMessage());
      assertTrue(e.timedOut());
      assertEquals("Conformance.ping: no complete answer from " + peer.url() + " within 300 ms, the client's timeout; the request may have been delivered",
          e.getMessage());
    }
  }

  @Test
  void aContextDeadlineAlreadyPastSendsNothingAndSaysSo() throws Exception {
    AtomicInteger attempts = new AtomicInteger();
    try (RawPeer peer = new RawPeer(RawPeer.stall())) {
      CallContext past = CallContext.background().withDeadline(Instant.now().minusSeconds(1));
      long t0 = System.nanoTime();
      RpcTransportError e = expired(Caravan.inProcess().client(Conformance.WAGON, ClientOptions.defaults().withUrl(peer.url())
          .withAttemptObserver(a -> attempts.incrementAndGet())).ping(past, Conformance.PingArgs.of()));
      long ms = TimeUnit.NANOSECONDS.toMillis(System.nanoTime() - t0);
      Thread.sleep(100);
      System.out.println("DEADLINE context already past: ended after " + ms + " ms, attempts=" + attempts.get() + " accepted=" + peer.accepted.get() + ": "
          + e.getMessage());
      assertTrue(e.timedOut());
      assertFalse(e.requestWritten());
      assertEquals("Conformance.ping: the call context's deadline had passed when the call to " + peer.url() + " was made; nothing was sent", e.getMessage());
      assertEquals(0, attempts.get());
      assertEquals(0, peer.accepted.get());
    }
  }

  /**
   * The first remote call of {@link FirstCallMain}, in a JVM of its own, on whichever JDK runs the
   * build, with every class of the class path loaded {@link SlowClassPath#DELAY_MS} late, as from
   * a cold or mounted disk: what the call loads after the client is built would end it late.
   */
  @Test
  void theFirstCallInAFreshJvmEndsAtItsDeadline() throws Exception {
    List<String> command = new ArrayList<>();
    command.add(Path.of(System.getProperty("java.home"), "bin", "java").toString());
    command.add("-Djava.system.class.loader=" + SlowClassPath.class.getName());
    command.add("-cp");
    command.add(System.getProperty("java.class.path"));
    command.add(FirstCallMain.class.getName());
    command.add("300");
    Process child = new ProcessBuilder(command).redirectErrorStream(true).start();
    List<String> lines = new CopyOnWriteArrayList<>();
    Thread reader = new Thread(() -> {
      try (BufferedReader in = new BufferedReader(new InputStreamReader(child.getInputStream(), StandardCharsets.UTF_8))) {
        for (String line = in.readLine(); line != null; line = in.readLine()) {
          lines.add(line);
          System.out.println(line);
        }
      } catch (java.io.IOException e) {
        lines.add("reader failed: " + e);
      }
    });
    reader.start();
    if (!child.waitFor(2, TimeUnit.MINUTES)) {
      child.destroyForcibly();
      fail("the JVM did not finish");
    }
    reader.join(10_000);
    assertTrue(lines.stream().anyMatch(l -> l.startsWith("FIRST-CALL ") && l.contains(" PASS")), "first call: " + lines);
    assertEquals(0, child.exitValue());
  }
}
