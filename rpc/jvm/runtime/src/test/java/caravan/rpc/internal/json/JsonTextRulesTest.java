package caravan.rpc.internal.json;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.junit.jupiter.api.Assertions.fail;

import caravan.rpc.json.JsonValue;
import java.io.ByteArrayOutputStream;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.stream.Collectors;
import java.util.stream.IntStream;
import java.util.stream.Stream;
import org.junit.jupiter.api.DynamicTest;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.TestFactory;

/**
 * The three rules of JSON text ({@code wire/wire-v2.md} §3), on what the codec reads and writes:
 * names given once, whole characters, at most 256 arrays and objects open at once; and, for a
 * request, which step a fault belongs to (step 6, the body; step 7, the arguments). The cases are
 * those the TypeScript SDK runs through its dispatcher and caller, taken here to the reader that
 * both will stand on.
 */
class JsonTextRulesTest {
  private static byte[] utf8(String text) {
    return text.getBytes(StandardCharsets.UTF_8);
  }

  /** The text, then raw bytes, then more text. */
  private static byte[] joined(String before, int[] raw, String after) {
    ByteArrayOutputStream out = new ByteArrayOutputStream();
    out.writeBytes(utf8(before));
    for (int b : raw) {
      out.write(b);
    }
    out.writeBytes(utf8(after));
    return out.toByteArray();
  }

  /** {@code count} structs one inside another, as {@code {"next": ...}}. */
  private static String chainText(int count) {
    return "{\"next\":".repeat(count - 1) + "{}" + "}".repeat(count - 1);
  }

  private static String nestText(int count) {
    return "[".repeat(count) + "]".repeat(count);
  }

  /** Containers of one kind that a message of exactly {@code depth} holds when the first stands at {@code first}. */
  private static int fitting(int depth, int first) {
    return depth - first + 1;
  }

  // The request's argument is the third container ({"args":{"link":…}}), a result the second, error details the third.
  private static final int REQUEST = 3;
  private static final int RESULT = 2;
  private static final int DETAILS = 3;

  private static String forty(String inside) {
    return IntStream.range(0, 40).mapToObj(i -> "\"k" + i + "\":" + i).collect(Collectors.joining(",")) + inside;
  }

  private static RequestEnvelope.Step stepOf(byte[] body) {
    RequestEnvelope.Outcome outcome = RequestEnvelope.read(body);
    if (outcome instanceof RequestEnvelope.Arguments) {
      return null;
    }
    return ((RequestEnvelope.Refused) outcome).step();
  }

  // ----- requests: the earliest step wins -----

  /** A request body and the step that refuses it. */
  private record Case(String what, byte[] body, RequestEnvelope.Step step) {}

  private static Case body(String what, String body) {
    return new Case(what, utf8(body), RequestEnvelope.Step.BODY);
  }

  private static Case body(String what, byte[] body) {
    return new Case(what, body, RequestEnvelope.Step.BODY);
  }

  private static Case arguments(String what, String body) {
    return new Case(what, utf8(body), RequestEnvelope.Step.ARGUMENTS);
  }

  private static List<Case> requestCases() {
    List<Case> cases = new ArrayList<>();
    // Step 6, bad-request: the text, then the envelope.
    cases.add(body("a repeated argument, then a syntax fault", "{\"args\":{\"text\":\"a\",\"text\":\"b\"}"));
    cases.add(body("a repeated argument, then a nest 257 deep", "{\"args\":{\"text\":\"a\",\"text\":\"b\",\"nope\":" + nestText(255) + "}}"));
    cases.add(body("a repeated argument, then bytes that are no UTF-8", joined("{\"args\":{\"text\":\"a\",\"text\":\"b\",\"nope\":\"", new int[] {0xff}, "\"}}")));
    cases.add(body("a repeated argument, then text after the envelope", "{\"args\":{\"text\":\"a\",\"text\":\"b\"}} x"));
    cases.add(body("bytes that are a surrogate written as UTF-8", joined("{\"args\":{\"text\":\"", new int[] {0xed, 0xa0, 0x80}, "\"}}")));
    cases.add(body("args given twice", "{\"args\":{\"text\":\"a\"},\"args\":{\"text\":\"a\"}}"));
    cases.add(body("args given twice, one spelled with an escape", "{\"args\":{\"text\":\"a\"},\"\\u0061rgs\":{\"text\":\"a\"}}"));
    cases.add(body("half a surrogate pair in a name of the envelope", "{\"args\":{\"text\":\"a\"},\"x\\ud800\":1}"));
    cases.add(body("half a surrogate pair as the envelope's only name", "{\"\\udc00\":{}}"));
    cases.add(body("a request 257 deep", "{\"args\":{\"link\":" + chainText(fitting(257, REQUEST)) + "}}"));
    cases.add(body("257 deep in an argument no method has", "{\"args\":{\"nope\":" + nestText(255) + "}}"));
    cases.add(body("257 deep after args given twice", "{\"args\":{},\"args\":{\"nope\":" + nestText(255) + "}}"));
    cases.add(body("a repeated argument, then a name of the envelope with half a pair", "{\"args\":{\"text\":\"a\",\"text\":\"b\"},\"x\\ud800\":1}"));
    cases.add(body("an unknown top-level key", "{\"args\":{},\"kwargs\":{}}"));
    cases.add(body("no args", "{}"));
    cases.add(body("args that is a list", "{\"args\":[]}"));
    cases.add(body("a root that is a list", "[{\"args\":{}}]"));
    cases.add(body("an empty body", ""));
    // Step 7, bad-argument: faults inside args.
    cases.add(arguments("an argument given twice with one value", "{\"args\":{\"text\":\"a\",\"text\":\"a\"}}"));
    cases.add(arguments("an argument given twice, one spelled with an escape", "{\"args\":{\"text\":\"a\",\"\\u0074ext\":\"b\"}}"));
    cases.add(arguments("a name given twice inside an unknown argument", "{\"args\":{\"text\":\"a\",\"nope\":{\"k\":1,\"k\":2}}}"));
    cases.add(arguments("half a surrogate pair inside an unknown argument", "{\"args\":{\"text\":\"a\",\"nope\":\"\\ud800\"}}"));
    cases.add(arguments("half a surrogate pair as an argument's name", "{\"args\":{\"\\ud800\":\"a\"}}"));
    cases.add(arguments("a name given twice in a struct", "{\"args\":{\"link\":{\"label\":\"a\",\"label\":\"b\"}}}"));
    cases.add(arguments("a name given twice in a struct, one level down", "{\"args\":{\"link\":{\"next\":{\"label\":\"a\",\"label\":\"a\"}}}}"));
    cases.add(arguments("a name given twice in a map", "{\"args\":{\"table\":{\"k\":1,\"k\":1}}}"));
    cases.add(arguments("a pair and the character it stands for as two names", "{\"args\":{\"table\":{\"\ud83d\ude00\":1,\"\\ud83d\\ude00\":2}}}"));
    cases.add(arguments("a high half with no low half", "{\"args\":{\"text\":\"\\ud800\"}}"));
    cases.add(arguments("a high half, upper case, with no low half", "{\"args\":{\"text\":\"\\uD800\"}}"));
    cases.add(arguments("a name given twice among 40", "{\"args\":{\"table\":{" + forty(",\"k17\":0") + "}}}"));
    cases.add(arguments("a low half alone", "{\"args\":{\"text\":\"\\udc00\"}}"));
    cases.add(arguments("a high half before an escape that is no low half", "{\"args\":{\"text\":\"\\ud800\\u0041\"}}"));
    cases.add(arguments("the halves in the wrong order", "{\"args\":{\"text\":\"\\ude00\\ud83d\"}}"));
    cases.add(arguments("half a surrogate pair in a map key", "{\"args\":{\"table\":{\"a\\ud800\":1}}}"));
    cases.add(arguments("half a surrogate pair in a name of a struct", "{\"args\":{\"link\":{\"\\ud800\":1}}}"));
    return cases;
  }

  @TestFactory
  Stream<DynamicTest> requestFaultsAndTheirSteps() {
    return requestCases().stream().map(c -> DynamicTest.dynamicTest(c.what(), () -> assertEquals(c.step(), stepOf(c.body()), c.what())));
  }

  @Test
  void aRequestThatKeepsTheRulesGivesItsArguments() {
    for (int depth : new int[] {255, 256}) {
      RequestEnvelope.Outcome outcome = RequestEnvelope.read(utf8("{\"args\":{\"link\":" + chainText(fitting(depth, REQUEST)) + "}}"));
      assertTrue(outcome instanceof RequestEnvelope.Arguments, depth + " deep");
      JsonNode link = ((RequestEnvelope.Arguments) outcome).args().first("link");
      int count = 0;
      for (JsonNode at = link; at != null; at = ((JsonNode.ObjectNode) at).first("next")) {
        count += 1;
      }
      assertEquals(fitting(depth, REQUEST), count);
    }
    // A number beyond a double is kept for the codec to judge by its type: an integer of any length is valid JSON.
    RequestEnvelope.Outcome big = RequestEnvelope.read(utf8("{\"args\":{\"n\":1e400,\"i\":" + "9".repeat(5000) + "}}"));
    JsonNode.ObjectNode args = ((RequestEnvelope.Arguments) big).args();
    assertEquals(Double.POSITIVE_INFINITY, ((JsonNode.NumberNode) args.first("n")).value());
    assertEquals(5000, ((JsonNode.NumberNode) args.first("i")).raw().length());
    // An escaped name is the name it stands for.
    assertTrue(RequestEnvelope.read(utf8("{\"\\u0061rgs\":{}}")) instanceof RequestEnvelope.Arguments);
  }

  @Test
  void namesAndCharactersThatLookAlikeAreKeptApartAndWhole() {
    // é and e + combining acute; n and N; A and a backslash followed by u0041; a\ and a\\.
    String body = "{\"args\":{\"table\":{\"n\":1,\"N\":2,\"\\u00e9\":3,\"e\\u0301\":4,\"A\":5,\"\\\\u0041\":6,\"a\\\\\":7,\"a\\\\\\\\\":8}}}";
    RequestEnvelope.Outcome outcome = RequestEnvelope.read(utf8(body));
    assertTrue(outcome instanceof RequestEnvelope.Arguments);
    JsonNode.ObjectNode table = (JsonNode.ObjectNode) ((RequestEnvelope.Arguments) outcome).args().first("table");
    assertEquals(List.of("n", "N", "\u00e9", "e\u0301", "A", "\\u0041", "a\\", "a\\\\"), table.members().stream().map(m -> m.key().value()).toList());
    // A true U+FFFD, a valid pair, an escaped backslash and brackets in strings are read as they are, raw or escaped.
    for (String[] pair :
        new String[][] {
          {"\"\\ufffd\"", "\ufffd"},
          {"\"\ufffd\"", "\ufffd"},
          {"\"\\ud83d\\ude00\"", "\ud83d\ude00"},
          {"\"\ud83d\ude00\"", "\ud83d\ude00"},
          {"\"\\\\ud800\"", "\\ud800"},
          {"\"]}{[\"", "]}{["},
          {"\"a\\u0000b\"", "a\u0000b"}
        }) {
      JsonNode node = ((JsonReader.Parsed) JsonReader.parse(utf8(pair[0]), 256)).value();
      assertEquals(pair[1], ((JsonNode.StringNode) node).value(), pair[0]);
      assertFalse(JsonRules.firstBreak(node).isPresent(), pair[0]);
    }
  }

  // ----- answers: any break in a 200 answer is transport -----

  /** A {@code 200} answer that breaks a rule: either it is no JSON text, or a rule finds a break. */
  private static boolean breaksARule(byte[] answer) {
    JsonReader.Result parsed = JsonReader.parse(answer, new JsonReader.Options(0, 256, JsonReader.OutOfRange.FAULT));
    return parsed instanceof JsonReader.Failed || JsonRules.firstBreak(((JsonReader.Parsed) parsed).value()).isPresent();
  }

  @TestFactory
  Stream<DynamicTest> answersThatBreakARule() {
    Map<String, byte[]> answers = new LinkedHashMap<>();
    answers.put("ok given twice", utf8("{\"ok\":true,\"ok\":true,\"result\":\"x\"}"));
    answers.put("result given twice", utf8("{\"ok\":true,\"result\":\"x\",\"result\":\"y\"}"));
    answers.put("error given twice", utf8("{\"ok\":false,\"error\":{\"code\":\"A\",\"message\":\"m\"},\"error\":{\"code\":\"B\",\"message\":\"m\"}}"));
    answers.put("code given twice, once escaped", utf8("{\"ok\":false,\"error\":{\"code\":\"A\",\"message\":\"m\",\"\\u0063ode\":\"B\"}}"));
    answers.put("a name of a struct given twice", utf8("{\"ok\":true,\"result\":{\"label\":\"a\",\"label\":\"b\"}}"));
    answers.put("a name of the details given twice", utf8("{\"ok\":false,\"error\":{\"code\":\"Other\",\"message\":\"m\",\"details\":{\"a\":1,\"a\":2}}}"));
    answers.put("a repeated name, then a syntax fault", utf8("{\"ok\":true,\"ok\":true,\"result\":"));
    answers.put("a repeated name, then a nest 257 deep", utf8("{\"ok\":true,\"ok\":true,\"result\":\"x\",\"y\":" + nestText(256) + "}"));
    answers.put("half a surrogate pair in a result", utf8("{\"ok\":true,\"result\":\"\\ud800\"}"));
    answers.put("half a surrogate pair, upper case, in a result", utf8("{\"ok\":true,\"result\":\"\\uD800\"}"));
    answers.put("a name given twice among 40 in a result", utf8("{\"ok\":true,\"result\":{" + forty(",\"k17\":0") + "}}"));
    answers.put("the halves in the wrong order", utf8("{\"ok\":true,\"result\":\"\\ude00\\ud83d\"}"));
    answers.put("half a surrogate pair in a code", utf8("{\"ok\":false,\"error\":{\"code\":\"A\\ud800\",\"message\":\"m\"}}"));
    answers.put("half a surrogate pair in the name of details", utf8("{\"ok\":false,\"error\":{\"code\":\"Other\",\"message\":\"m\",\"details\":{\"k\\ud800\":1}}}"));
    answers.put("half a surrogate pair in a name of the envelope", utf8("{\"ok\":true,\"result\":\"x\",\"k\\ud800\":1}"));
    answers.put("a result 257 deep", utf8("{\"ok\":true,\"result\":" + chainText(fitting(257, RESULT)) + "}"));
    answers.put("details 257 deep", utf8("{\"ok\":false,\"error\":{\"code\":\"Other\",\"message\":\"m\",\"details\":" + nestText(fitting(257, DETAILS)) + "}}"));
    answers.put("a number beyond a double in details", utf8("{\"ok\":false,\"error\":{\"code\":\"A\",\"message\":\"m\",\"details\":1e400}}"));
    answers.put("bytes that are no UTF-8 in a result", joined("{\"ok\":true,\"result\":\"", new int[] {0xff}, "\"}"));
    answers.put("an overlong form in a name", joined("{\"ok\":true,\"result\":{\"", new int[] {0xc0, 0x80}, "\":1}}"));
    answers.put("a surrogate written as UTF-8", joined("{\"ok\":true,\"result\":\"", new int[] {0xed, 0xa0, 0x80}, "\"}"));
    return answers.entrySet().stream().map(e -> DynamicTest.dynamicTest(e.getKey(), () -> assertTrue(breaksARule(e.getValue()), e.getKey())));
  }

  @Test
  void answersThatKeepTheRulesAreRead256Deep() {
    for (int depth : new int[] {255, 256}) {
      assertFalse(breaksARule(utf8("{\"ok\":true,\"result\":" + chainText(fitting(depth, RESULT)) + "}")), "result " + depth);
      assertFalse(breaksARule(utf8("{\"ok\":false,\"error\":{\"code\":\"Other\",\"message\":\"m\",\"details\":" + nestText(fitting(depth, DETAILS)) + "}}")), "details " + depth);
    }
  }

  // ----- writing: nothing that breaks a rule is written -----

  private static JsonValue chain(int count) {
    JsonValue value = new JsonValue.ObjectValue(Map.of());
    for (int i = 1; i < count; i += 1) {
      value = new JsonValue.ObjectValue(Map.of("next", value));
    }
    return value;
  }

  private static JsonValue envelope(String key, JsonValue value) {
    Map<String, JsonValue> members = new LinkedHashMap<>();
    members.put("ok", JsonValue.BooleanValue.TRUE);
    members.put(key, value);
    return new JsonValue.ObjectValue(members);
  }

  @Test
  void theWriterWrites256DeepAndRefuses257() {
    for (int depth : new int[] {255, 256}) {
      byte[] written = JsonWriter.write(envelope("result", chain(fitting(depth, RESULT))), 256);
      assertArrayEquals(utf8("{\"ok\":true,\"result\":" + chainText(fitting(depth, RESULT)) + "}"), written);
    }
    JsonWriter.JsonWriteException deep = assertThrows(JsonWriter.JsonWriteException.class, () -> JsonWriter.write(envelope("result", chain(fitting(257, RESULT))), 256));
    assertTrue(deep.getMessage().contains("nests deeper than 256"), deep.getMessage());
  }

  @Test
  void theWriterRefusesHalfOfASurrogatePairAnywhere() {
    List<JsonValue> broken =
        List.of(
            new JsonValue.StringValue("a\ud800"),
            new JsonValue.StringValue("\udc00"),
            new JsonValue.ObjectValue(Map.of("k\ud800", JsonValue.NumberValue.of(1))),
            new JsonValue.ObjectValue(Map.of("next", new JsonValue.ObjectValue(Map.of("label", new JsonValue.StringValue("\ud800"))))),
            new JsonValue.ArrayValue(List.of(new JsonValue.ArrayValue(List.of(new JsonValue.ObjectValue(Map.of("k", new JsonValue.ArrayValue(List.of(new JsonValue.StringValue("\ud800"))))))))));
    for (JsonValue value : broken) {
      JsonWriter.JsonWriteException refused = assertThrows(JsonWriter.JsonWriteException.class, () -> JsonWriter.write(envelope("result", value), 256));
      assertTrue(refused.getMessage().contains("half of a surrogate pair"), refused.getMessage());
    }
    assertThrows(JsonWriter.JsonWriteException.class, () -> JsonWriter.string("m\udc00"));
    assertThrows(IllegalArgumentException.class, () -> Utf8.encode("m\udc00"));
  }

  @Test
  void aNumberThatIsNotFiniteCannotReachTheWriter() {
    // The value model refuses it when it is made, so the writer (which still refuses one) never meets it.
    for (double number : new double[] {Double.NaN, Double.POSITIVE_INFINITY, Double.NEGATIVE_INFINITY}) {
      assertThrows(IllegalArgumentException.class, () -> JsonValue.NumberValue.of(number));
    }
    for (String token : List.of("1e309", "-1e309", "NaN", "Infinity", "x")) {
      assertThrows(IllegalArgumentException.class, () -> JsonValue.NumberValue.parse(token));
    }
  }

  @Test
  void theWriterSpellsAndEscapesAsJsonStringifyDoes() {
    Map<String, JsonValue> members = new LinkedHashMap<>();
    members.put("s", new JsonValue.StringValue("\"\\\b\t\n\f\r\u0001\u001f\u007f é\ud83d\ude00\ufffd"));
    members.put("n", new JsonValue.ArrayValue(List.of(JsonValue.NumberValue.of(-0.0), JsonValue.NumberValue.of(1e21), JsonValue.NumberValue.of(0.1), JsonValue.NumberValue.of(5e-324))));
    members.put("b", JsonValue.BooleanValue.FALSE);
    members.put("z", JsonValue.NullValue.NULL);
    String written = new String(JsonWriter.write(new JsonValue.ObjectValue(members), 256), StandardCharsets.UTF_8);
    assertEquals("{\"s\":\"\\\"\\\\\\b\\t\\n\\f\\r\\u0001\\u001f\u007f é\ud83d\ude00\ufffd\",\"n\":[0,1e+21,0.1,5e-324],\"b\":false,\"z\":null}", written);
    // What is written reads back the same.
    JsonNode back = ((JsonReader.Parsed) JsonReader.parse(utf8(written), 256)).value();
    assertEquals(((JsonValue.ObjectValue) back.toValue()).members().get("s"), members.get("s"));
  }

  @Test
  void theRulesFindTheFirstBreakInFileOrder() {
    JsonNode node = ((JsonReader.Parsed) JsonReader.parse(utf8("{\"a\":{\"x\":1,\"x\":2},\"b\\ud800\":1}"), 256)).value();
    JsonRules.Break first = JsonRules.firstBreak(node).orElseThrow();
    assertEquals(JsonRules.Kind.REPEATED_NAME, first.kind());
    assertEquals(12, first.offset());
    // A name with half a pair comes before that name's repetition.
    JsonNode lone = ((JsonReader.Parsed) JsonReader.parse(utf8("{\"\\ud800\":1,\"\\ud800\":2}"), 256)).value();
    assertEquals(JsonRules.Kind.LONE_SURROGATE, JsonRules.firstBreak(lone).orElseThrow().kind());
    assertEquals(1, JsonRules.firstBreak(lone).orElseThrow().offset());
    // The object's own names only: the repetition inside "a" is not one of them.
    JsonRules.Break names = JsonRules.firstBreakInNames((JsonNode.ObjectNode) node).orElseThrow();
    assertEquals(JsonRules.Kind.LONE_SURROGATE, names.kind());
    assertEquals(19, names.offset());
    JsonNode clean = ((JsonReader.Parsed) JsonReader.parse(utf8("{\"a\":{\"x\":1,\"x\":2},\"b\":1}"), 256)).value();
    if (JsonRules.firstBreakInNames((JsonNode.ObjectNode) clean).isPresent()) {
      fail("a break inside a member's value is not a break in the object's own names");
    }
  }
}
