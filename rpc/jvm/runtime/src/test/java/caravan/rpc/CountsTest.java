package caravan.rpc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.junit.jupiter.api.Assertions.fail;

import java.io.BufferedReader;
import java.io.InputStreamReader;
import java.nio.charset.StandardCharsets;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.concurrent.TimeUnit;
import org.junit.jupiter.api.Test;

/**
 * The end-to-end counts through the public API ({@link CountsMain}), each JVM state in a JVM of its
 * own: a clean one, and one started with the JDK's retry properties whose JDK clients have sent a
 * {@code POST} first. The JDK is whichever runs the build.
 */
class CountsTest {
  private static List<String> run(String state) throws Exception {
    List<String> command = new ArrayList<>();
    command.add(Path.of(System.getProperty("java.home"), "bin", "java").toString());
    if (state.equals("hostile")) {
      command.addAll(CountsMain.OPTIONS);
    }
    command.add("-cp");
    command.add(System.getProperty("java.class.path"));
    command.add(CountsMain.class.getName());
    command.add(state);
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
    if (!child.waitFor(5, TimeUnit.MINUTES)) {
      child.destroyForcibly();
      fail("the " + state + " JVM did not finish");
    }
    reader.join(10_000);
    assertTrue(lines.stream().anyMatch(l -> l.startsWith("STATE " + state)), "no state line: " + lines);
    assertTrue(lines.stream().anyMatch(l -> l.startsWith("SUMMARY state=" + state) && l.endsWith(" scenarios=11 failed=0")), "counts failed: " + lines);
    assertEquals(0, child.exitValue());
    return lines;
  }

  @Test
  void inACleanJvm() throws Exception {
    assertEquals(11, run("clean").stream().filter(l -> l.startsWith("COUNT state=clean") && l.contains(" PASS")).count());
  }

  @Test
  void inAJvmStartedWithTheRetryPropertiesAndWarmedClients() throws Exception {
    assertEquals(11, run("hostile").stream().filter(l -> l.startsWith("COUNT state=hostile") && l.contains(" PASS")).count());
  }
}
