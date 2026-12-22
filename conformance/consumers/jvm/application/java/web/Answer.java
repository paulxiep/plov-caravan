package web;

import caravan.rpc.json.JsonValue;
import java.util.Map;

/** An HTTP answer: a status and a JSON object, its fields in the order given. */
public record Answer(int status, JsonValue.ObjectValue body) {
  public static Answer of(int status, Map<String, JsonValue> fields) {
    return new Answer(status, new JsonValue.ObjectValue(fields));
  }

  /** The answer {@code {"error": …}}. */
  public static Answer error(int status, String error) {
    return of(status, Map.of("error", new JsonValue.StringValue(error)));
  }
}
