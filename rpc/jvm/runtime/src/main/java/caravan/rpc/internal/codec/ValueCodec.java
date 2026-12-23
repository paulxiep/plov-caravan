package caravan.rpc.internal.codec;

import caravan.rpc.internal.codec.CodecFault.Path;
import caravan.rpc.internal.json.JsonNode;
import caravan.rpc.internal.json.JsonStrings;
import caravan.rpc.internal.json.NumberText;
import caravan.rpc.internal.json.RequestEnvelope;
import java.lang.invoke.MethodHandle;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.Collections;
import java.util.HashMap;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;

/**
 * The encoder and decoder of one type of the description ({@code wire/wire-v2.md} §3, {@code
 * wire/interface.md} §4, §5), between a value in Java (as the generated file types it) and JSON.
 *
 * <p>Encoding writes JSON text itself, refusing what the wire cannot carry: an integer beyond
 * ±(2^53−1), a number that is not finite, a string with half of a surrogate pair, a {@code null}
 * where the type allows none, a value of another class (a list or map built with unchecked
 * casts, say), a map holding two keys that spell one name (an {@code IdentityHashMap} can: names
 * are compared by their text), and nesting past 256. Decoding reads the reader's lossless tree, so
 * an integer is judged by its token and a repeated name is seen. A decoded list or map is
 * unmodifiable and may hold {@code null} where the type allows it.
 */
interface ValueCodec {
  /** Arrays and objects in a message nest at most this deep, the envelope being 1. */
  int MAX_NESTING = RequestEnvelope.MAX_DEPTH;

  /** The largest integer the wire carries: 2^53−1. */
  long MAX_SAFE = 9_007_199_254_740_991L;

  /** Writes {@code value} to {@code out}; {@code depth} is the nesting depth it is at, should it be an array or object. */
  void encode(Object value, StringBuilder out, Path at, int depth);

  /** The value {@code node} states. */
  Object decode(JsonNode node, Path at);

  static CodecFault fault(Path at, String reason) {
    return new CodecFault(at, reason);
  }

  /** How a message names a value of the wrong kind. */
  static String kindOf(Object value) {
    if (value == null) {
      return "null";
    }
    if (value instanceof byte[]) {
      return "a byte[]";
    }
    return "a " + value.getClass().getName();
  }

  static void enter(Path at, int depth) {
    if (depth > MAX_NESTING) {
      throw fault(at, "the value nests deeper than " + MAX_NESTING + " arrays and objects");
    }
  }

  // ----- scalars -----

  ValueCodec BOOLEAN = new ValueCodec() {
    @Override
    public void encode(Object value, StringBuilder out, Path at, int depth) {
      if (!(value instanceof Boolean)) {
        throw fault(at, "expected a boolean, got " + kindOf(value));
      }
      out.append(((Boolean) value) ? "true" : "false");
    }

    @Override
    public Object decode(JsonNode node, Path at) {
      if (node instanceof JsonNode.LiteralNode && ((JsonNode.LiteralNode) node).literal() != JsonNode.Literal.NULL) {
        return ((JsonNode.LiteralNode) node).literal() == JsonNode.Literal.TRUE;
      }
      throw fault(at, "expected a boolean");
    }
  };

  ValueCodec INTEGER = new ValueCodec() {
    @Override
    public void encode(Object value, StringBuilder out, Path at, int depth) {
      if (!(value instanceof Long) || (Long) value < -MAX_SAFE || (Long) value > MAX_SAFE) {
        throw fault(at, "expected an integer (a long) within ±" + MAX_SAFE + ", got " + (value instanceof Long ? value : kindOf(value)));
      }
      out.append((long) (Long) value);
    }

    @Override
    public Object decode(JsonNode node, Path at) {
      if (node instanceof JsonNode.NumberNode && ((JsonNode.NumberNode) node).isIntegerToken()) {
        String raw = ((JsonNode.NumberNode) node).raw();
        String digits = raw.startsWith("-") ? raw.substring(1) : raw;
        if (digits.length() <= 16) {
          long value = Long.parseLong(raw);
          if (Math.abs(value) <= MAX_SAFE) {
            return value;
          }
        }
      }
      throw fault(at, "expected an integer within ±" + MAX_SAFE);
    }
  };

  ValueCodec NUMBER = new ValueCodec() {
    @Override
    public void encode(Object value, StringBuilder out, Path at, int depth) {
      if (!(value instanceof Double) || !Double.isFinite((Double) value)) {
        throw fault(at, "expected a finite number (a double), got " + (value instanceof Double ? value : kindOf(value)));
      }
      double d = (Double) value;
      // Negative zero keeps its sign, as a reader reads it back.
      out.append(d == 0 && 1 / d < 0 ? "-0" : NumberText.spell(d));
    }

    @Override
    public Object decode(JsonNode node, Path at) {
      if (node instanceof JsonNode.NumberNode && Double.isFinite(((JsonNode.NumberNode) node).value())) {
        return ((JsonNode.NumberNode) node).value();
      }
      throw fault(at, "expected a finite number");
    }
  };

  ValueCodec STRING = new ValueCodec() {
    @Override
    public void encode(Object value, StringBuilder out, Path at, int depth) {
      if (!(value instanceof String)) {
        throw fault(at, "expected a string, got " + kindOf(value));
      }
      string((String) value, out, at);
    }

    @Override
    public Object decode(JsonNode node, Path at) {
      if (!(node instanceof JsonNode.StringNode)) {
        throw fault(at, "expected a string");
      }
      JsonNode.StringNode string = (JsonNode.StringNode) node;
      if (string.lone()) {
        throw fault(at, "the string holds half of a surrogate pair");
      }
      return string.value();
    }
  };

  ValueCodec BYTES = new ValueCodec() {
    @Override
    public void encode(Object value, StringBuilder out, Path at, int depth) {
      if (!(value instanceof byte[])) {
        throw fault(at, "expected bytes (a byte[]), got " + kindOf(value));
      }
      out.append('"').append(java.util.Base64.getEncoder().encodeToString((byte[]) value)).append('"');
    }

    @Override
    public Object decode(JsonNode node, Path at) {
      byte[] bytes = node instanceof JsonNode.StringNode ? Base64Text.decode(((JsonNode.StringNode) node).value()) : null;
      if (bytes == null) {
        throw fault(at, "expected bytes: padded standard base64 with zero pad bits");
      }
      return bytes;
    }
  };

  /** Writes {@code text} as a JSON string, refusing half of a surrogate pair. */
  static void string(String text, StringBuilder out, Path at) {
    if (JsonStrings.hasLoneSurrogate(text)) {
      throw fault(at, "the string holds half of a surrogate pair");
    }
    JsonStrings.appendQuoted(out, text);
  }

  // ----- null -----

  /** {@code inner}, with {@code null} allowed or refused. */
  static ValueCodec nullable(ValueCodec inner, boolean allowsNull) {
    return new ValueCodec() {
      @Override
      public void encode(Object value, StringBuilder out, Path at, int depth) {
        if (value == null) {
          if (!allowsNull) {
            throw fault(at, "null is not allowed here");
          }
          out.append("null");
          return;
        }
        inner.encode(value, out, at, depth);
      }

      @Override
      public Object decode(JsonNode node, Path at) {
        if (node instanceof JsonNode.LiteralNode && ((JsonNode.LiteralNode) node).literal() == JsonNode.Literal.NULL) {
          if (!allowsNull) {
            throw fault(at, "null is not allowed here");
          }
          return null;
        }
        return inner.decode(node, at);
      }
    };
  }

  // ----- lists and maps -----

  static ValueCodec list(ValueCodec items) {
    return new ValueCodec() {
      @Override
      public void encode(Object value, StringBuilder out, Path at, int depth) {
        if (!(value instanceof List)) {
          throw fault(at, "expected a java.util.List, got " + kindOf(value));
        }
        enter(at, depth);
        out.append('[');
        int i = 0;
        for (Object item : (List<?>) value) {
          if (i > 0) {
            out.append(',');
          }
          items.encode(item, out, Path.index(at, i), depth + 1);
          i++;
        }
        out.append(']');
      }

      @Override
      public Object decode(JsonNode node, Path at) {
        if (!(node instanceof JsonNode.ArrayNode)) {
          throw fault(at, "expected an array");
        }
        List<JsonNode> nodes = ((JsonNode.ArrayNode) node).items();
        Object[] out = new Object[nodes.size()];
        for (int i = 0; i < out.length; i++) {
          out[i] = items.decode(nodes.get(i), Path.index(at, i));
        }
        return Collections.unmodifiableList(Arrays.asList(out));
      }
    };
  }

  /** The members of an object node by name, in order; a repeated name or one with half of a surrogate pair is refused. */
  static Map<String, JsonNode> members(JsonNode.ObjectNode node, Path at) {
    Map<String, JsonNode> out = new LinkedHashMap<>();
    for (JsonNode.Member member : node.members()) {
      if (member.key().lone()) {
        throw fault(Path.key(at, member.key().value()), "the name holds half of a surrogate pair");
      }
      if (out.put(member.key().value(), member.value()) != null) {
        throw fault(at, "the name " + JsonStrings.quote(member.key().value()) + " is given twice");
      }
    }
    return out;
  }

  static ValueCodec map(ValueCodec values) {
    return new ValueCodec() {
      @Override
      public void encode(Object value, StringBuilder out, Path at, int depth) {
        if (!(value instanceof Map)) {
          throw fault(at, "expected a java.util.Map, got " + kindOf(value));
        }
        enter(at, depth);
        out.append('{');
        boolean first = true;
        // Names are unique by their text, whatever the map's own idea of a key is: an
        // IdentityHashMap or a map with its own comparator can hold two keys that spell one name.
        Set<String> seen = new HashSet<>();
        for (Map.Entry<?, ?> entry : ((Map<?, ?>) value).entrySet()) {
          if (!(entry.getKey() instanceof String)) {
            throw fault(at, "a map's key is " + kindOf(entry.getKey()) + ", not a string");
          }
          String key = (String) entry.getKey();
          if (!seen.add(key)) {
            throw fault(at, "the name " + JsonStrings.quote(key) + " is given twice");
          }
          Path where = Path.key(at, key);
          if (!first) {
            out.append(',');
          }
          first = false;
          string(key, out, where);
          out.append(':');
          values.encode(entry.getValue(), out, where, depth + 1);
        }
        out.append('}');
      }

      @Override
      public Object decode(JsonNode node, Path at) {
        if (!(node instanceof JsonNode.ObjectNode)) {
          throw fault(at, "expected an object");
        }
        Map<String, Object> out = new LinkedHashMap<>();
        for (Map.Entry<String, JsonNode> member : members((JsonNode.ObjectNode) node, at).entrySet()) {
          out.put(member.getKey(), values.decode(member.getValue(), Path.key(at, member.getKey())));
        }
        return Collections.unmodifiableMap(out);
      }
    };
  }

  // ----- named types -----

  /** One field of a struct: its wire name, whether it is required, its codec and its record accessor. */
  record Field(String wire, boolean required, ValueCodec codec, MethodHandle accessor) {}

  /**
   * A struct as its generated record: {@code fields} in the description's order, which is the
   * record's component order; {@code constructor} makes the record from its values in that
   * order. An omittable field that holds {@code null} is left out on the wire.
   */
  static ValueCodec struct(Class<?> record, List<Field> fields, Invoke.Maker constructor) {
    Map<String, Integer> byWire = new HashMap<>();
    for (int i = 0; i < fields.size(); i++) {
      byWire.put(fields.get(i).wire(), i);
    }
    return new ValueCodec() {
      @Override
      public void encode(Object value, StringBuilder out, Path at, int depth) {
        if (value == null || value.getClass() != record) {
          throw fault(at, "expected a " + record.getName() + ", got " + kindOf(value));
        }
        enter(at, depth);
        out.append('{');
        boolean first = true;
        for (Field field : fields) {
          Object v = Invoke.get(field.accessor(), value);
          Path where = Path.child(at, field.wire());
          if (v == null && !field.required()) {
            continue;
          }
          if (!first) {
            out.append(',');
          }
          first = false;
          JsonStrings.appendQuoted(out, field.wire());
          out.append(':');
          field.codec().encode(v, out, where, depth + 1);
        }
        out.append('}');
      }

      @Override
      public Object decode(JsonNode node, Path at) {
        if (!(node instanceof JsonNode.ObjectNode)) {
          throw fault(at, "expected an object");
        }
        Map<String, JsonNode> given = members((JsonNode.ObjectNode) node, at);
        for (String name : given.keySet()) {
          if (!byWire.containsKey(name)) {
            throw fault(at, "unknown field " + JsonStrings.quote(name));
          }
        }
        Object[] values = new Object[fields.size()];
        for (int i = 0; i < values.length; i++) {
          Field field = fields.get(i);
          JsonNode v = given.get(field.wire());
          Path where = Path.child(at, field.wire());
          if (v == null) {
            if (field.required()) {
              throw fault(where, "a required field is missing");
            }
            continue;
          }
          values[i] = field.codec().decode(v, where);
        }
        return constructor.make(values);
      }
    };
  }

  /** An enum as its generated class: each constant and its wire value. */
  static ValueCodec enumeration(Class<?> type, Map<Object, String> wireOf) {
    Map<String, Object> byWire = new HashMap<>();
    for (Map.Entry<Object, String> entry : wireOf.entrySet()) {
      byWire.put(entry.getValue(), entry.getKey());
    }
    List<String> sorted = new ArrayList<>(byWire.keySet());
    Collections.sort(sorted);
    StringBuilder expected = new StringBuilder("one of ");
    for (int i = 0; i < sorted.size(); i++) {
      expected.append(i == 0 ? "" : ", ").append(JsonStrings.quote(sorted.get(i)));
    }
    return new ValueCodec() {
      @Override
      public void encode(Object value, StringBuilder out, Path at, int depth) {
        String wire = value == null ? null : wireOf.get(value);
        if (wire == null) {
          throw fault(at, "expected a constant of " + type.getName() + ", got " + kindOf(value));
        }
        JsonStrings.appendQuoted(out, wire);
      }

      @Override
      public Object decode(JsonNode node, Path at) {
        Object constant = node instanceof JsonNode.StringNode ? byWire.get(((JsonNode.StringNode) node).value()) : null;
        if (constant == null) {
          throw fault(at, "expected " + expected);
        }
        return constant;
      }
    };
  }

  /** A codec filled in later: a named type registered before its fields compile, so a type that holds itself finds it. */
  final class Deferred implements ValueCodec {
    ValueCodec target;

    @Override
    public void encode(Object value, StringBuilder out, Path at, int depth) {
      target.encode(value, out, at, depth);
    }

    @Override
    public Object decode(JsonNode node, Path at) {
      return target.decode(node, at);
    }
  }
}
