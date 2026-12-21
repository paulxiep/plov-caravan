package conformance.driver;

import caravan.rpc.json.JsonValue;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/**
 * JSON text to and from the SDK's public value model. The SDK reads and writes JSON text inside itself, and
 * an application brings its own library for the files it reads; this driver's few lines do the same for the
 * vector file and for what it prints, keeping every number as written.
 */
final class Json {
  private Json() {}

  /** The value {@code text} holds. */
  static JsonValue parse(String text) {
    Reader reader = new Reader(text);
    JsonValue value = reader.value();
    reader.skipSpace();
    if (reader.at != text.length()) {
      throw reader.fail("text after the value");
    }
    return value;
  }

  /** {@code value} as one line of JSON text. */
  static String write(JsonValue value) {
    StringBuilder out = new StringBuilder();
    write(value, out);
    return out.toString();
  }

  private static void write(JsonValue value, StringBuilder out) {
    if (value instanceof JsonValue.NullValue) {
      out.append("null");
    } else if (value instanceof JsonValue.BooleanValue b) {
      out.append(b.value());
    } else if (value instanceof JsonValue.NumberValue n) {
      out.append(n.text());
    } else if (value instanceof JsonValue.StringValue s) {
      string(s.value(), out);
    } else if (value instanceof JsonValue.ArrayValue a) {
      out.append('[');
      String sep = "";
      for (JsonValue item : a.items()) {
        out.append(sep);
        write(item, out);
        sep = ",";
      }
      out.append(']');
    } else if (value instanceof JsonValue.ObjectValue o) {
      out.append('{');
      String sep = "";
      for (Map.Entry<String, JsonValue> member : o.members().entrySet()) {
        out.append(sep);
        string(member.getKey(), out);
        out.append(':');
        write(member.getValue(), out);
        sep = ",";
      }
      out.append('}');
    } else {
      throw new IllegalArgumentException("not a JSON value: " + value);
    }
  }

  private static void string(String text, StringBuilder out) {
    out.append('"');
    for (int i = 0; i < text.length(); i++) {
      char c = text.charAt(i);
      switch (c) {
        case '"' -> out.append("\\\"");
        case '\\' -> out.append("\\\\");
        case '\n' -> out.append("\\n");
        case '\r' -> out.append("\\r");
        case '\t' -> out.append("\\t");
        default -> {
          if (c < 0x20) {
            out.append(String.format("\\u%04x", (int) c));
          } else {
            out.append(c);
          }
        }
      }
    }
    out.append('"');
  }

  private static final class Reader {
    private final String text;
    private int at;

    Reader(String text) {
      this.text = text;
    }

    IllegalArgumentException fail(String what) {
      return new IllegalArgumentException("JSON: " + what + " at offset " + at);
    }

    void skipSpace() {
      while (at < text.length() && (text.charAt(at) == ' ' || text.charAt(at) == '\n' || text.charAt(at) == '\r' || text.charAt(at) == '\t')) {
        at++;
      }
    }

    JsonValue value() {
      skipSpace();
      if (at >= text.length()) {
        throw fail("the text ends");
      }
      char c = text.charAt(at);
      switch (c) {
        case '{':
          return object();
        case '[':
          return array();
        case '"':
          return new JsonValue.StringValue(string());
        case 't':
          return literal("true", JsonValue.BooleanValue.TRUE);
        case 'f':
          return literal("false", JsonValue.BooleanValue.FALSE);
        case 'n':
          return literal("null", JsonValue.NullValue.NULL);
        default:
          return number();
      }
    }

    private JsonValue literal(String word, JsonValue value) {
      if (!text.startsWith(word, at)) {
        throw fail("not a value");
      }
      at += word.length();
      return value;
    }

    private JsonValue number() {
      int start = at;
      while (at < text.length() && "+-0123456789.eE".indexOf(text.charAt(at)) >= 0) {
        at++;
      }
      if (start == at) {
        throw fail("not a value");
      }
      return JsonValue.NumberValue.parse(text.substring(start, at));
    }

    private JsonValue array() {
      at++;
      List<JsonValue> items = new ArrayList<>();
      skipSpace();
      if (text.charAt(at) == ']') {
        at++;
        return new JsonValue.ArrayValue(items);
      }
      while (true) {
        items.add(value());
        skipSpace();
        char c = text.charAt(at++);
        if (c == ']') {
          return new JsonValue.ArrayValue(items);
        }
        if (c != ',') {
          at--;
          throw fail("expected , or ]");
        }
      }
    }

    private JsonValue object() {
      at++;
      Map<String, JsonValue> members = new LinkedHashMap<>();
      skipSpace();
      if (text.charAt(at) == '}') {
        at++;
        return new JsonValue.ObjectValue(members);
      }
      while (true) {
        skipSpace();
        if (text.charAt(at) != '"') {
          throw fail("expected a name");
        }
        String name = string();
        skipSpace();
        if (text.charAt(at++) != ':') {
          at--;
          throw fail("expected :");
        }
        if (members.put(name, value()) != null) {
          throw fail("repeated name " + name);
        }
        skipSpace();
        char c = text.charAt(at++);
        if (c == '}') {
          return new JsonValue.ObjectValue(members);
        }
        if (c != ',') {
          at--;
          throw fail("expected , or }");
        }
      }
    }

    private String string() {
      at++;
      StringBuilder out = new StringBuilder();
      while (true) {
        if (at >= text.length()) {
          throw fail("an unterminated string");
        }
        char c = text.charAt(at++);
        if (c == '"') {
          return out.toString();
        }
        if (c != '\\') {
          out.append(c);
          continue;
        }
        char e = text.charAt(at++);
        switch (e) {
          case '"', '\\', '/' -> out.append(e);
          case 'b' -> out.append('\b');
          case 'f' -> out.append('\f');
          case 'n' -> out.append('\n');
          case 'r' -> out.append('\r');
          case 't' -> out.append('\t');
          case 'u' -> {
            out.append((char) Integer.parseInt(text.substring(at, at + 4), 16));
            at += 4;
          }
          default -> throw fail("an unknown escape");
        }
      }
    }
  }
}
