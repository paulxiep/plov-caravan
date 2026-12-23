package caravan.rpc.internal.json;

import caravan.rpc.json.JsonValue;
import java.math.BigDecimal;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/**
 * One value of a JSON text as {@link JsonReader} read it, losing nothing a strict reader must
 * see: every member in file order, a repeated name included; a string's text with half of a
 * surrogate pair kept and marked; a number's token as written ({@code 7} is not {@code 7.0}); and
 * where each value stands, by byte offset and depth.
 *
 * <p>Every node records the offset of its first byte, the offset just after its last, and how
 * many arrays and objects hold it, itself included when it is one (the outermost object is 1).
 */
public sealed interface JsonNode {
  /** The offset of the value's first byte. */
  int start();

  /** The offset just after the value's last byte. */
  int end();

  /** How many arrays and objects hold the value, itself included when it is one. */
  int depth();

  /**
   * The value this node states. Call it only on a node that keeps the rules of
   * {@link JsonRules}: of two members with one name, the last would be kept.
   */
  JsonValue toValue();

  /** One member of an object: its name, the offset of its colon, and its value. */
  record Member(StringNode key, int colon, JsonNode value) {}

  /** An object, with every member in file order. */
  record ObjectNode(int start, int end, int depth, List<Member> members) implements JsonNode {
    public ObjectNode {
      members = List.copyOf(members);
    }

    /** The value of the first member called {@code name}, or null. */
    public JsonNode first(String name) {
      for (Member member : members) {
        if (member.key().value().equals(name)) {
          return member.value();
        }
      }
      return null;
    }

    @Override
    public JsonValue toValue() {
      Map<String, JsonValue> out = new LinkedHashMap<>();
      for (Member member : members) {
        out.put(member.key().value(), member.value().toValue());
      }
      return new JsonValue.ObjectValue(out);
    }
  }

  /** An array. */
  record ArrayNode(int start, int end, int depth, List<JsonNode> items) implements JsonNode {
    public ArrayNode {
      items = List.copyOf(items);
    }

    @Override
    public JsonValue toValue() {
      List<JsonValue> out = new ArrayList<>(items.size());
      for (JsonNode item : items) {
        out.add(item.toValue());
      }
      return new JsonValue.ArrayValue(out);
    }
  }

  /**
   * A string: {@code value} is its text with escapes resolved, which may hold half of a surrogate
   * pair ({@code lone} says whether it does); {@code raw} is the source text, quotes included.
   */
  record StringNode(int start, int end, int depth, String value, String raw, boolean lone) implements JsonNode {
    @Override
    public JsonValue toValue() {
      return new JsonValue.StringValue(value);
    }
  }

  /**
   * A number: {@code raw} is its token as written; {@code value} the IEEE-754 double nearest to
   * it, an infinity when the reader kept a token beyond the range of a double.
   */
  record NumberNode(int start, int end, int depth, String raw, double value) implements JsonNode {
    /** Whether the token has no fraction and no exponent: {@code 7}, not {@code 7.0} or {@code 7e0}. */
    public boolean isIntegerToken() {
      return NumberText.isIntegerToken(raw);
    }

    /**
     * The token's exact value.
     *
     * @throws NumberFormatException when the token's exponent lies outside the range of an
     *     {@code int}, as {@link BigDecimal} requires
     */
    public BigDecimal exact() {
      return new BigDecimal(raw);
    }

    @Override
    public JsonValue toValue() {
      // The reader keeps an out-of-range token only where no value is made of it (a request body); a description refuses it first.
      return JsonValue.NumberValue.parse(raw);
    }
  }

  /** {@code true}, {@code false} or {@code null}. */
  record LiteralNode(int start, int end, int depth, Literal literal) implements JsonNode {
    @Override
    public JsonValue toValue() {
      switch (literal) {
        case TRUE:
          return JsonValue.BooleanValue.TRUE;
        case FALSE:
          return JsonValue.BooleanValue.FALSE;
        default:
          return JsonValue.NullValue.NULL;
      }
    }
  }

  /** The three literal names. */
  enum Literal {
    TRUE("true"),
    FALSE("false"),
    NULL("null");

    private final String text;

    Literal(String text) {
      this.text = text;
    }

    /** The literal as JSON writes it. */
    public String text() {
      return text;
    }
  }
}
