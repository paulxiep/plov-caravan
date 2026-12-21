package conformance.driver;

import caravan.rpc.json.JsonValue;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/** One {@code call} vector, as the driver protocol gives it (wire/wire-v2.md §7). */
record Vector(
    String id, String method, Map<String, JsonValue> args, String token, long timeoutMs, String traceparent, String tracestate, boolean peerFault, boolean forwardPeer) {
  private static final long DEFAULT_TIMEOUT_MS = 30000;

  /** The vector in {@code json}, its omitted arguments already left out. */
  static Vector of(JsonValue.ObjectValue json) {
    Map<String, JsonValue> args = new LinkedHashMap<>();
    if (json.members().get("args") instanceof JsonValue.ObjectValue given) {
      args.putAll(given.members());
    }
    if (json.members().get("omit_args") instanceof JsonValue.ArrayValue omitted) {
      for (JsonValue name : omitted.items()) {
        args.remove(((JsonValue.StringValue) name).value());
      }
    }
    long timeout = json.members().get("timeout_ms") instanceof JsonValue.NumberValue n && n.value() > 0 ? (long) n.value() : DEFAULT_TIMEOUT_MS;
    JsonValue.ObjectValue trace = json.members().get("trace") instanceof JsonValue.ObjectValue t ? t : null;
    return new Vector(
        string(json, "id"),
        string(json, "method"),
        args,
        json.members().get("token") instanceof JsonValue.StringValue s ? s.value() : null,
        timeout,
        trace == null ? "" : orEmpty(trace, "traceparent"),
        trace == null ? "" : orEmpty(trace, "tracestate"),
        json.members().get("peer_fault") != null && !(json.members().get("peer_fault") instanceof JsonValue.NullValue),
        JsonValue.BooleanValue.TRUE.equals(json.members().get("requires_forward_peer")));
  }

  /** The call vectors of a suite file, in file order. */
  static List<Vector> calls(JsonValue.ObjectValue suite) {
    return ((JsonValue.ArrayValue) suite.members().get("vectors"))
        .items().stream()
            .map(JsonValue.ObjectValue.class::cast)
            .filter(v -> "call".equals(string(v, "kind")))
            .map(Vector::of)
            .toList();
  }

  private static String string(JsonValue.ObjectValue object, String name) {
    return object.members().get(name) instanceof JsonValue.StringValue s ? s.value() : null;
  }

  private static String orEmpty(JsonValue.ObjectValue object, String name) {
    String value = string(object, name);
    return value == null ? "" : value;
  }
}
