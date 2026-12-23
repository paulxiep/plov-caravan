package caravan.rpc.internal.codec;

import caravan.rpc.internal.codec.CodecFault.Path;
import caravan.rpc.internal.json.JsonNode;
import caravan.rpc.internal.json.JsonWriter;
import caravan.rpc.json.JsonValue;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/**
 * JSON of no declared type: the details of an error the method does not declare, which a caller
 * receives as they were sent and a provider sends as a {@link JsonValue}.
 */
public final class RawJson {
  private RawJson() {}

  /**
   * The value {@code node} states, keeping every rule of JSON text: no name given twice, no half
   * of a surrogate pair, every number finite.
   *
   * @throws CodecFault naming where a rule is broken
   */
  public static JsonValue decode(JsonNode node) {
    return decode(node, Path.child(null, "details"));
  }

  private static JsonValue decode(JsonNode node, Path at) {
    if (node instanceof JsonNode.LiteralNode || node instanceof JsonNode.StringNode && !((JsonNode.StringNode) node).lone()) {
      return node.toValue();
    }
    if (node instanceof JsonNode.StringNode) {
      throw ValueCodec.fault(at, "the string holds half of a surrogate pair");
    }
    if (node instanceof JsonNode.NumberNode) {
      if (!Double.isFinite(((JsonNode.NumberNode) node).value())) {
        throw ValueCodec.fault(at, "the number is outside the range of an IEEE-754 double");
      }
      return node.toValue();
    }
    if (node instanceof JsonNode.ArrayNode) {
      List<JsonValue> items = new ArrayList<>();
      List<JsonNode> nodes = ((JsonNode.ArrayNode) node).items();
      for (int i = 0; i < nodes.size(); i++) {
        items.add(decode(nodes.get(i), CodecFault.Path.index(at, i)));
      }
      return new JsonValue.ArrayValue(items);
    }
    Map<String, JsonValue> members = new LinkedHashMap<>();
    for (Map.Entry<String, JsonNode> member : ValueCodec.members((JsonNode.ObjectNode) node, at).entrySet()) {
      members.put(member.getKey(), decode(member.getValue(), CodecFault.Path.key(at, member.getKey())));
    }
    return new JsonValue.ObjectValue(members);
  }

  /**
   * {@code value} as JSON text, at nesting depth {@code depth} of a message.
   *
   * @throws CodecFault when the value breaks a rule of JSON text or nests too deep
   */
  public static String encode(JsonValue value, int depth) {
    try {
      return new String(JsonWriter.write(value, ValueCodec.MAX_NESTING - depth + 1), StandardCharsets.UTF_8);
    } catch (JsonWriter.JsonWriteException e) {
      throw ValueCodec.fault(Path.child(null, "details"), e.getMessage());
    }
  }
}
