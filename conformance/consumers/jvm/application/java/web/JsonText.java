package web;

import caravan.rpc.json.JsonValue;
import java.util.Map;

/** The text of a JSON value. The SDK's value model is public, its writer is not, so an application brings its own. */
final class JsonText {
  private JsonText() {}

  static String of(JsonValue value) {
    StringBuilder out = new StringBuilder();
    write(out, value);
    return out.toString();
  }

  private static void write(StringBuilder out, JsonValue value) {
    if (value instanceof JsonValue.ObjectValue object) {
      String separator = "";
      out.append('{');
      for (Map.Entry<String, JsonValue> member : object.members().entrySet()) {
        out.append(separator);
        quote(out, member.getKey());
        out.append(':');
        write(out, member.getValue());
        separator = ",";
      }
      out.append('}');
    } else if (value instanceof JsonValue.ArrayValue array) {
      String separator = "";
      out.append('[');
      for (JsonValue item : array.items()) {
        out.append(separator);
        write(out, item);
        separator = ",";
      }
      out.append(']');
    } else if (value instanceof JsonValue.StringValue string) {
      quote(out, string.value());
    } else if (value instanceof JsonValue.NumberValue number) {
      out.append(number.text());
    } else if (value instanceof JsonValue.BooleanValue bool) {
      out.append(bool.value());
    } else {
      out.append("null");
    }
  }

  private static void quote(StringBuilder out, String text) {
    out.append('"');
    for (int i = 0; i < text.length(); i++) {
      char c = text.charAt(i);
      if (c == '"' || c == '\\') {
        out.append('\\').append(c);
      } else if (c < 0x20 || Character.isSurrogate(c)) {
        // Surrogates are escaped too: half of a pair has no UTF-8 form, and a whole pair reads back the same.
        out.append(String.format("\\u%04x", (int) c));
      } else {
        out.append(c);
      }
    }
    out.append('"');
  }
}
