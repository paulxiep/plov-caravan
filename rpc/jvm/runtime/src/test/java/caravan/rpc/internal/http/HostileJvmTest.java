package caravan.rpc.internal.http;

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

/** Every transport scenario again, in a child JVM made hostile first ({@link ScenarioMain}). */
class HostileJvmTest {
  @Test
  void everyScenarioPassesInAJvmStartedWithTheRetryPropertiesAndWarmedClients() throws Exception {
    List<String> command = new ArrayList<>();
    command.add(Path.of(System.getProperty("java.home"), "bin", "java").toString());
    command.addAll(ScenarioMain.OPTIONS);
    command.add("-cp");
    command.add(System.getProperty("java.class.path"));
    command.add(ScenarioMain.class.getName());
    command.add("hostile");
    Process child = new ProcessBuilder(command).redirectErrorStream(true).start();
    List<String> lines = new CopyOnWriteArrayList<>();
    Thread reader =
        new Thread(
            () -> {
              try (BufferedReader in = new BufferedReader(new InputStreamReader(child.getInputStream(), StandardCharsets.UTF_8))) {
                String l;
                while ((l = in.readLine()) != null) {
                  lines.add(l);
                  System.out.println(l);
                }
              } catch (java.io.IOException e) {
                lines.add("reader failed: " + e);
              }
            },
            "hostile-jvm-output");
    reader.start();
    if (!child.waitFor(10, TimeUnit.MINUTES)) {
      child.destroyForcibly();
      fail("the hostile JVM did not finish within 10 minutes");
    }
    reader.join(10_000);
    assertTrue(lines.stream().anyMatch(l -> l.startsWith("STATE hostile ")), "no state line: " + lines);
    List<String> missing = new ArrayList<>();
    for (Scenarios.Scenario s : Scenarios.all()) {
      String pass = " " + s.name() + " PASS ";
      if (lines.stream().noneMatch(l -> l.startsWith("RESULT state=hostile ") && l.contains(pass))) {
        missing.add(s.name());
      }
    }
    assertTrue(missing.isEmpty(), "not passed in the hostile JVM: " + missing);
    assertEquals(0, child.exitValue(), "the hostile JVM's exit status");
  }
}
