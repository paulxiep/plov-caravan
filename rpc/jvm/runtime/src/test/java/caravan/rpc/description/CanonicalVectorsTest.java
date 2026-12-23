package caravan.rpc.description;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import caravan.rpc.Repository;
import caravan.rpc.json.JsonValue;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.stream.Stream;
import org.junit.jupiter.api.DynamicTest;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.TestFactory;

/**
 * The reader, the formatter and the writer against the shared byte vectors of steps 1 and 2
 * ({@code wire/interface.md} §13): {@code conformance/wire/testdata/canonical/}, whose {@code
 * expect.json} states each file's verdict, the digest of an accepted file, and for a refused file
 * the rule, line, column, expected text and the file the formatter must produce.
 */
class CanonicalVectorsTest {
  private static final JsonValue.ObjectValue EXPECT = Repository.json(Repository.CANONICAL.resolve("expect.json"));
  private static final List<String> ACCEPTED = Repository.names(Repository.CANONICAL.resolve("accept"));
  private static final List<String> REJECTED = Repository.names(Repository.CANONICAL.resolve("reject"));

  private static byte[] bytesOf(String name) {
    return Repository.bytes(Repository.CANONICAL.resolve(ACCEPTED.contains(name) ? "accept" : "reject").resolve(name));
  }

  @Test
  void everyFileHasAnEntryAndEveryEntryAFile() {
    List<String> files = new ArrayList<>(ACCEPTED);
    files.addAll(REJECTED);
    files.sort(String::compareTo);
    List<String> names = new ArrayList<>(EXPECT.members().keySet());
    names.sort(String::compareTo);
    assertEquals(files, names, "the expectations and the files differ");
    assertEquals(22, ACCEPTED.size());
    assertEquals(55, REJECTED.size());
    assertEquals(77, names.size());
    long repairable =
        EXPECT.members().values().stream()
            .map(JsonValue.ObjectValue.class::cast)
            .filter(e -> "reject".equals(Repository.string(e, "verdict")) && Repository.string(e, "formatted") != null)
            .count();
    assertEquals(45, repairable);
  }

  @TestFactory
  Stream<DynamicTest> accepted() {
    return EXPECT.members().entrySet().stream()
        .filter(e -> "accept".equals(Repository.string((JsonValue.ObjectValue) e.getValue(), "verdict")))
        .map(e -> DynamicTest.dynamicTest(e.getKey(), () -> accept(e.getKey(), (JsonValue.ObjectValue) e.getValue())));
  }

  @TestFactory
  Stream<DynamicTest> rejected() {
    return EXPECT.members().entrySet().stream()
        .filter(e -> "reject".equals(Repository.string((JsonValue.ObjectValue) e.getValue(), "verdict")))
        .map(e -> DynamicTest.dynamicTest(e.getKey(), () -> reject(e.getKey(), (JsonValue.ObjectValue) e.getValue())));
  }

  private static void accept(String name, JsonValue.ObjectValue want) {
    assertTrue(ACCEPTED.contains(name), name + " is not under accept/");
    byte[] bytes = bytesOf(name);
    ReadDescription read = Descriptions.read(bytes);
    assertEquals(Repository.string(want, "digest"), read.digest());
    assertArrayEquals(bytes, Descriptions.write(read.description()), "written back, the bytes differ");
    assertArrayEquals(bytes, Descriptions.format(bytes), "formatting an accepted file changes it");
  }

  private static void reject(String name, JsonValue.ObjectValue want) {
    assertTrue(REJECTED.contains(name), name + " is not under reject/");
    byte[] bytes = bytesOf(name);
    Diagnostic got = assertThrows(DescriptionException.class, () -> Descriptions.read(bytes)).diagnostic();
    assertEquals(
        Map.of(
            "rule", Repository.string(want, "rule"),
            "line", Repository.integer(want, "line"),
            "column", Repository.integer(want, "column"),
            "expected", Repository.string(want, "expected")),
        Map.of("rule", got.rule().ruleName(), "line", got.line(), "column", got.column(), "expected", got.expected()));
    assertTrue(got.rule().step() == 1 || got.rule().step() == 2, "a byte vector's rule is of step 1 or 2");
    String formatted = Repository.string(want, "formatted");
    if (formatted == null) {
      assertFalse(got.formattable());
      DescriptionException refused = assertThrows(DescriptionException.class, () -> Descriptions.format(bytes));
      assertEquals(got.rule(), refused.rule());
    } else {
      assertTrue(got.formattable());
      assertArrayEquals(bytesOf(formatted), Descriptions.format(bytes));
    }
  }
}
