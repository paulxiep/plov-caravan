package caravan.rpc.generator;

import static org.junit.jupiter.api.Assertions.assertEquals;

import java.io.ByteArrayOutputStream;
import java.io.PrintStream;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.List;
import org.junit.jupiter.api.Test;

/**
 * The runtime's tests call generated files that are kept beside them, under {@code
 * runtime/src/test/java/fixtures}: each must be exactly what the generator writes now from its
 * description, so {@code generate --check} passes for every one. The tests run in this module's
 * directory.
 */
class RuntimeFixturesTest {
  private static final String FIXTURES = "../runtime/src/test/java/fixtures/";

  @Test
  void theRuntimesTestBindingsAreWhatTheGeneratorWrites() {
    List<List<String>> commands = List.of(
        List.of("generate", "--check", "--package", "fixtures.conformance", "--output", FIXTURES + "conformance",
            "../../../conformance/testdata/descriptions/conformance-1.2.0.interface.json"),
        List.of("generate", "--check", "--package", "fixtures.comments", "--output", FIXTURES + "comments",
            "../../../conformance/wire/testdata/canonical/accept/comments.interface.json"),
        List.of("generate", "--check", "--package", "fixtures.types", "--output", FIXTURES + "types", "src/test/resources/fixtures/types.interface.json"),
        List.of("generate", "--check", "--caller", "--package", "fixtures.nesting", "--output", FIXTURES + "nesting",
            "../../../conformance/wire/testdata/canonical/accept/nesting-256.interface.json"),
        List.of("generate", "--check", "--caller", "--package", "fixtures.other", "--output", FIXTURES + "other",
            "../../../conformance/testdata/descriptions/conformance-1.2.0.interface.json"),
        List.of("generate", "--check", "--package", "fixtures.maps", "--output", FIXTURES + "maps", "src/test/resources/fixtures/maps.interface.json"),
        List.of("generate", "--check", "--package", "fixtures.sequence.billing", "--output", FIXTURES + "sequence/billing",
            "src/test/resources/fixtures/sequence/billing.interface.json"),
        List.of("generate", "--check", "--caller", "--package", "fixtures.sequence.search", "--output", FIXTURES + "sequence/search",
            "src/test/resources/fixtures/sequence/search.interface.json"),
        List.of("generate", "--check", "--package", "fixtures.sequence.upper", "--output", FIXTURES + "sequence/upper",
            "src/test/resources/fixtures/sequence/http-client-upper.interface.json"),
        List.of("generate", "--check", "--package", "fixtures.sequence.lower", "--output", FIXTURES + "sequence/lower",
            "src/test/resources/fixtures/sequence/http-client.interface.json"));
    List<String> failures = new ArrayList<>();
    for (List<String> command : commands) {
      ByteArrayOutputStream err = new ByteArrayOutputStream();
      int status = Generate.run(command, new PrintStream(err, true, StandardCharsets.UTF_8), FileOps.REAL);
      if (status != 0) {
        failures.add(String.join(" ", command) + ": " + status + " " + err.toString(StandardCharsets.UTF_8));
      }
    }
    assertEquals(List.of(), failures);
  }
}
