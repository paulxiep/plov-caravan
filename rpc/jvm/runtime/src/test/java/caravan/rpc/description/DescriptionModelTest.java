package caravan.rpc.description;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.junit.jupiter.api.Assertions.fail;

import caravan.rpc.Repository;
import caravan.rpc.json.JsonValue;
import java.nio.charset.StandardCharsets;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.Random;
import org.junit.jupiter.api.Test;

/** What the reader gives, what the writer makes of a model built in code, and names. */
class DescriptionModelTest {
  private static byte[] utf8(String text) {
    return text.getBytes(StandardCharsets.UTF_8);
  }

  @Test
  void theWorkedDescriptionReadsIntoItsModel() {
    ReadDescription read = Descriptions.read(Repository.bytes(Repository.CANONICAL.resolve("accept/comments.interface.json")));
    Description d = read.description();
    assertEquals("Comments@1.4.0", read.identity());
    assertEquals("sha256:55a4d3069cb7e06ce7ffed829d381e24424c040b3a1c80e86ba607c6b9385440", read.digest());
    assertEquals(List.of("delete_comment", "get_thread", "post_comment"), d.methods().stream().map(Method::name).toList());

    Method getThread = d.methods().get(1);
    assertEquals(List.of("id", "depth"), getThread.params().stream().map(Param::name).toList(), "parameters keep their declared order");
    assertEquals(new Type.Scalar(ScalarKind.STRING, false), getThread.params().get(0).schema());
    assertEquals(Optional.empty(), getThread.params().get(0).defaultValue());
    assertEquals(Optional.of(JsonValue.NumberValue.parse("3")), getThread.params().get(1).defaultValue());
    assertEquals(Optional.of(new Type.Ref("Comment", true)), getThread.result());
    assertEquals(List.of(), getThread.errors());

    Method delete = d.methods().get(0);
    assertEquals(Optional.empty(), delete.result(), "a method that returns nothing has no result");
    assertEquals(List.of("NotFound"), delete.errors());

    Method post = d.methods().get(2);
    assertEquals(new Type.Scalar(ScalarKind.STRING, true), post.params().get(1).schema());
    assertEquals(Optional.of(new JsonValue.StringValue("visible")), post.params().get(2).defaultValue());
    assertEquals(new Type.Ref("Status", false), post.params().get(2).schema());
    assertEquals(List.of("NotFound", "RateLimited"), post.errors());

    assertEquals(List.of("NotFound", "RateLimited"), List.copyOf(d.errors().keySet()));
    assertEquals(DeclaredError.withoutDetails(), d.errors().get("NotFound"));
    assertEquals(new DeclaredError(Optional.of(new Type.Ref("RetryAfter", false))), d.errors().get("RateLimited"));

    assertEquals(List.of("Comment", "RetryAfter", "Status"), List.copyOf(d.types().keySet()));
    NamedType.Struct comment = (NamedType.Struct) d.types().get("Comment");
    assertEquals(
        List.of(
            new NamedType.Field("body", new Type.Scalar(ScalarKind.STRING, false), true),
            new NamedType.Field("edited_by", new Type.Scalar(ScalarKind.STRING, true), false),
            new NamedType.Field("id", new Type.Scalar(ScalarKind.STRING, false), true),
            new NamedType.Field("parent_id", new Type.Scalar(ScalarKind.STRING, true), true),
            new NamedType.Field("replies", new Type.ListOf(new Type.Ref("Comment", false), false), true),
            new NamedType.Field("status", new Type.Ref("Status", false), true)),
        comment.fields());
    assertEquals(new NamedType.Enumeration(List.of("hidden", "visible")), d.types().get("Status"));
  }

  @Test
  void theFormatDocumentShowsTheWorkedFileByteForByte() {
    String document = new String(Repository.bytes(Repository.ROOT.resolve("wire/interface.md")), StandardCharsets.UTF_8);
    int open = document.indexOf("```json\n{\n  \"$defs\"");
    int close = document.indexOf("\n```", open + 8);
    String block = document.substring(open + "```json\n".length(), close + 1);
    assertArrayEquals(Repository.bytes(Repository.CANONICAL.resolve("accept/comments.interface.json")), utf8(block));
  }

  /** {@code Maps}: a map default whose keys sort "10" before "2" by code units, a nullable reference, bytes and a list. */
  private static Description built() {
    Map<String, JsonValue> table = new LinkedHashMap<>();
    table.put("2", JsonValue.NumberValue.of(2));
    table.put("10", JsonValue.NumberValue.of(0.5));
    Map<String, NamedType> types = new LinkedHashMap<>();
    types.put("Tag", new NamedType.Enumeration(List.of("b", "a")));
    Method method =
        new Method(
            "put",
            List.of(
                new Param("table", new Type.MapOf(new Type.Scalar(ScalarKind.NUMBER, false), false), Optional.of(new JsonValue.ObjectValue(table))),
                new Param("blob", new Type.Scalar(ScalarKind.BYTES, true), Optional.of(new JsonValue.StringValue("QQ=="))),
                new Param("tags", new Type.ListOf(new Type.Ref("Tag", true), false), Optional.empty())),
            Optional.empty(),
            List.of());
    return new Description("Maps", "1.0.0", List.of(method), Map.of(), types);
  }

  @Test
  void aModelBuiltInCodeIsWrittenInTheOneFormAndReadsBack() {
    byte[] bytes = Descriptions.write(built());
    String text = new String(bytes, StandardCharsets.UTF_8);
    assertTrue(text.indexOf("\"10\": 0.5") < text.indexOf("\"2\": 2"), "keys are sorted by UTF-16 code units, not as integers:\n" + text);
    assertTrue(text.contains("\"enum\": [\n        \"a\",\n        \"b\"\n      ]"), "an enum's values are sorted:\n" + text);
    assertTrue(text.contains("\"anyOf\": [\n                {\n                  \"$ref\": \"#/$defs/Tag\"\n                },\n                {\n                  \"type\": \"null\"\n                }"), text);
    assertTrue(text.endsWith("}\n") && !text.endsWith("}\n\n"));
    ReadDescription read = Descriptions.read(bytes);
    assertArrayEquals(bytes, Descriptions.write(read.description()));
    assertEquals(read.digest(), Descriptions.digest(bytes));
  }

  @Test
  void theWriterRefusesHalfOfASurrogatePair() {
    Description lone =
        new Description(
            "Lone",
            "1.0.0",
            List.of(new Method("say", List.of(new Param("text", new Type.Scalar(ScalarKind.STRING, false), Optional.of(new JsonValue.StringValue("a\ud800")))), Optional.empty(), List.of())),
            Map.of(),
            Map.of());
    assertThrows(IllegalArgumentException.class, () -> Descriptions.write(lone));
  }

  @Test
  void aDiagnosticIsSpelledAsTheKitSpellsIt() {
    Diagnostic got = assertThrows(DescriptionException.class, () -> Descriptions.read(utf8("{\"a\": 1}\n"))).diagnostic();
    assertEquals(Rule.LAYOUT, got.rule());
    assertEquals("x.json:1:2: layout: " + got.message() + " (expected \"\\n  \\\"a\\\"\")", got.spell("x.json"));
  }

  @Test
  void eachStepIsReportedBeforeTheNext() {
    // A file with a byte-form fault and a structure fault: the byte form comes first.
    byte[] both = utf8("{\n  \"format\":  \"x\"\n}\n");
    assertEquals(Rule.LAYOUT, assertThrows(DescriptionException.class, () -> Descriptions.read(both)).rule());
    // In the accepted form, the structure fault.
    byte[] structure = utf8("{\n  \"format\": \"x\"\n}\n");
    assertEquals(Rule.MISSING_MEMBER, assertThrows(DescriptionException.class, () -> Descriptions.read(structure)).rule());
    // A column counts bytes: "é" is two, so the space after the 1 is at column 10, not 9.
    Diagnostic column = assertThrows(DescriptionException.class, () -> Descriptions.read(utf8("{\n  \"é\": 1 \n}\n"))).diagnostic();
    assertEquals(Rule.LAYOUT, column.rule());
    assertEquals(2, column.line());
    assertEquals(10, column.column());
    assertEquals("\n}", column.expected());
  }

  @Test
  void camelCaseFormsAsTheFormatStatesThem() {
    assertEquals("userId", Names.camelCase("user_id"));
    assertEquals("userId", Names.camelCase("user__id"));
    assertEquals("item2", Names.camelCase("item_2"));
    assertEquals("item2", Names.camelCase("item2"));
    assertEquals("name", Names.camelCase("name_"));
    assertEquals("userid", Names.camelCase("userid"));
    assertEquals("aBC", Names.camelCase("a_b_c"));
    assertEquals("toString", Names.camelCase("to_string"));
    assertEquals("x", Names.camelCase("x"));
  }

  @Test
  void arbitraryBytesNeverCrashTheReaderOrTheFormatter() {
    Random random = new Random(20261220L);
    List<byte[]> seeds = Repository.names(Repository.CANONICAL.resolve("accept")).stream()
        .map(name -> Repository.bytes(Repository.CANONICAL.resolve("accept").resolve(name)))
        .toList();
    byte[] alphabet = utf8(" \t\n\r{}[]:,\"\\u0123456789abcdefABCDEF.-+eEtrufalsn");
    for (int round = 0; round < 3000; round += 1) {
      byte[] input;
      if (round % 3 == 0) {
        input = new byte[random.nextInt(64)];
        for (int i = 0; i < input.length; i += 1) {
          input[i] = random.nextDouble() < 0.7 ? alphabet[random.nextInt(alphabet.length)] : (byte) random.nextInt(256);
        }
      } else {
        input = seeds.get(random.nextInt(seeds.size())).clone();
        for (int edits = 1 + random.nextInt(4); edits > 0 && input.length > 0; edits -= 1) {
          int at = random.nextInt(input.length);
          int kind = random.nextInt(3);
          byte b = random.nextDouble() < 0.5 ? alphabet[random.nextInt(alphabet.length)] : (byte) random.nextInt(256);
          if (kind == 0) {
            input[at] = b;
          } else if (kind == 1) {
            byte[] shorter = new byte[input.length - 1];
            System.arraycopy(input, 0, shorter, 0, at);
            System.arraycopy(input, at + 1, shorter, at, input.length - at - 1);
            input = shorter;
          } else {
            byte[] longer = new byte[input.length + 1];
            System.arraycopy(input, 0, longer, 0, at);
            longer[at] = b;
            System.arraycopy(input, at, longer, at + 1, input.length - at);
            input = longer;
          }
        }
      }
      for (int run = 0; run < 2; run += 1) {
        try {
          if (run == 0) {
            Descriptions.read(input);
          } else {
            Descriptions.format(input);
          }
        } catch (DescriptionException expected) {
          // one diagnostic: the only way to refuse
        } catch (RuntimeException | StackOverflowError e) {
          fail("round " + round + ": " + e, e);
        }
      }
    }
    byte[] deep = utf8("[".repeat(100000));
    assertEquals(Rule.JSON_SYNTAX, assertThrows(DescriptionException.class, () -> Descriptions.read(deep)).rule());
  }
}
