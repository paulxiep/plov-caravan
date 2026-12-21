package caravan.rpc;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import caravan.rpc.internal.codec.CodecFault;
import caravan.rpc.internal.codec.MethodCodec;
import caravan.rpc.internal.codec.WagonCodec;
import caravan.rpc.internal.json.JsonNode;
import caravan.rpc.internal.json.JsonReader;
import caravan.rpc.internal.json.RequestEnvelope;
import fixtures.comments.Comments;
import fixtures.conformance.Conformance;
import fixtures.nesting.Sample;
import fixtures.types.Types;
import java.lang.invoke.MethodHandles;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import org.junit.jupiter.api.Test;

/**
 * The value codec over generated files: every binding's codec is built and checked against its
 * file when the file is first used; values go to JSON and back for the whole type model; the
 * nesting bound is the text's; a declared error is decoded only when its details fit; and a file
 * that does not match its description is refused, saying to generate it again.
 */
class CodecTest {
  private static JsonNode node(String text) {
    return ((JsonReader.Parsed) JsonReader.parse(text.getBytes(StandardCharsets.UTF_8), new JsonReader.Options(0, 256, JsonReader.OutOfRange.KEEP))).value();
  }

  private static Object decodeArgs(MethodCodec method, byte[] body) {
    return method.decodeArguments(((RequestEnvelope.Arguments) RequestEnvelope.read(body)).args());
  }

  @Test
  void everyTestBindingBuildsItsCodec() {
    List<Caller<?, ?>> handles = List.of(Conformance.WAGON, Comments.WAGON, Types.WAGON, Sample.WAGON);
    List<String> loaded = new ArrayList<>();
    for (Caller<?, ?> handle : handles) {
      loaded.add(handle.identity() + " " + handle.codec.methods().keySet());
    }
    System.out.println("codec: bindings loaded: " + loaded);
    assertEquals(4, loaded.size());
    assertFalse(Sample.WAGON instanceof Wagon, "the nesting binding is a caller binding");
  }

  @Test
  void everyKindGoesToJsonAndBack() {
    MethodCodec all = Types.WAGON.codec.method("all");
    Types.Node leaf = new Types.Node(List.of(), Types.Kind.LEAF, "leaf", null, 0.25);
    Types.Node tree = new Types.Node(List.of(leaf, leaf), Types.Kind.fromWire("branch-node").orElseThrow(), "root", leaf, null);
    Types.AllArgs args = Types.AllArgs.of(true, -9007199254740991L, 1e21, "a\"b\\\u00e9\ud83d\ude00\u0000", new byte[] {0, -1, 2}, false, 9007199254740991L, -0.0,
        "", new byte[0], java.util.Arrays.asList(1L, null, 3L), Map.of("k", List.of(tree)), tree)
        .withDFlag(false).withDMaybeSet(null).withDKind(Types.Kind.LEAF).withDNode(leaf).withDBlob(new byte[] {7});
    byte[] first = all.encodeRequest(args);
    Object decoded = decodeArgs(all, first);
    assertArrayEquals(first, all.encodeRequest(decoded), new String(first, StandardCharsets.UTF_8));
    String text = new String(first, StandardCharsets.UTF_8);
    assertTrue(text.contains("\"ratio\":1e+21"), text);
    assertTrue(text.contains("\"maybe_ratio\":-0"), text);
    assertTrue(text.contains("\"blob\":\"AP8C\""), text);
    assertTrue(text.contains("\"d_maybe_set\":null"), text);
    assertFalse(text.contains("\"d_count\""), "a parameter left out is not sent: " + text);
    // Results too, a list of maps of numbers.
    String result = all.encodeResult(List.of(Map.of("x", 0.1), Map.of()));
    assertEquals("[{\"x\":0.1},{}]", result);
    assertEquals(List.of(Map.of("x", 0.1), Map.of()), all.decodeResult(node(result)));
  }

  @Test
  void decodedCollectionsCannotBeChanged() {
    MethodCodec all = Types.WAGON.codec.method("all");
    Types.AllArgs decoded = (Types.AllArgs) decodeArgs(all, all.encodeRequest(Types.AllArgs.of(true, 1, 1, "t", new byte[0], null, null, null, null, null,
        new ArrayList<>(List.of(1L)), null, null)));
    assertThrows(UnsupportedOperationException.class, () -> decoded.list().add(2L));
  }

  @Test
  void theNestingBoundIsTheTexts() {
    MethodCodec thread = Comments.WAGON.codec.method("get_thread");
    // The deepest chain of replies a result can hold: an answer nests at most 256 deep.
    int deepest = 0;
    for (int depth = 1; depth < 300; depth++) {
      try {
        thread.encodeResult(chain(depth));
        deepest = depth;
      } catch (CodecFault fault) {
        assertTrue(fault.getMessage().contains("nests deeper than 256"), fault.getMessage());
        break;
      }
    }
    String answer = "{\"ok\":true,\"result\":" + thread.encodeResult(chain(deepest)) + "}";
    assertTrue(JsonReader.parse(answer.getBytes(StandardCharsets.UTF_8), 256) instanceof JsonReader.Parsed, "the deepest result is valid text");
    // A reply more is two levels more (an object and its array of replies): past the bound.
    int nesting = nesting(answer);
    assertTrue(nesting <= 256 && nesting + 2 > 256, "the deepest answer nests " + nesting + " deep");
    Comments.Comment decoded = (Comments.Comment) thread.decodeResult(node(thread.encodeResult(chain(deepest))));
    int levels = 1;
    for (Comments.Comment c = decoded; !c.replies().isEmpty(); c = c.replies().get(0)) {
      levels++;
    }
    assertEquals(deepest, levels);
    System.out.println("codec: a chain of " + deepest + " replies is the deepest result; one more is refused");
  }

  /** How deep the arrays and objects of {@code text} nest (no string in it holds a bracket). */
  private static int nesting(String text) {
    int depth = 0;
    int most = 0;
    for (char c : text.toCharArray()) {
      if (c == '{' || c == '[') {
        most = Math.max(most, ++depth);
      } else if (c == '}' || c == ']') {
        depth--;
      }
    }
    return most;
  }

  private static Comments.Comment chain(int depth) {
    Comments.Comment c = new Comments.Comment("b", null, "id", null, List.of(), Comments.Status.VISIBLE);
    for (int i = 1; i < depth; i++) {
      c = new Comments.Comment("b", null, "id" + i, "p", List.of(c), Comments.Status.HIDDEN);
    }
    return c;
  }

  @Test
  void aDeclaredErrorIsDecodedOnlyWhenItsDetailsFit() {
    WagonCodec codec = Conformance.WAGON.codec;
    Optional<RpcDeclaredError> fits = codec.declaredError("CardDeclined", "m", node("{\"field\":\"amount\",\"retryable\":true}"));
    assertTrue(fits.isPresent());
    assertEquals(new Conformance.CardDeclinedDetails("amount", true), ((Conformance.CardDeclined) fits.get()).details());
    assertEquals("m", fits.get().getMessage());
    assertTrue(codec.declaredError("CardDeclined", "m", null).isEmpty(), "details required and absent");
    assertTrue(codec.declaredError("CardDeclined", "m", node("{\"field\":\"amount\"}")).isEmpty(), "a required field missing");
    assertTrue(codec.declaredError("CardDeclined", "m", node("{\"field\":\"amount\",\"retryable\":true,\"x\":1}")).isEmpty(), "an unknown field");
    assertTrue(codec.declaredError("LimitExceeded", "m", null).isPresent());
    assertTrue(codec.declaredError("LimitExceeded", "m", node("null")).isPresent(), "null details are no details");
    assertTrue(codec.declaredError("LimitExceeded", "m", node("{}")).isEmpty(), "details where none are declared");
    assertTrue(codec.declaredError("Unknown", "m", null).isEmpty());
    assertEquals("{\"field\":\"amount\",\"retryable\":false}", codec.encodeDetails(new Conformance.CardDeclined("m", new Conformance.CardDeclinedDetails("amount",
        false))));
  }

  @Test
  void aFileThatDoesNotMatchItsDescriptionIsRefused() {
    caravan.rpc.description.ReadDescription read = Conformance.WAGON.description();
    IllegalStateException count = assertThrows(IllegalStateException.class, () -> new WagonCodec(read, MethodHandles.lookup(), new Class<?>[0]));
    assertTrue(count.getMessage().endsWith("generate the file again"), count.getMessage());
    // The right number of classes in the wrong order.
    List<Class<?>> types = new ArrayList<>(List.of(Conformance.AsyncEchoArgs.class, Conformance.EchoBytesArgs.class, Conformance.EchoCollectionsArgs.class,
        Conformance.EchoOptionalArgs.class, Conformance.EchoScalarsArgs.class, Conformance.EchoTraceArgs.class, Conformance.FailLogicalArgs.class,
        Conformance.PingArgs.class, Conformance.BinaryRecord.class, Conformance.CardDeclinedDetails.class, Conformance.EchoCollections.class,
        Conformance.EchoOptional.class, Conformance.EchoScalars.class, Conformance.ForwardedTrace.class, Conformance.Mode.class, Conformance.TraceReport.class,
        Conformance.CardDeclined.class, Conformance.LimitExceeded.class));
    java.util.Collections.swap(types, 9, 10);
    IllegalStateException order = assertThrows(IllegalStateException.class, () -> new WagonCodec(read, MethodHandles.lookup(), types.toArray(new Class<?>[0])));
    assertTrue(order.getMessage().endsWith("generate the file again"), order.getMessage());
  }
}
