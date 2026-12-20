package caravan.rpc.internal.json;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.junit.jupiter.api.Assertions.fail;

import caravan.rpc.description.Descriptions;
import java.nio.charset.StandardCharsets;
import java.util.List;
import org.junit.jupiter.api.Test;

/** The tokenizer: lossless, positioned, and total on any bytes. */
class JsonReaderTest {
  private static byte[] utf8(String text) {
    return text.getBytes(StandardCharsets.UTF_8);
  }

  private static JsonNode parsed(String text) {
    JsonReader.Result result = JsonReader.parse(utf8(text), 256);
    if (!(result instanceof JsonReader.Parsed)) {
      fail(text + " does not parse: " + result);
    }
    return ((JsonReader.Parsed) result).value();
  }

  private static int fault(String text, int maxDepth) {
    return fault(utf8(text), maxDepth);
  }

  private static int fault(byte[] bytes, int maxDepth) {
    JsonReader.Result result = JsonReader.parse(bytes, maxDepth);
    if (!(result instanceof JsonReader.Failed)) {
      fail(new String(bytes, StandardCharsets.UTF_8) + " parses");
    }
    return ((JsonReader.Failed) result).fault().offset();
  }

  @Test
  void numbersKeepTheirTokens() {
    JsonNode.ArrayNode list = (JsonNode.ArrayNode) parsed("[7.0, 7e0, -0, 1E+2, 7]");
    List<String> raw = list.items().stream().map(item -> ((JsonNode.NumberNode) item).raw()).toList();
    assertEquals(List.of("7.0", "7e0", "-0", "1E+2", "7"), raw);
    List<Boolean> integers = list.items().stream().map(item -> ((JsonNode.NumberNode) item).isIntegerToken()).toList();
    assertEquals(List.of(false, false, true, false, true), integers);
    assertEquals("-0.0", Double.toString(((JsonNode.NumberNode) list.items().get(2)).value()));
    assertEquals(100.0, ((JsonNode.NumberNode) list.items().get(3)).value());
    assertEquals(0, ((JsonNode.NumberNode) list.items().get(0)).exact().compareTo(((JsonNode.NumberNode) list.items().get(4)).exact()));
  }

  @Test
  void everyMemberIsKeptInOrderARepeatedNameIncluded() {
    JsonNode.ObjectNode object = (JsonNode.ObjectNode) parsed("{\"b\": 1, \"a\": 2, \"b\": 3}");
    assertEquals(List.of("b", "a", "b"), object.members().stream().map(m -> m.key().value()).toList());
    assertEquals(1.0, ((JsonNode.NumberNode) object.first("b")).value());
  }

  @Test
  void positionsDepthsAndRawStrings() {
    String text = "{\n  \"k\\u00e9\": [\"é\", {\"x\": null}]\n}";
    JsonNode.ObjectNode object = (JsonNode.ObjectNode) parsed(text);
    JsonNode.StringNode key = object.members().get(0).key();
    assertEquals(List.of(4, 13, "\"k\\u00e9\"", "ké"), List.of(key.start(), key.end(), key.raw(), key.value()));
    assertEquals(1, object.depth());
    JsonNode.ArrayNode list = (JsonNode.ArrayNode) object.members().get(0).value();
    assertEquals(2, list.depth());
    assertEquals(2, list.items().get(0).depth());
    assertEquals(3, list.items().get(1).depth());
    // "é" is two bytes, so the column after it counts both.
    assertEquals(new JsonReader.Position(2, 21), JsonReader.position(utf8(text), list.items().get(1).start()));
    assertEquals(new JsonReader.Position(3, 2), JsonReader.position(utf8(text), utf8(text).length));
  }

  @Test
  void halfOfASurrogatePairIsKeptAndMarked() {
    JsonNode.StringNode lone = (JsonNode.StringNode) parsed("\"\\ud800x\"");
    assertTrue(lone.lone());
    assertEquals("\ud800x", lone.value());
    JsonNode.StringNode pair = (JsonNode.StringNode) parsed("\"\\ud83d\\ude00\"");
    assertFalse(pair.lone());
    assertEquals("\ud83d\ude00", pair.value());
    for (String text : List.of("\"\\udc00\"", "\"\\uD800\"", "\"\\ud800\\u0041\"", "\"\\ude00\\ud83d\"")) {
      assertTrue(((JsonNode.StringNode) parsed(text)).lone(), text);
    }
  }

  @Test
  void syntaxFaultsNameTheTokenWhereParsingFails() {
    assertEquals(3, fault("[1,]", 256));
    assertEquals(8, fault("{\"a\": 1,}", 256));
    assertEquals(0, fault("1e400", 256));
    JsonReader.Result kept = JsonReader.parse(utf8("-1e400"), new JsonReader.Options(0, 1, JsonReader.OutOfRange.KEEP));
    JsonNode.NumberNode number = (JsonNode.NumberNode) ((JsonReader.Parsed) kept).value();
    assertEquals(Double.NEGATIVE_INFINITY, number.value());
    assertEquals("-1e400", number.raw());
    assertEquals(2, fault("\"a\tb\"", 256));
    assertEquals(2, fault("[[[]]]", 2));
    assertEquals(3, fault("{} x", 256));
    assertEquals(1, fault(new byte[] {0x22, (byte) 0xff, 0x22}, 1));
    assertEquals(1, fault(new byte[] {0x22, (byte) 0xed, (byte) 0xa0, (byte) 0x80, 0x22}, 1), "a surrogate written as UTF-8 is no UTF-8");
    assertEquals(1, fault(new byte[] {0x22, (byte) 0xc0, (byte) 0x80, 0x22}, 1), "an overlong form is no UTF-8");
    assertEquals(0, fault(new byte[] {(byte) 0xef, (byte) 0xbb, (byte) 0xbf, '{', '}'}, 1), "no charset is detected: a byte-order mark is not JSON");
    assertEquals(0, fault(new byte[] {0, '{', 0, '}'}, 1), "UTF-16 is not JSON");
    assertEquals(0, fault("", 256));
    assertEquals(2, fault("[01]", 256));
    assertEquals(3, fault("[1.]", 256));
    assertEquals(1, fault("[+1]", 256));
    assertEquals(1, fault("[NaN]", 256));
    assertEquals(0, fault("tru", 256));
    assertEquals(1, fault("\"\\x\"", 256));
    assertEquals(1, fault("\"\\u12\"", 256));
  }

  @Test
  void nestingIsCountedTheOutermostBeingOne() {
    String deep256 = "[".repeat(256) + "]".repeat(256);
    assertTrue(JsonReader.parse(utf8(deep256), 256) instanceof JsonReader.Parsed);
    String deep257 = "[".repeat(257) + "]".repeat(257);
    assertEquals(256, fault(deep257, 256), "the fault is at the bracket that would open at depth 257");
    // Scalars, names and siblings count for nothing; a deep-looking string holds no container.
    assertTrue(JsonReader.parse(utf8("[\"" + "[".repeat(300) + "\", 1, {\"a\": []}]"), 3) instanceof JsonReader.Parsed);
    assertFalse(JsonReader.parse(utf8("[".repeat(100000)), 256) instanceof JsonReader.Parsed);
  }

  @Test
  void utf8AndSha256() {
    assertEquals(1, Utf8.firstInvalid(new byte[] {0x61, (byte) 0xed, (byte) 0xa0, (byte) 0x80}));
    assertEquals(0, Utf8.firstInvalid(new byte[] {(byte) 0xf0, (byte) 0x9f, (byte) 0x98}));
    assertEquals(-1, Utf8.firstInvalid(utf8("aé€\ud83d\ude00")));
    assertEquals(0, Utf8.firstInvalid(new byte[] {(byte) 0xf5, (byte) 0x80, (byte) 0x80, (byte) 0x80}));
    assertEquals("sha256:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855", Descriptions.digest(new byte[0]));
    assertEquals("sha256:ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad", Descriptions.digest(utf8("abc")));
    assertEquals("sha256:41edece42d63e8d9bf515a9ba6932e1c20cbc9f5a5d134645adb5db1b9737ea3", Descriptions.digest(utf8("a".repeat(1000))));
  }
}
