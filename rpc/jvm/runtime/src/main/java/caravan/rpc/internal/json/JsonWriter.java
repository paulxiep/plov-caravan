package caravan.rpc.internal.json;

import caravan.rpc.json.JsonValue;
import java.nio.charset.StandardCharsets;
import java.util.Map;

/**
 * The compact writer: a value as one JSON text with no whitespace, members in the order the value
 * holds them, strings escaped as {@link JsonStrings#quote} escapes them and numbers spelled as
 * {@link NumberText#spell} spells them.
 *
 * <p>It writes nothing that breaks a rule of JSON text ({@code wire/wire-v2.md} §3): a name or a
 * string holding half of a surrogate pair, a value nested deeper than the limit, or a number that
 * is not finite is refused with {@link JsonWriteException}, and nothing is written.
 */
public final class JsonWriter {
  private JsonWriter() {}

  /** A value that cannot be written under the rules; the message says where and why. */
  public static final class JsonWriteException extends IllegalArgumentException {
    private static final long serialVersionUID = 1L;

    JsonWriteException(String message) {
      super(message);
    }
  }

  /** Where in a value the writer is: rendered only when it refuses something. */
  private record Path(Path parent, String segment) {
    static String render(Path at) {
      StringBuilder out = new StringBuilder();
      for (Path p = at; p != null; p = p.parent) {
        out.insert(0, p.segment);
      }
      return out.length() == 0 ? "the value" : "the value at " + out;
    }
  }

  /**
   * {@code value} as UTF-8 JSON text, its arrays and objects nesting at most {@code maxDepth}
   * deep, the outermost being 1.
   *
   * @throws JsonWriteException when the value breaks a rule
   */
  public static byte[] write(JsonValue value, int maxDepth) {
    StringBuilder out = new StringBuilder();
    append(out, value, 0, maxDepth, null);
    return out.toString().getBytes(StandardCharsets.UTF_8);
  }

  /**
   * {@code text} as a JSON string, refusing half of a surrogate pair.
   *
   * @throws JsonWriteException when {@code text} holds half of a surrogate pair
   */
  public static String string(String text) {
    StringBuilder out = new StringBuilder(text.length() + 2);
    appendString(out, text, null);
    return out.toString();
  }

  private static void append(StringBuilder out, JsonValue value, int outer, int maxDepth, Path at) {
    if (value instanceof JsonValue.NullValue) {
      out.append("null");
    } else if (value instanceof JsonValue.BooleanValue) {
      out.append(((JsonValue.BooleanValue) value).value() ? "true" : "false");
    } else if (value instanceof JsonValue.NumberValue) {
      double number = ((JsonValue.NumberValue) value).value();
      if (Double.isNaN(number) || Double.isInfinite(number)) {
        throw new JsonWriteException(Path.render(at) + " is a number that is not finite (" + number + ")");
      }
      out.append(NumberText.spell(number));
    } else if (value instanceof JsonValue.StringValue) {
      appendString(out, ((JsonValue.StringValue) value).value(), at);
    } else if (value instanceof JsonValue.ArrayValue) {
      enter(outer, maxDepth, at);
      out.append('[');
      int i = 0;
      for (JsonValue item : ((JsonValue.ArrayValue) value).items()) {
        if (i > 0) {
          out.append(',');
        }
        append(out, item, outer + 1, maxDepth, new Path(at, "[" + i + "]"));
        i += 1;
      }
      out.append(']');
    } else {
      enter(outer, maxDepth, at);
      out.append('{');
      boolean first = true;
      for (Map.Entry<String, JsonValue> member : ((JsonValue.ObjectValue) value).members().entrySet()) {
        if (!first) {
          out.append(',');
        }
        first = false;
        Path inner = new Path(at, "[" + JsonStrings.quote(member.getKey()) + "]");
        appendString(out, member.getKey(), inner);
        out.append(':');
        append(out, member.getValue(), outer + 1, maxDepth, inner);
      }
      out.append('}');
    }
  }

  private static void enter(int outer, int maxDepth, Path at) {
    if (outer + 1 > maxDepth) {
      throw new JsonWriteException(Path.render(at) + " nests deeper than " + maxDepth);
    }
  }

  private static void appendString(StringBuilder out, String text, Path at) {
    if (JsonStrings.hasLoneSurrogate(text)) {
      throw new JsonWriteException(Path.render(at) + " holds half of a surrogate pair");
    }
    JsonStrings.appendQuoted(out, text);
  }
}
