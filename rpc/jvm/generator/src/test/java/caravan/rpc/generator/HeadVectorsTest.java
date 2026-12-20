package caravan.rpc.generator;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

import caravan.rpc.json.JsonValue;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.DynamicTest;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.TestFactory;

/**
 * The generator's head reader against the shared head vectors, {@code testdata/wagons/java-heads.json},
 * read from the repository as the Go generator's test reads {@code go-heads.json}: the wagon list's
 * reader passes the same vectors.
 */
class HeadVectorsTest {
  private static String string(Map<String, JsonValue> object, String name) {
    JsonValue value = object.get(name);
    return value instanceof JsonValue.StringValue ? ((JsonValue.StringValue) value).value() : "";
  }

  private static int integer(Map<String, JsonValue> object, String name) {
    JsonValue value = object.get(name);
    return value instanceof JsonValue.NumberValue ? (int) ((JsonValue.NumberValue) value).value() : 0;
  }

  @TestFactory
  List<DynamicTest> everyVector() {
    List<JsonValue> vectors = ((JsonValue.ArrayValue) Files2.json(Files2.JAVA_HEADS)).items();
    assertTrue(vectors.size() >= 81, "vectors read: " + vectors.size());
    List<DynamicTest> tests = new ArrayList<>();
    for (JsonValue vector : vectors) {
      Map<String, JsonValue> v = ((JsonValue.ObjectValue) vector).members();
      Map<String, JsonValue> expect = ((JsonValue.ObjectValue) v.get("expect")).members();
      tests.add(DynamicTest.dynamicTest(string(v, "name"), () -> {
        Head.Read got = Head.read(string(v, "source").getBytes(StandardCharsets.UTF_8));
        assertEquals(string(expect, "kind"), got.kind().spelling, "kind; got " + got);
        assertEquals(string(expect, "form"), got.form(), "form");
        assertEquals(string(expect, "file"), got.file(), "file");
        assertEquals(string(expect, "interface"), got.name(), "interface");
        assertEquals(string(expect, "version"), got.version(), "version");
        assertEquals(string(expect, "digest"), got.digest(), "digest");
        assertEquals(integer(expect, "line") + ":" + integer(expect, "column"), got.line() + ":" + got.column(), "position");
      }));
    }
    return tests;
  }

  /**
   * The identifier rule is the wagon list's recognizer's (Go's tables, {@link IdentifierTable#UNICODE}),
   * not the running JDK's: U+1E4D0 (Unicode 15.0) is a letter also on JDK 17, whose tables are
   * Unicode 13.0; U+1C89 (Unicode 16.0) is not one, also on a JDK whose tables have it.
   */
  @Test
  void identifiersDoNotDependOnTheJdk() {
    assertEquals("15.0.0", IdentifierTable.UNICODE);
    assertTrue(Head.identStart(0x1e4d0), "U+1E4D0 starts an identifier");
    assertTrue(Head.identPart(0x1e4f0), "U+1E4F0, a digit of Unicode 15.0, continues one");
    assertFalse(Head.identStart(0x1c89), "U+1C89 starts an identifier");
    assertFalse(Head.identPart(0x1c89), "U+1C89 continues an identifier");
    assertTrue(Head.identStart(0xe9) && Head.identPart(0x301) && Head.identPart(0x85) && Head.identPart(0x200b));
    assertFalse(Head.identStart(0x301) || Head.identStart('9') || Head.identPart(' ') || Head.identPart(0x378));
    String head = "// x\npackage orders.n\ud839\udcd0x;\n\n@caravan.rpc.generated.Wagon({\"java\", \"billing.interface.json\", \"Billing\", \"2.0.0\", \"sha256:"
        + "a".repeat(64) + "\"})\npublic interface Billing {}\n";
    assertEquals(Head.Kind.WAGON, Head.read(head.getBytes(StandardCharsets.UTF_8)).kind());
    String newer = head.replace("n\ud839\udcd0x", "n\u1c89x");
    assertTrue(Head.read(newer.getBytes(StandardCharsets.UTF_8)).kind() != Head.Kind.WAGON, "a package name with U+1C89 reads as a wagon");
  }
}
