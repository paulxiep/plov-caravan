package caravan.rpc;

import static caravan.rpc.ChildServer.freePort;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.io.IOException;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;

/**
 * A run that serves, begun inside another or while the process stops ({@code wire/startup-v2.md}
 * §9), under the real launcher with real signals ({@link ReentryMain}): it is refused before it binds
 * anything, the caller can catch that, and what was running goes on to its own end.
 */
class ReentryProcessTest {
  private static final int WAIT = 30;

  private static ChildJvm start(String... words) throws IOException {
    return ChildJvm.start(List.of(), ReentryMain.class, List.of(words), Map.of());
  }

  /** Both roles are refused inside, with nothing bound, and what is allowed inside works. */
  private static void refusedInside(ChildJvm child) throws Exception {
    for (String role : List.of("serve:", "main+serve:")) {
      String line = child.await(l -> l.startsWith(role + " "), WAIT);
      assertTrue(line.startsWith(role + " refused port-free=true caravan-rpc: run was called under a role that serves, inside another run that serves"), line);
      assertTrue(line.endsWith("Start the second run on a thread of its own"), line);
    }
    child.await("no role returned"::equals, WAIT);
    child.await("in code 200"::equals, WAIT);
    child.await("mounted"::equals, WAIT);
    assertFalse(child.out.contains("inner main ran"), child.out.toString());
  }

  /** A main that asked to be waited for, with a refused run behind it, ends in each way as any other does. */
  private static void endsAsAnyOther(String place) throws Exception {
    for (Map.Entry<String, Integer> end : Map.of("return", 0, "throw", 1, "TERM", 0).entrySet()) {
      int port = freePort();
      try (ChildJvm child = start(place, Integer.toString(port))) {
        refusedInside(child);
        child.await("main goes on"::equals, WAIT);
        assertEquals(200, ChildServer.poll(() -> ChildServer.health(port), 200), "the outer server: " + child.out + " " + child.err);
        if (end.getKey().equals("TERM")) {
          child.signal("TERM");
        } else {
          child.send(end.getKey());
        }
        assertEquals(end.getValue(), child.exit(WAIT), place + " " + end + " " + child.out + " " + child.err);
        assertTrue(child.out.contains("cleaned up stopping=" + end.getKey().equals("TERM")), place + " " + end + " " + child.out);
        assertEquals(end.getValue() == 0, child.err.isEmpty(), place + " " + end + " " + child.err);
      }
    }
  }

  @Test
  void aRunInsideMainIsRefusedAndMainGoesOn() throws Exception {
    endsAsAnyOther("main");
  }

  @Test
  void aRunInsideTheHookBesideMainIsRefusedAndBothGoOn() throws Exception {
    endsAsAnyOther("main-hook");
  }

  @Test
  void aRunInsideTheHookOfTheOnlyServerIsRefusedAndItServes() throws Exception {
    int port = freePort();
    try (ChildJvm child = start("serve-hook", Integer.toString(port))) {
      refusedInside(child);
      child.await("hook goes on"::equals, WAIT);
      assertEquals(200, ChildServer.poll(() -> ChildServer.health(port), 200), child.out + " " + child.err);
      child.signal("TERM");
      assertEquals(0, child.exit(WAIT), child.out + " " + child.err);
      assertTrue(child.err.isEmpty(), child.err.toString());
    }
  }

  @Test
  void nothingThatTakesTheSignalsStartsWhileTheProcessStops() throws Exception {
    try (ChildJvm child = start("stopping", Integer.toString(freePort()))) {
      child.await("main goes on"::equals, WAIT);
      child.signal("TERM");
      child.await("last callback"::equals, WAIT);
      child.await("late callbacks over"::equals, WAIT);
      assertEquals(0, child.exit(WAIT), child.out + " " + child.err);
      assertFalse(child.out.stream().anyMatch(l -> l.endsWith(" started") || l.endsWith(" returned")), child.out.toString());
      String logged = "caravan-rpc: a stop callback failed: java.lang.IllegalStateException: caravan-rpc: ";
      // Three callbacks of the stop, and serve from the late one; the late runs are inside main as well.
      assertEquals(4, child.err.stream().filter((logged + "the process is stopping, and starts no server any more")::equals).count(), child.err.toString());
      assertEquals(2, child.err.stream().filter(l -> l.startsWith(logged + "run was called under a role that serves, inside another")).count(), child.err.toString());
      assertEquals(6, child.err.stream().filter(l -> l.startsWith("caravan-rpc: ")).count(), child.err.toString());
      assertTrue(child.out.contains("shutdown hook threw caravan-rpc: the process is stopping, and starts no server any more"), child.out.toString());
    }
  }

  @Test
  void aStartWhoseSettingsAreRefusedEndsNeitherTheRunItIsInNorAStop() throws Exception {
    try (ChildJvm child = start("settings", Integer.toString(freePort()))) {
      child.await("main goes on"::equals, WAIT);
      child.signal("TERM");
      assertEquals(0, child.exit(WAIT), child.out + " " + child.err);
      String inside = child.out.stream().filter(l -> l.startsWith("main threw ")).findFirst().orElse("");
      assertTrue(inside.startsWith("main threw caravan-rpc: run was called under a role that serves, inside another"), child.out.toString());
      for (String where : List.of("callback", "shutdown hook")) {
        assertTrue(child.out.contains(where + " threw caravan-rpc: the process is stopping, and starts no server any more"), child.out.toString());
      }
      assertTrue(child.out.contains("cleaned up stopping=true"), "the main waited for was cut off: " + child.out);
      assertTrue(child.err.isEmpty(), child.err.toString());
    }
  }
}
