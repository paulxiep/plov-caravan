package caravan.rpc.description;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertThrows;

import caravan.rpc.Repository;
import caravan.rpc.json.JsonValue;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.stream.Stream;
import org.junit.jupiter.api.DynamicTest;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.TestFactory;

/**
 * The structure (step 3) and meaning (step 4) fixtures of {@code testdata/interface/}, where only
 * the rule name is binding, and the conformance kit's own descriptions.
 */
class FixturesTest {
  private static final Path SCHEMA_REJECT = Repository.SCHEMA_FIXTURES.resolve("reject");
  private static final Path SCHEMA_ACCEPT = Repository.SCHEMA_FIXTURES.resolve("accept");
  private static final JsonValue.ObjectValue SCHEMA_RULES = Repository.json(Repository.SCHEMA_FIXTURES.resolve("reject-rules.json"));
  private static final JsonValue.ObjectValue SEMANTIC = Repository.json(Repository.SEMANTIC_FIXTURES.resolve("expect.json"));

  private static List<String> sortedKeys(JsonValue.ObjectValue object) {
    List<String> keys = new ArrayList<>(object.members().keySet());
    keys.sort(String::compareTo);
    return keys;
  }

  private static Rule refusal(Path file) {
    byte[] bytes = Repository.bytes(file);
    return assertThrows(DescriptionException.class, () -> Descriptions.read(bytes), file.getFileName() + " is accepted").rule();
  }

  /** An accepted file is read, written back to its own bytes, and formatted to them. */
  private static void accepted(Path file) {
    byte[] bytes = Repository.bytes(file);
    ReadDescription read = Descriptions.read(bytes);
    assertEquals(Descriptions.digest(bytes), read.digest());
    assertArrayEquals(bytes, Descriptions.write(read.description()));
    assertArrayEquals(bytes, Descriptions.format(bytes));
  }

  @Test
  void everyRejectedStructureFileHasARuleAndEveryRuleAFile() {
    assertEquals(Repository.names(SCHEMA_REJECT), sortedKeys(SCHEMA_RULES));
  }

  @TestFactory
  Stream<DynamicTest> structureRejected() {
    return SCHEMA_RULES.members().keySet().stream()
        .map(name -> DynamicTest.dynamicTest(name, () -> assertEquals(Repository.string(SCHEMA_RULES, name), refusal(SCHEMA_REJECT.resolve(name)).ruleName())));
  }

  @TestFactory
  Stream<DynamicTest> structureAccepted() {
    return Repository.names(SCHEMA_ACCEPT).stream().map(name -> DynamicTest.dynamicTest(name, () -> accepted(SCHEMA_ACCEPT.resolve(name))));
  }

  @Test
  void everyMeaningFileHasAnEntryAndEveryEntryAFile() {
    List<String> files = new ArrayList<>(Repository.names(Repository.SEMANTIC_FIXTURES));
    files.remove("expect.json");
    assertEquals(files, sortedKeys(SEMANTIC));
  }

  @TestFactory
  Stream<DynamicTest> meaning() {
    return SEMANTIC.members().entrySet().stream()
        .map(
            e ->
                DynamicTest.dynamicTest(
                    e.getKey(),
                    () -> {
                      JsonValue.ObjectValue want = (JsonValue.ObjectValue) e.getValue();
                      Path file = Repository.SEMANTIC_FIXTURES.resolve(e.getKey());
                      if ("accept".equals(Repository.string(want, "verdict"))) {
                        accepted(file);
                      } else {
                        assertEquals(Repository.string(want, "rule"), refusal(file).ruleName());
                      }
                    }));
  }

  @TestFactory
  Stream<DynamicTest> kitDescriptions() {
    return Repository.names(Repository.KIT_DESCRIPTIONS).stream()
        .map(name -> DynamicTest.dynamicTest(name, () -> accepted(Repository.KIT_DESCRIPTIONS.resolve(name))));
  }
}
