package caravan.rpc.generator;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertTrue;

import caravan.rpc.description.ReadDescription;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.stream.Stream;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * Every description among the fixtures (the experiments' versions included) and the consumers'
 * Billing, generated in both bindings, compiled at {@code --release 17} with every lint warning an
 * error, then loaded: class initialization checks the embedded description against the marker,
 * and each handle {@code WAGON} is read. Compiling alone does not show a file that fails to load.
 */
class FixturesLoadTest {
  @TempDir
  Path work;

  @Test
  void everyFixtureLoadsInBothBindings() throws IOException {
    List<Path> descriptions = new ArrayList<>(List.of(Files2.BILLING));
    try (Stream<Path> files = Files.walk(Files2.FIXTURES)) {
      files.filter(p -> p.toString().endsWith(".interface.json") && !p.getFileName().toString().equals("duplicate-name.interface.json")).sorted()
          .forEach(descriptions::add);
    }
    Map<String, String> sources = new LinkedHashMap<>();
    List<String> expected = new ArrayList<>();
    int i = 0;
    for (Path description : descriptions) {
      byte[] bytes = Files2.bytes(description);
      ReadDescription read = Files2.read(bytes);
      String self = read.description().name();
      for (boolean caller : new boolean[] {false, true}) {
        String pkg = (caller ? "c" : "p") + i;
        sources.put(pkg + "/" + self + ".java", JavaFile.write(read, bytes, new JavaFile.Options(pkg, caller, description.getFileName().toString())));
        expected.add((caller ? "Caller[" : "Wagon[") + read.identity() + "]");
      }
      i++;
    }
    Javac.Result result = Javac.compile(Files.createTempDirectory(work, "javac"), sources);
    assertTrue(result.success(), result.diagnostics());
    assertEquals("", result.diagnostics(), "warnings");
    assertEquals(expected, result.handles());
    System.out.println("fixtures load: " + descriptions.size() + " descriptions, " + result.handles().size() + " handles read");
  }
}
