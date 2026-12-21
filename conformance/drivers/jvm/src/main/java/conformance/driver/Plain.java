package conformance.driver;

import caravan.rpc.json.JsonValue;
import java.lang.reflect.InvocationTargetException;
import java.lang.reflect.Method;
import java.lang.reflect.RecordComponent;
import java.util.Base64;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/**
 * What a typed caller got, as the JSON a vector compares with: the values the generated bindings hold (records,
 * lists, maps, enums with a wire value, byte arrays, numbers) back to JSON. A value JSON cannot hold fails the
 * driver, and with it the run.
 */
final class Plain {
  private Plain() {}

  static JsonValue of(Object value) {
    if (value == null) {
      return JsonValue.NullValue.NULL;
    }
    if (value instanceof JsonValue json) {
      return json;
    }
    if (value instanceof Boolean b) {
      return JsonValue.BooleanValue.of(b);
    }
    if (value instanceof String s) {
      return new JsonValue.StringValue(s);
    }
    if (value instanceof Long || value instanceof Integer) {
      return JsonValue.NumberValue.of(((Number) value).longValue());
    }
    if (value instanceof Double d) {
      return JsonValue.NumberValue.of(d);
    }
    if (value instanceof byte[] bytes) {
      return new JsonValue.StringValue(Base64.getEncoder().encodeToString(bytes));
    }
    if (value instanceof List<?> list) {
      return new JsonValue.ArrayValue(list.stream().map(Plain::of).toList());
    }
    if (value instanceof Map<?, ?> map) {
      Map<String, JsonValue> members = new LinkedHashMap<>();
      for (Map.Entry<?, ?> entry : map.entrySet()) {
        members.put((String) entry.getKey(), of(entry.getValue()));
      }
      return new JsonValue.ObjectValue(members);
    }
    if (value instanceof Enum<?>) {
      return new JsonValue.StringValue((String) call(value, "wire"));
    }
    if (value.getClass().isRecord()) {
      Map<String, JsonValue> members = new LinkedHashMap<>();
      for (RecordComponent component : value.getClass().getRecordComponents()) {
        members.put(component.getName(), of(call(value, component.getAccessor())));
      }
      return new JsonValue.ObjectValue(members);
    }
    throw new IllegalArgumentException(value.getClass().getName() + " is a value JSON cannot hold");
  }

  private static Object call(Object target, String name) {
    try {
      return call(target, target.getClass().getMethod(name));
    } catch (NoSuchMethodException e) {
      throw new IllegalArgumentException(target.getClass().getName() + " has no " + name + "()", e);
    }
  }

  private static Object call(Object target, Method method) {
    try {
      return method.invoke(target);
    } catch (IllegalAccessException | InvocationTargetException e) {
      throw new IllegalArgumentException(method + " failed on " + target, e);
    }
  }
}
