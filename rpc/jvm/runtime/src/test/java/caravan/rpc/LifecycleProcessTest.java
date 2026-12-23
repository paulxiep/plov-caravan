package caravan.rpc;

import static caravan.rpc.ChildServer.HTTP;
import static caravan.rpc.ChildServer.TOKEN;
import static caravan.rpc.ChildServer.call;
import static caravan.rpc.ChildServer.freePort;
import static caravan.rpc.ChildServer.health;
import static caravan.rpc.ChildServer.held;
import static caravan.rpc.ChildServer.noRefusalLine;
import static caravan.rpc.ChildServer.ping;
import static caravan.rpc.ChildServer.poll;
import static caravan.rpc.ChildServer.port;
import static caravan.rpc.ChildServer.ready;
import static caravan.rpc.ChildServer.serving;
import static caravan.rpc.ChildServer.settings;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

import caravan.rpc.internal.process.RestoreMain;
import caravan.rpc.internal.process.StandbyMain;
import java.io.IOException;
import java.net.InetSocketAddress;
import java.net.ServerSocket;
import java.net.Socket;
import java.net.http.HttpResponse;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.TimeUnit;
import org.junit.jupiter.api.Test;

/**
 * The process lifecycle under the real launcher: each case starts {@code java} directly, as a child
 * with only the settings it gives (and {@code PATH}), running {@link LifecycleMain}, and sends real
 * signals with {@code kill} ({@code wire/startup-v2.md} §9). The JDK is whichever runs the build.
 * Every bound a case holds is printed with what was measured.
 */
class LifecycleProcessTest {
  private static ChildJvm start(Map<String, String> env, String... args) throws IOException {
    return start(List.of(), env, args);
  }

  private static ChildJvm start(List<String> options, Map<String, String> env, String... args) throws IOException {
    return ChildJvm.start(options, LifecycleMain.class, List.of(args), env);
  }

  // ----- standalone serving, signals and exits -----

  @Test
  void listeningComesAfterTheBindAndBeforeReady() throws Exception {
    int wanted = freePort();
    try (ChildJvm child = start(serving("serve:", wanted), "run")) {
      int port = port(child);
      assertEquals(wanted, port);
      // Bound and answering, but starting until the hook returns.
      assertEquals(503, health(port));
      assertEquals(503, ping(port, TOKEN));
      assertEquals(401, ping(port, "wrong"));
      child.send("release-ready");
      assertEquals(200, poll(() -> health(port), 200));
      assertEquals(200, ping(port, TOKEN));
      child.signal("TERM");
      assertEquals(0, child.exit(30));
      noRefusalLine(child);
      assertFalse(child.out.stream().anyMatch(l -> l.contains("main-entered")), "serve: never runs main");
    }
  }

  @Test
  void eachStopSignalAloneDrainsAndExitsZero() throws Exception {
    for (String signal : List.of("TERM", "INT")) {
      try (ChildJvm child = start(serving("serve:", freePort()), "run")) {
        ready(child);
        long sent = System.nanoTime();
        child.signal(signal);
        int status = child.exit(30);
        long ms = TimeUnit.NANOSECONDS.toMillis(System.nanoTime() - sent);
        System.out.println("IDLE-" + signal + " exit " + status + " after " + ms + " ms (bound 10000 ms)");
        assertEquals(0, status, child.err.toString());
        assertTrue(ms < 10_000, "idle drain took " + ms + " ms");
      }
    }
  }

  @Test
  void aDrainAnswersAuthenticatedCallsWith503AndFinishesHeldWork() throws Exception {
    try (ChildJvm child = start(serving("serve:", freePort()), "run")) {
      int port = ready(child);
      CompletableFuture<HttpResponse<String>> held = held(port);
      child.await(l -> l.contains("\"call-entered\""), 30);
      child.signal("TERM");
      assertEquals(503, poll(() -> health(port), 503));
      assertEquals(503, poll(() -> ping(port, TOKEN), 503), "an authenticated call during the drain");
      assertEquals(401, ping(port, "wrong"), "authentication comes first during the drain");
      assertTrue(child.process.isAlive(), "the drain waits for the held call");
      child.send("release-held");
      HttpResponse<String> answer = held.get(30, TimeUnit.SECONDS);
      assertEquals(200, answer.statusCode());
      assertEquals("{\"ok\":true,\"result\":\"held\"}", answer.body());
      assertEquals(0, child.exit(30));
    }
  }

  @Test
  void aSecondStopSignalEndsTheProcessAtOnceWith128PlusItsNumber() throws Exception {
    String[][] pairs = {{"TERM", "TERM", "143"}, {"TERM", "INT", "130"}, {"INT", "TERM", "143"}, {"INT", "INT", "130"}};
    for (String[] pair : pairs) {
      try (ChildJvm child = start(serving("serve:", freePort()), "run")) {
        int port = ready(child);
        CompletableFuture<HttpResponse<String>> held = held(port);
        child.await(l -> l.contains("\"call-entered\""), 30);
        child.signal(pair[0]);
        assertEquals(503, poll(() -> health(port), 503));
        long sent = System.nanoTime();
        child.signal(pair[1]);
        int status = child.exit(30);
        long ms = TimeUnit.NANOSECONDS.toMillis(System.nanoTime() - sent);
        System.out.println("SECOND-SIGNAL " + pair[0] + " " + pair[1] + " exit " + status + " after " + ms + " ms (bound 5000 ms)");
        assertEquals(Integer.parseInt(pair[2]), status);
        assertTrue(ms < 5000, "the second signal took " + ms + " ms");
        held.handle((r, e) -> null).get(30, TimeUnit.SECONDS);
      }
    }
  }

  @Test
  void theRealListenerExitsInsideTwentySecondsWithASilentConnectionOpen() throws Exception {
    try (ChildJvm child = start(serving("serve:", freePort()), "run")) {
      int port = ready(child);
      try (Socket silent = new Socket("127.0.0.1", port)) {
        // It sends nothing; the listener's head limit is its default, 60 s.
        assertTrue(silent.isConnected());
        Thread.sleep(200);
        long sent = System.nanoTime();
        child.signal("TERM");
        int status = child.exit(30);
        long ms = TimeUnit.NANOSECONDS.toMillis(System.nanoTime() - sent);
        System.out.println("SILENT-CONNECTION exit " + status + " after " + ms + " ms (bound 20000 ms)");
        assertEquals(0, status);
        assertTrue(ms < 20_000, "took " + ms + " ms");
      }
    }
  }

  @Test
  void servingInCodeKeepsTheProcessUpAndOwnsTheSignals() throws Exception {
    try (ChildJvm child = start(settings("CARAVAN_RPC_TOKEN_CONFORMANCE", TOKEN, "PORT", Integer.toString(freePort())), "serve")) {
      int port = ready(child);
      Thread.sleep(500);
      assertTrue(child.process.isAlive(), "the host's main returned and the server went with it");
      assertEquals(200, ping(port, TOKEN));
      CompletableFuture<HttpResponse<String>> held = held(port);
      child.await(l -> l.contains("\"call-entered\""), 30);
      child.signal("INT");
      assertEquals(503, poll(() -> ping(port, TOKEN), 503));
      child.send("release-held");
      assertEquals(200, held.get(30, TimeUnit.SECONDS).statusCode());
      assertEquals(0, child.exit(30));
    }
  }

  // ----- main under main+serve: -----

  private static ChildJvm mainServe(String... extra) throws Exception {
    List<String> args = new ArrayList<>(List.of("run"));
    args.addAll(List.of(extra));
    ChildJvm child = start(serving("main+serve:", freePort()), args.toArray(new String[0]));
    String called = child.await(l -> l.contains("\"main-called\""), 30);
    assertEquals("{\"event\":\"main-called\",\"mode\":\"local\",\"result\":\"pong\"}", called);
    ready(child);
    return child;
  }

  @Test
  void mainReturningDrainsAndExitsZero() throws Exception {
    try (ChildJvm child = mainServe()) {
      child.send("main-return");
      assertEquals(0, child.exit(30));
      noRefusalLine(child);
    }
  }

  @Test
  void mainFailingDrainsAndExitsOne() throws Exception {
    try (ChildJvm child = mainServe()) {
      child.send("main-raise");
      assertEquals(1, child.exit(30));
      assertTrue(child.err.stream().anyMatch(l -> l.contains("main raised as the driver asked")), child.err.toString());
      noRefusalLine(child);
    }
  }

  @Test
  void theApplicationsOwnExitOneStaysOne() throws Exception {
    try (ChildJvm child = mainServe()) {
      child.send("main-exit1");
      assertEquals(1, child.exit(30));
    }
  }

  @Test
  void theFirstSignalInterruptsMain() throws Exception {
    try (ChildJvm child = mainServe()) {
      child.signal("TERM");
      assertEquals("{\"event\":\"main-interrupted\",\"stopping\":true}", child.await(l -> l.contains("main-interrupted"), 30));
      assertEquals(0, child.exit(30));
    }
  }

  @Test
  void aMainThatAskedIsWaitedFor() throws Exception {
    try (ChildJvm child = mainServe()) {
      child.send("main-wait");
      child.await(l -> l.contains("main-waited-for"), 30);
      child.signal("TERM");
      child.await(l -> l.contains("main-interrupted"), 30);
      Thread.sleep(1000);
      assertTrue(child.process.isAlive(), "the process did not wait for main");
      child.send("main-return");
      assertEquals(0, child.exit(30));
    }
    try (ChildJvm child = mainServe()) {
      child.send("main-wait");
      child.await(l -> l.contains("main-waited-for"), 30);
      child.signal("TERM");
      child.await(l -> l.contains("main-interrupted"), 30);
      child.signal("INT");
      assertEquals(130, child.exit(30), "a second signal while main is waited for");
    }
  }

  @Test
  void theApplicationsShutdownHooksRunAndASecondSignalCutsThem() throws Exception {
    try (ChildJvm child = start(serving("serve:", freePort()), "run", "--hook-sleep")) {
      ready(child);
      child.signal("TERM");
      child.await(l -> l.equals("{\"event\":\"hook\"}"), 30);
      long seen = System.nanoTime();
      int status = child.exit(30);
      long ms = TimeUnit.NANOSECONDS.toMillis(System.nanoTime() - seen);
      System.out.println("HOOK exit " + status + " " + ms + " ms after the hook began (the hook sleeps 3000 ms; bound at least 2000 ms)");
      assertEquals(0, status);
      assertTrue(ms >= 2000, "the hook was cut short: " + ms + " ms");
    }
    try (ChildJvm child = start(serving("serve:", freePort()), "run", "--hook-sleep")) {
      ready(child);
      child.signal("TERM");
      child.await(l -> l.equals("{\"event\":\"hook\"}"), 30);
      long sent = System.nanoTime();
      child.signal("TERM");
      int status = child.exit(30);
      long ms = TimeUnit.NANOSECONDS.toMillis(System.nanoTime() - sent);
      System.out.println("HOOK-SECOND exit " + status + " after " + ms + " ms (bound 2000 ms)");
      assertEquals(143, status);
      assertTrue(ms < 2000, "the second signal waited for the hook: " + ms + " ms");
    }
  }

  // ----- refusals -----

  private static void refusedWithOneLine(ChildJvm child, String line) throws InterruptedException {
    assertEquals(2, child.exit(30), child.out + " " + child.err);
    assertEquals(List.of(line), child.err.stream().filter(l -> !l.isEmpty()).collect(java.util.stream.Collectors.toList()));
    assertTrue(child.out.stream().noneMatch(l -> l.contains("listening")), "bound before the refusal: " + child.out);
  }

  @Test
  void aRefusalIsOneLineAndExitTwoBeforeAnySocket() throws Exception {
    int port = freePort();
    Map<String, String> s = serving("serve:", port);
    s.put("CARAVAN_RPC_ROLE", "serve:Conformance,Missing");
    try (ChildJvm child = start(s, "run")) {
      refusedWithOneLine(child, "caravan-rpc: refused: no-provider: Missing");
    }
    try (ServerSocket probe = new ServerSocket()) {
      probe.bind(new InetSocketAddress("127.0.0.1", port));
    }
  }

  @Test
  void underXrsEveryStandaloneLaunchIsRefusedAsSignalsUnavailable() throws Exception {
    int port = freePort();
    try (ChildJvm child = start(List.of("-Xrs"), serving("serve:", port), "run")) {
      refusedWithOneLine(child, "caravan-rpc: refused: signals-unavailable: Conformance");
    }
    try (ChildJvm child = start(List.of("-Xrs"), serving("main+serve:", port), "run")) {
      refusedWithOneLine(child, "caravan-rpc: refused: signals-unavailable: Conformance");
      assertTrue(child.out.stream().noneMatch(l -> l.contains("main-entered")), "main ran before the refusal");
    }
    try (ChildJvm child = start(List.of("-Xrs"), settings("CARAVAN_RPC_TOKEN_CONFORMANCE", TOKEN, "PORT", Integer.toString(port)), "serve")) {
      refusedWithOneLine(child, "caravan-rpc: refused: signals-unavailable: Conformance");
    }
    // The port was never opened.
    try (ServerSocket probe = new ServerSocket()) {
      probe.bind(new InetSocketAddress("127.0.0.1", port));
    }
  }

  @Test
  void aRuntimeImageWithoutJdkUnsupportedIsRefusedAsSignalsUnavailable() throws Exception {
    Path jlink = Path.of(System.getProperty("java.home"), "bin", "jlink");
    assertTrue(Files.isExecutable(jlink), "this JDK has no jlink: " + jlink);
    Path image = Files.createTempDirectory("image").resolve("jre");
    Process link = new ProcessBuilder(jlink.toString(), "--add-modules", "java.base,java.net.http,jdk.httpserver", "--output", image.toString())
        .redirectErrorStream(true).start();
    String linked = new String(link.getInputStream().readAllBytes(), java.nio.charset.StandardCharsets.UTF_8);
    assertEquals(0, link.waitFor(), "jlink failed: " + linked);
    Process modules = new ProcessBuilder(image.resolve("bin/java").toString(), "--list-modules").redirectErrorStream(true).start();
    String listed = new String(modules.getInputStream().readAllBytes(), java.nio.charset.StandardCharsets.UTF_8);
    modules.waitFor();
    System.out.println("IMAGE modules: " + listed.replace('\n', ' '));
    assertFalse(listed.contains("jdk.unsupported"), listed);
    List<String> command = new ArrayList<>(List.of(image.resolve("bin/java").toString(), "-cp", System.getProperty("java.class.path"), LifecycleMain.class.getName(), "run"));
    try (ChildJvm child = ChildJvm.start(command, serving("serve:", freePort()))) {
      refusedWithOneLine(child, "caravan-rpc: refused: signals-unavailable: Conformance");
    }
  }

  @Test
  void credentialBytesThatAreNotUtf8AreRefusedFromTheRealEnvironment() throws Exception {
    for (String locale : List.of("", "C.UTF-8", "POSIX")) {
      int port = freePort();
      String java = Path.of(System.getProperty("java.home"), "bin", "java").toString();
      // The shell puts the byte 0xFF into the child's environment; Java strings cannot.
      String script = "exec env " + (locale.isEmpty() ? "" : "LC_ALL=" + locale + " ") + "CARAVAN_RPC_TOKEN_CONFORMANCE=\"ab$(printf '\\377')cd\" \"$0\" -cp \"$1\" "
          + LifecycleMain.class.getName() + " run";
      List<String> command = List.of("sh", "-c", script, java, System.getProperty("java.class.path"));
      try (ChildJvm child = ChildJvm.start(command, settings("CARAVAN_RPC_ROLE", "serve:Conformance", "PORT", Integer.toString(port)))) {
        refusedWithOneLine(child, "caravan-rpc: refused: token-invalid: CARAVAN_RPC_TOKEN_CONFORMANCE");
      }
    }
  }

  /** {@code LifecycleMain <mode>} started by a shell that runs {@code before} first, in the shell's place. */
  private static ChildJvm startedBy(String before, Map<String, String> env, String... args) throws IOException {
    List<String> command = new ArrayList<>(List.of("sh", "-c", before + "exec \"$0\" -cp \"$CLASSES\" " + LifecycleMain.class.getName() + " \"$@\"",
        Path.of(System.getProperty("java.home"), "bin", "java").toString()));
    command.addAll(List.of(args));
    Map<String, String> all = new java.util.LinkedHashMap<>(env);
    all.put("CLASSES", System.getProperty("java.class.path"));
    return ChildJvm.start(command, all);
  }

  @Test
  void aLaunchWithTermIgnoredIsRefusedAsSignalsUnavailable() throws Exception {
    int port = freePort();
    try (ChildJvm child = startedBy("trap '' TERM; ", serving("serve:", port), "run")) {
      refusedWithOneLine(child, "caravan-rpc: refused: signals-unavailable: Conformance");
    }
    try (ChildJvm child = startedBy("trap '' TERM; ", serving("main+serve:", port), "run")) {
      refusedWithOneLine(child, "caravan-rpc: refused: signals-unavailable: Conformance");
      assertTrue(child.out.stream().noneMatch(l -> l.contains("main-entered")), "main ran before the refusal");
    }
    // Left to the application, there is nothing to refuse.
    try (ChildJvm child = startedBy("trap '' TERM; ", settings("CARAVAN_RPC_TOKEN_CONFORMANCE", TOKEN, "PORT", Integer.toString(port)), "host")) {
      assertEquals(200, poll(() -> health(port), 200), child.err.toString());
    }
  }

  @Test
  void aBackgroundJobServesAlthoughItsShellIgnoresIntForIt() throws Exception {
    int port = freePort();
    Map<String, String> env = serving("serve:", port);
    env.put("CLASSES", System.getProperty("java.class.path"));
    String script = "\"$0\" -cp \"$CLASSES\" " + LifecycleMain.class.getName() + " run --no-hook & echo pid $!; wait $!; echo status $?";
    try (ChildJvm shell = ChildJvm.start(List.of("sh", "-c", script, Path.of(System.getProperty("java.home"), "bin", "java").toString()), env)) {
      String pid = shell.await(l -> l.startsWith("pid "), 30).substring(4);
      try {
        assertEquals(200, poll(() -> health(port), 200), "not served: " + shell.err);
        kill("INT", pid);
        assertEquals(200, ping(port, TOKEN), "INT, which the launcher keeps from the job, stopped it");
        // The first signal the process gets: were INT counted, this one would halt it with 143.
        kill("TERM", pid);
        assertEquals("status 0", shell.await(l -> l.startsWith("status "), 30));
        noRefusalLine(shell);
      } finally {
        new ProcessBuilder("sh", "-c", "kill -s KILL " + pid + " 2>/dev/null").start().waitFor();
      }
    }
  }

  private static void kill(String signal, String pid) throws Exception {
    assertEquals(0, new ProcessBuilder("sh", "-c", "kill -s " + signal + " " + pid).start().waitFor(), "kill -s " + signal);
  }

  // ----- no handler, and signals left to the application -----

  @Test
  void withNoRoleAndForAMountTheJvmKeepsItsOwnSignalHandling() throws Exception {
    try (ChildJvm child = start(settings("CARAVAN_RPC_TOKEN_CONFORMANCE", TOKEN), "run")) {
      child.await(l -> l.contains("\"main-called\""), 30);
      child.signal("TERM");
      assertEquals(143, child.exit(30), "no role: the JVM's default for TERM");
    }
    try (ChildJvm child = start(settings("CARAVAN_RPC_TOKEN_CONFORMANCE", TOKEN), "mount")) {
      int port = port(child);
      assertEquals(200, poll(() -> health(port), 200));
      assertEquals(200, ping(port, TOKEN));
      child.signal("INT");
      assertEquals(130, child.exit(30), "a mount: the JVM's default for INT");
    }
  }

  @Test
  void signalsLeftToTheApplicationAreNotTouched() throws Exception {
    for (List<String> options : List.of(List.<String>of(), List.of("-Xrs"))) {
      try (ChildJvm child = start(options, settings("CARAVAN_RPC_TOKEN_CONFORMANCE", TOKEN, "PORT", Integer.toString(freePort())), "host")) {
        int port = port(child);
        assertEquals(200, poll(() -> health(port), 200), options + " " + child.err);
        noRefusalLine(child);
        child.send("drain");
        assertEquals("{\"event\":\"drained\",\"closed\":true}", child.await(l -> l.contains("drained"), 30));
        Thread.sleep(300);
        assertTrue(child.process.isAlive(), "the SDK ended the process after a drain from code");
        child.send("exit");
        assertEquals(7, child.exit(30), "the exit is the application's");
      }
    }
    try (ChildJvm child = start(settings("CARAVAN_RPC_TOKEN_CONFORMANCE", TOKEN, "PORT", Integer.toString(freePort())), "host")) {
      int port = port(child);
      assertEquals(200, poll(() -> health(port), 200));
      child.signal("TERM");
      assertEquals(143, child.exit(30), "no SDK handler: the JVM's default for TERM");
    }
  }

  @Test
  void theEarlierHandlersArePutBack() throws Exception {
    try (ChildJvm child = ChildJvm.start(List.of(), RestoreMain.class, List.of(), Map.of())) {
      int status = child.exit(60);
      child.out.forEach(l -> System.out.println("RESTORE " + l));
      assertEquals(0, status, child.out + " " + child.err);
      assertEquals("DONE failed=0", child.out.get(child.out.size() - 1));
    }
  }

  /** Whatever fails while the stop's thread is made, the next server that starts can be stopped. */
  @Test
  void aStartWithoutTheStopsThreadHoldsNothing() throws Exception {
    for (String refusal : List.of("unchecked", "checked")) {
      for (String signal : List.of("TERM", "INT")) {
        int port = freePort();
        try (ChildJvm child = ChildJvm.start(List.of(), StandbyMain.class, List.of(refusal, Integer.toString(port)), Map.of())) {
          assertEquals("serving, stop threads: 1", child.await(l -> l.startsWith("serving"), 60), child.out + " " + child.err);
          for (String way : List.of("serve", "serve:", "main+serve:")) {
            assertTrue(child.out.contains(way + ": threw it, the application's handlers are back: true, stop threads: 0"), refusal + " " + child.out);
          }
          assertEquals(200, health(port));
          child.signal(signal);
          int status = child.exit(30);
          System.out.println("STANDBY " + refusal + ", then served, " + signal + ": exit " + status);
          assertEquals(0, status, child.out + " " + child.err);
          assertTrue(child.err.isEmpty(), child.err.toString());
        }
      }
    }
  }

  @Test
  void aSignalBeforeTheStopsThreadFailedStopsTheProcessAndNothingStartsInIt() throws Exception {
    try (ChildJvm child = ChildJvm.start(List.of(), StandbyMain.class, List.of("signal-first"), Map.of())) {
      int status = child.exit(30);
      System.out.println("STANDBY signal first: exit " + status);
      assertEquals(0, status, child.out + " " + child.err);
      assertEquals(List.of("signalled", "shutdown hook threw caravan-rpc: the process is stopping, and starts no server any more"), child.out, child.err.toString());
    }
  }

  // ----- the stop's one decision -----

  @Test
  void aFailedStartUpIsTheFailureOfRunNeverAStop() throws Exception {
    for (String role : List.of("serve:", "main+serve:")) {
      for (int i = 0; i < 3; i++) {
        try (ChildJvm child = start(serving(role, freePort()), "run", "--no-hook", "--hook-fail", "--catch-exit", "3")) {
          int status = child.exit(30);
          System.out.println("HOOK-FAIL " + role + " caught, run " + i + ": exit " + status);
          assertEquals(3, status, "the application's own exit: " + child.out + " " + child.err);
          assertTrue(child.out.stream().anyMatch(l -> l.contains("run-threw") && l.contains("the application's start-up failed")), child.out.toString());
          noRefusalLine(child);
        }
        try (ChildJvm child = start(serving(role, freePort()), "run", "--no-hook", "--hook-fail")) {
          int status = child.exit(30);
          System.out.println("HOOK-FAIL " + role + " uncaught, run " + i + ": exit " + status);
          assertEquals(1, status, child.out + " " + child.err);
          assertTrue(child.err.stream().anyMatch(l -> l.contains("the application's start-up failed")), child.err.toString());
          noRefusalLine(child);
        }
      }
    }
  }

  @Test
  void aWaitForMainMadeInsideAStopCallbackIsHonoured() throws Exception {
    try (ChildJvm child = mainServe("--on-stop-wait")) {
      long sent = System.nanoTime();
      child.signal("TERM");
      child.await(l -> l.contains("on-stop-ran"), 30);
      int status = child.exit(30);
      long ms = TimeUnit.NANOSECONDS.toMillis(System.nanoTime() - sent);
      System.out.println("ON-STOP exit " + status + " after " + ms + " ms (main works 1500 ms after the interrupt; bound at least 1400 ms)");
      assertEquals(0, status);
      assertTrue(child.out.stream().anyMatch(l -> l.contains("main-finished")), "main was not waited for: " + child.out);
      assertTrue(ms >= 1400, "exited after " + ms + " ms");
    }
  }

  @Test
  void aWaitForMainAfterTheDecisionChangesNothing() throws Exception {
    try (ChildJvm child = mainServe("--late-wait")) {
      child.signal("TERM");
      child.await(l -> l.contains("main-interrupted"), 30);
      int status = child.exit(30);
      System.out.println("LATE-WAIT exit " + status + " out=" + child.out);
      assertEquals(0, status);
      assertFalse(child.out.stream().anyMatch(l -> l.contains("main-finished")), "a call after the decision was honoured: " + child.out);
    }
  }

  @Test
  void underARoleADrainFromCodeEndsTheProcess() throws Exception {
    try (ChildJvm child = start(serving("serve:", freePort()), "run", "--drain-from-code")) {
      port(child);
      child.send("release-ready");
      assertEquals(0, child.exit(30), child.out + " " + child.err);
      assertTrue(child.out.stream().anyMatch(l -> l.contains("draining-from-code")), child.out.toString());
    }
  }

  @Test
  void aReportQueuedBeforeTheStopIsWrittenBeforeTheExit() throws Exception {
    try (ChildJvm child = start(serving("serve:", freePort()), "run", "--slow-err")) {
      int port = ready(child);
      HttpResponse<String> answer = HTTP.send(call(port, "async_echo", "{\"args\":{\"text\":\"report\"}}", TOKEN), HttpResponse.BodyHandlers.ofString());
      assertEquals(200, answer.statusCode());
      assertEquals("{\"ok\":false,\"error\":{\"code\":\"IllegalStateException\",\"message\":\"report me\"}}", answer.body());
      long sent = System.nanoTime();
      child.signal("TERM");
      int status = child.exit(30);
      long ms = TimeUnit.NANOSECONDS.toMillis(System.nanoTime() - sent);
      System.out.println("REPORT-FLUSH exit " + status + " after " + ms + " ms (standard error takes 300 ms a write; the flush waits at most 1000 ms)");
      assertEquals(0, status);
      assertTrue(child.err.stream().anyMatch(l -> l.equals("caravan-rpc: reported: java.lang.IllegalStateException: report me")), "the report was lost: " + child.err);
    }
  }

  @Test
  void theReportsOfAServerInCodeAreWrittenBeforeTheExitToo() throws Exception {
    // The host's main has returned: once the server is closed, only the stop's own thread is left to keep the JVM.
    try (ChildJvm child = start(settings("CARAVAN_RPC_TOKEN_CONFORMANCE", TOKEN, "PORT", Integer.toString(freePort())), "serve", "--slow-err")) {
      int port = ready(child);
      assertEquals(200, HTTP.send(call(port, "async_echo", "{\"args\":{\"text\":\"report\"}}", TOKEN), HttpResponse.BodyHandlers.ofString()).statusCode());
      child.signal("TERM");
      assertEquals(0, child.exit(30), child.err.toString());
      assertTrue(child.err.stream().anyMatch(l -> l.equals("caravan-rpc: reported: java.lang.IllegalStateException: report me")), "the report was lost: " + child.err);
    }
  }
}
