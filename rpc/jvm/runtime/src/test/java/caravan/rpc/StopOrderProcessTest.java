package caravan.rpc;

import static caravan.rpc.ChildServer.TOKEN;
import static caravan.rpc.ChildServer.freePort;
import static caravan.rpc.ChildServer.health;
import static caravan.rpc.ChildServer.held;
import static caravan.rpc.ChildServer.noRefusalLine;
import static caravan.rpc.ChildServer.ping;
import static caravan.rpc.ChildServer.poll;
import static caravan.rpc.ChildServer.serving;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.io.IOException;
import java.net.Socket;
import java.net.http.HttpResponse;
import java.nio.charset.StandardCharsets;
import java.util.Collections;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.TimeUnit;
import java.util.function.Predicate;
import org.junit.jupiter.api.Test;

/**
 * What decides a process's end, and in which order its stop goes ({@code wire/startup-v2.md} §9),
 * under the real launcher with real signals: every case holds a step of {@link StopMain} and looks at
 * the process from outside meanwhile.
 */
class StopOrderProcessTest {
  private static final int WAIT = 30;

  private static ChildJvm start(String role, int port, String... words) throws IOException {
    return ChildJvm.start(List.of(), StopMain.class, List.of(words), serving(role, port));
  }

  /** {@code main+serve:} with {@code main} running and the server ready. */
  private static ChildJvm ready(int port, String... words) throws Exception {
    ChildJvm child = start("main+serve:", port, words);
    child.await("main-ready"::equals, WAIT);
    assertEquals(200, poll(() -> health(port), 200), "never ready: " + child.out + child.err);
    return child;
  }

  /** A call the provider holds until {@code release-held}: the drain has it to wait for. */
  private static CompletableFuture<HttpResponse<String>> admitted(ChildJvm child, int port) throws InterruptedException {
    int before = Collections.frequency(child.out, "admitted");
    CompletableFuture<HttpResponse<String>> answer = held(port);
    long until = System.nanoTime() + TimeUnit.SECONDS.toNanos(WAIT);
    while (Collections.frequency(child.out, "admitted") == before && System.nanoTime() < until) {
      Thread.sleep(5);
    }
    assertEquals(before + 1, Collections.frequency(child.out, "admitted"), "the held call was not admitted: " + child.out);
    return answer;
  }

  private static void whole(CompletableFuture<HttpResponse<String>> answer) throws Exception {
    HttpResponse<String> response = answer.get(WAIT, TimeUnit.SECONDS);
    assertEquals(200, response.statusCode());
    assertEquals("{\"ok\":true,\"result\":\"held\"}", response.body());
  }

  private static void refusesNewCalls(int port) {
    assertEquals(503, health(port), "health while the callback is held");
    assertEquals(503, ping(port, TOKEN), "a new authenticated call while the callback is held");
    assertEquals(401, ping(port, "wrong"), "a wrong credential while the callback is held");
  }

  /** Waits up to 30 s for a standard-error line matching {@code wanted}. */
  private static void awaitError(ChildJvm child, Predicate<String> wanted) throws InterruptedException {
    long until = System.nanoTime() + TimeUnit.SECONDS.toNanos(WAIT);
    while (child.err.stream().noneMatch(wanted) && System.nanoTime() < until) {
      Thread.sleep(5);
    }
    assertTrue(child.err.stream().anyMatch(wanted), "not logged: out=" + child.out + " err=" + child.err);
  }

  private static boolean mainFailed(ChildJvm child) {
    return child.err.stream().anyMatch(l -> l.startsWith("caravan-rpc: main failed: "));
  }

  // ----- the drains come before the application learns of the stop -----

  @Test
  void aHeldStopCallbackKeepsNoServerOpen() throws Exception {
    for (String signal : List.of("TERM", "INT")) {
      int port = freePort();
      try (ChildJvm child = ready(port, "callback")) {
        assertEquals(200, ping(port, TOKEN));
        CompletableFuture<HttpResponse<String>> held = admitted(child, port);
        child.signal(signal);
        child.await("callback stopping=true"::equals, WAIT);
        refusesNewCalls(port);
        assertEquals(1, Collections.frequency(child.out, "executed"), "the provider ran a call made after the stop: " + child.out);
        child.send("release-callback");
        child.await("callback-done"::equals, WAIT);
        child.send("release-held");
        whole(held);
        assertEquals(0, child.exit(WAIT), child.out + " " + child.err);
        noRefusalLine(child);
      }
    }
  }

  @Test
  void aHeldStopCallbackKeepsNeitherOfTwoServersOpen() throws Exception {
    int port = freePort();
    int beside = freePort();
    try (ChildJvm child = ready(port, "callback", "beside=" + beside)) {
      assertEquals(200, ping(port, TOKEN));
      assertEquals(200, ping(beside, TOKEN));
      CompletableFuture<HttpResponse<String>> first = admitted(child, port);
      CompletableFuture<HttpResponse<String>> second = admitted(child, beside);
      child.signal("TERM");
      child.await("callback stopping=true"::equals, WAIT);
      refusesNewCalls(port);
      refusesNewCalls(beside);
      assertEquals(2, Collections.frequency(child.out, "executed"), child.out.toString());
      child.send("release-callback");
      child.send("release-held");
      whole(first);
      whole(second);
      assertEquals(0, child.exit(WAIT), child.out + " " + child.err);
    }
  }

  @Test
  void aSecondSignalEndsTheProcessWhileACallbackIsHeld() throws Exception {
    for (Map.Entry<String, Integer> second : Map.of("TERM", 143, "INT", 130).entrySet()) {
      try (ChildJvm child = ready(freePort(), "callback")) {
        child.signal("TERM");
        child.await("callback stopping=true"::equals, WAIT);
        long sent = System.nanoTime();
        child.signal(second.getKey());
        int status = child.exit(WAIT);
        long ms = TimeUnit.NANOSECONDS.toMillis(System.nanoTime() - sent);
        System.out.println("SECOND-IN-CALLBACK " + second.getKey() + " exit " + status + " after " + ms + " ms (bound 5000 ms)");
        assertEquals(second.getValue(), status);
        assertTrue(ms < 5000, "the second signal took " + ms + " ms");
      }
    }
  }

  @Test
  void anInterruptedMainFindsTheStopBegunHoweverSlowTheInterruptIs() throws Exception {
    try (ChildJvm child = ready(freePort(), "slow-interrupt", "interrupted=rethrow")) {
      child.signal("TERM");
      assertEquals("interrupted stopping=true", child.await(l -> l.startsWith("interrupted "), WAIT));
      assertEquals(0, child.exit(WAIT), child.out + " " + child.err);
      assertFalse(mainFailed(child), child.err.toString());
    }
  }

  // ----- a before-ready hook that does not return -----

  @Test
  void theEndOfMainIsNotHeldUpByTheHook() throws Exception {
    for (Map.Entry<String, Integer> end : Map.of("main-return", 0, "main-raise", 1).entrySet()) {
      try (ChildJvm child = start("main+serve:", freePort(), "hook=held")) {
        child.await("bound"::equals, WAIT);
        child.await("main-ready"::equals, WAIT);
        long sent = System.nanoTime();
        child.send(end.getKey());
        int status = child.exit(10);
        long ms = TimeUnit.NANOSECONDS.toMillis(System.nanoTime() - sent);
        System.out.println("HOOK-HELD " + end.getKey() + " exit " + status + " after " + ms + " ms (bound 10000 ms)");
        assertEquals(end.getValue(), status, child.out + " " + child.err);
        assertEquals(end.getValue() == 1, mainFailed(child), child.err.toString());
      }
    }
  }

  @Test
  void aSignalWhileTheHookIsHeldExitsZero() throws Exception {
    for (String role : List.of("serve:", "main+serve:")) {
      try (ChildJvm child = start(role, freePort(), "hook=held")) {
        child.await("bound"::equals, WAIT);
        if (role.equals("main+serve:")) {
          child.await("main-ready"::equals, WAIT);
        }
        long sent = System.nanoTime();
        child.signal("TERM");
        int status = child.exit(10);
        long ms = TimeUnit.NANOSECONDS.toMillis(System.nanoTime() - sent);
        System.out.println("HOOK-HELD " + role + " TERM exit " + status + " after " + ms + " ms (bound 10000 ms)");
        assertEquals(0, status, child.out + " " + child.err);
      }
    }
  }

  // ----- a stop or a failed start-up: the first stands -----

  @Test
  void aStartUpThatFailedFirstIsWhatRunThrows() throws Exception {
    // main is still cleaning up when the hook has failed; the application then chooses its own exit, or none.
    for (Map.Entry<String, Integer> end : Map.of("catch=3", 3, "uncaught", 1).entrySet()) {
      int port = freePort();
      try (ChildJvm child = start("main+serve:", port, "hook=fails", "interrupted=cleanup", end.getKey())) {
        child.await("main-ready"::equals, WAIT);
        child.send("hook-fail");
        assertEquals("interrupted stopping=false", child.await(l -> l.startsWith("interrupted "), WAIT));
        assertEquals(-1, health(port), "the server of the failed start-up is still open");
        child.send("main-return");
        if (end.getValue() == 3) {
          assertEquals("threw the application's start-up failed suppressed=[]", child.await(l -> l.startsWith("threw "), WAIT));
          child.send("app-exit");
        } else {
          awaitError(child, l -> l.contains("the application's start-up failed"));
        }
        assertEquals(end.getValue(), child.exit(WAIT), child.out + " " + child.err);
      }
    }
  }

  @Test
  void runDoesNotGoOnBeforeItsInterruptIsDelivered() throws Exception {
    try (ChildJvm child = start("main+serve:", freePort(), "hook=fails", "held-interrupt", "catch=3")) {
      child.await("main-ready"::equals, WAIT);
      child.send("hook-fail");
      child.await("interrupt-asked"::equals, WAIT);
      // main ends by itself with the interrupt on its way.
      child.send("main-return");
      child.await("main-returning"::equals, WAIT);
      Thread.sleep(300);
      assertTrue(child.out.stream().noneMatch(l -> l.startsWith("threw ")), "run went on with an interrupt still to come: " + child.out);
      child.send("release-interrupt");
      child.await(l -> l.startsWith("threw "), WAIT);
      child.send("app-exit");
      assertEquals(3, child.exit(WAIT), "the caller of run was left interrupted: " + child.out);
    }
  }

  @Test
  void aSignalAfterAFailedStartUpIsNoStopOfTheSdks() throws Exception {
    try (ChildJvm child = start("main+serve:", freePort(), "hook=fails", "interrupted=cleanup")) {
      child.await("main-ready"::equals, WAIT);
      child.send("hook-fail");
      child.await(l -> l.startsWith("interrupted "), WAIT);
      child.signal("TERM");
      assertEquals(143, child.exit(WAIT), "the JVM's default for TERM: " + child.out + " " + child.err);
    }
  }

  @Test
  void anotherServerOutlivesAFailedStartUp() throws Exception {
    int beside = freePort();
    try (ChildJvm child = start("main+serve:", freePort(), "hook=fails", "interrupted=cleanup", "beside=" + beside)) {
      child.await("main-ready"::equals, WAIT);
      child.send("hook-fail");
      child.await(l -> l.startsWith("interrupted "), WAIT);
      assertEquals(200, health(beside));
      assertEquals(200, ping(beside, TOKEN));
      CompletableFuture<HttpResponse<String>> held = admitted(child, beside);
      child.signal("TERM");
      assertEquals(503, poll(() -> health(beside), 503), "the other server still owns the signals");
      child.send("release-held");
      whole(held);
      assertEquals(0, child.exit(WAIT), child.out + " " + child.err);
    }
  }

  @Test
  void aHookThatFailsAfterTheStopBeganIsLoggedAndChangesNothing() throws Exception {
    Predicate<String> logged = l -> l.startsWith("caravan-rpc: the before-ready hook failed after its server had begun to stop: ");
    // Beside main: a callback holds the stop while the hook fails.
    try (ChildJvm child = start("main+serve:", freePort(), "hook=fails", "callback", "catch=3")) {
      child.await("bound"::equals, WAIT);
      child.await("main-ready"::equals, WAIT);
      child.signal("TERM");
      child.await("callback stopping=true"::equals, WAIT);
      child.send("hook-fail");
      awaitError(child, logged);
      child.send("release-callback");
      assertEquals(0, child.exit(WAIT), child.out + " " + child.err);
      assertTrue(child.out.stream().noneMatch(l -> l.startsWith("threw ")), child.out.toString());
    }
    // On the caller's own thread, under the role and in code: part of a request holds the drain for its last second.
    for (String how : List.of("serve:", "in-code")) {
      int port = freePort();
      try (ChildJvm child = how.equals("serve:") ? start("serve:", port, "hook=fails-draining", "catch=3")
          : ChildJvm.start(List.of(), StopMain.class, List.of("in-code=" + port, "hook=fails-draining", "catch=3"), Map.of())) {
        child.await("bound"::equals, WAIT);
        try (Socket part = new Socket("127.0.0.1", port)) {
          part.getOutputStream().write("GET /_caravan/health HTTP/1.1\r\nHost: a\r\n".getBytes(StandardCharsets.US_ASCII));
          part.getOutputStream().flush();
          // A whole answer on a later connection: the part above has been accepted before it.
          assertEquals(503, health(port));
          child.signal("TERM");
          awaitError(child, logged);
          child.send("app-exit");
          assertEquals(0, child.exit(WAIT), how + " " + child.out + " " + child.err);
        }
        assertTrue(child.out.stream().noneMatch(l -> l.startsWith("threw ")), child.out.toString());
      }
    }
  }

  // ----- how main ends after a signal -----

  @Test
  void aMainThatIsWaitedForAndFailsMakesTheStatusOne() throws Exception {
    try (ChildJvm child = ready(freePort(), "asks", "interrupted=fail")) {
      child.signal("TERM");
      assertEquals(1, child.exit(WAIT), child.out + " " + child.err);
      assertTrue(child.err.stream().anyMatch("caravan-rpc: main failed: java.lang.IllegalStateException: clean-up failed"::equals), child.err.toString());
      assertTrue(child.err.stream().anyMatch(l -> l.contains("StopMain.interrupted")), "no trace: " + child.err);
    }
  }

  @Test
  void aMainThatEndsByItsInterruptionHasNotFailed() throws Exception {
    for (String how : List.of("rethrow", "wrap", "rpc")) {
      try (ChildJvm child = ready(freePort(), "asks", "interrupted=" + how)) {
        child.signal("TERM");
        child.await("interrupted stopping=true"::equals, WAIT);
        assertEquals(0, child.exit(WAIT), how + " " + child.out + " " + child.err);
        assertFalse(mainFailed(child), how + " was logged: " + child.err);
      }
    }
  }

  @Test
  void aMainThatIsNotWaitedForAndFailsIsLoggedOnly() throws Exception {
    try (ChildJvm child = ready(freePort(), "callback", "interrupted=fail-after-stop")) {
      child.signal("TERM");
      child.await("callback stopping=true"::equals, WAIT);
      child.send("main-fail");
      awaitError(child, "caravan-rpc: main failed: java.lang.IllegalStateException: clean-up failed"::equals);
      child.send("release-callback");
      assertEquals(0, child.exit(WAIT), child.out + " " + child.err);
    }
  }

  @Test
  void aCleanUpThatFailsAsTheInterruptionPassesIsAFailureOfMain() throws Exception {
    // Waited for: logged, with the status 1.
    try (ChildJvm child = ready(freePort(), "asks", "interrupted=suppressed")) {
      child.signal("TERM");
      assertEquals(1, child.exit(WAIT), child.out + " " + child.err);
      assertTrue(mainFailed(child), child.err.toString());
      assertTrue(child.err.stream().anyMatch(l -> l.contains("Suppressed: java.io.IOException: the ledger was not written")), child.err.toString());
    }
    // Not waited for: logged only, here because a callback holds the stop meanwhile.
    try (ChildJvm child = ready(freePort(), "callback", "interrupted=suppressed-after-stop")) {
      child.signal("TERM");
      child.await("callback stopping=true"::equals, WAIT);
      child.send("main-fail");
      awaitError(child, l -> l.contains("Suppressed: java.io.IOException: the ledger was not written"));
      child.send("release-callback");
      assertEquals(0, child.exit(WAIT), child.out + " " + child.err);
      assertTrue(mainFailed(child), child.err.toString());
    }
  }

  @Test
  void aCallbackRegisteredAfterTheDecisionRunsInlineAndChangesNothing() throws Exception {
    int port = freePort();
    try (ChildJvm child = ready(port, "callback", "interrupted=late-ask")) {
      CompletableFuture<HttpResponse<String>> held = admitted(child, port);
      child.signal("TERM");
      child.await("callback stopping=true"::equals, WAIT);
      child.send("release-callback");
      child.await("callback-done"::equals, WAIT);
      child.send("ask");
      child.await("asked"::equals, WAIT);
      assertTrue(child.out.indexOf("late-callback inline=true") >= 0 && child.out.indexOf("late-callback inline=true") < child.out.indexOf("asked"), child.out.toString());
      child.send("release-held");
      whole(held);
      // main never returns: the process ends without it.
      assertEquals(0, child.exit(WAIT), "main was waited for: " + child.out);
    }
  }
}
