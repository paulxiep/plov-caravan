package conformance.driver;

import caravan.rpc.json.JsonValue;
import java.util.ArrayList;
import java.util.Base64;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.function.Function;

/** The typed values of a vector's arguments: what a caller's author would pass, read from the vector's JSON. */
final class Arguments {
  private final Map<String, JsonValue> args;

  Arguments(Map<String, JsonValue> args) {
    this.args = args;
  }

  boolean has(String name) {
    return args.containsKey(name);
  }

  private JsonValue get(String name) {
    JsonValue value = args.get(name);
    if (value == null) {
      throw new IllegalArgumentException("the vector gives no argument " + name);
    }
    return value;
  }

  String string(String name) {
    return get(name) instanceof JsonValue.StringValue s ? s.value() : fail(name, "a string");
  }

  /** A string, or null: the argument is nullable. */
  String nullableString(String name) {
    return get(name) instanceof JsonValue.NullValue ? null : string(name);
  }

  long integer(String name) {
    return integer(name, get(name));
  }

  double number(String name) {
    return get(name) instanceof JsonValue.NumberValue n ? n.value() : fail(name, "a number");
  }

  boolean flag(String name) {
    return get(name) instanceof JsonValue.BooleanValue b ? b.value() : fail(name, "a boolean");
  }

  byte[] bytes(String name) {
    return Base64.getDecoder().decode(string(name));
  }

  List<String> strings(String name) {
    return list(name, item -> item instanceof JsonValue.StringValue s ? s.value() : fail(name, "a string item"));
  }

  Map<String, Long> counts(String name) {
    Map<String, Long> out = new LinkedHashMap<>();
    if (!(get(name) instanceof JsonValue.ObjectValue o)) {
      return fail(name, "an object");
    }
    o.members().forEach((key, value) -> out.put(key, integer(name, value)));
    return out;
  }

  /** The record of a struct argument, as an object of its own. */
  Arguments object(String name) {
    return get(name) instanceof JsonValue.ObjectValue o ? new Arguments(o.members()) : fail(name, "an object");
  }

  private <T> List<T> list(String name, Function<JsonValue, T> item) {
    if (!(get(name) instanceof JsonValue.ArrayValue a)) {
      return fail(name, "an array");
    }
    List<T> out = new ArrayList<>();
    a.items().forEach(i -> out.add(item.apply(i)));
    return out;
  }

  private static long integer(String name, JsonValue value) {
    if (value instanceof JsonValue.NumberValue n && n.text().matches("-?(0|[1-9][0-9]*)")) {
      return Long.parseLong(n.text());
    }
    return fail(name, "an integer");
  }

  private static <T> T fail(String name, String what) {
    throw new IllegalArgumentException("argument " + name + " is not " + what);
  }
}
