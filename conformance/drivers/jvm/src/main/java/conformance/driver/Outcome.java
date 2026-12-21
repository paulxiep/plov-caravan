package conformance.driver;

import caravan.rpc.RpcAuthError;
import caravan.rpc.RpcContractError;
import caravan.rpc.RpcDeclaredError;
import caravan.rpc.RpcError;
import caravan.rpc.RpcRemoteError;
import caravan.rpc.RpcTransportError;
import caravan.rpc.json.JsonValue;
import java.util.LinkedHashMap;
import java.util.Map;

/** What a call came to, as the one line of JSON the driver protocol prints for it (wire/wire-v2.md §7). */
final class Outcome {
  private Outcome() {}

  /** A call that answered: {@code result} is what the typed caller returned. */
  static JsonValue ok(String id, Object result) {
    Map<String, JsonValue> line = new LinkedHashMap<>();
    line.put("id", new JsonValue.StringValue(id));
    line.put("outcome", new JsonValue.StringValue("ok"));
    line.put("result", Plain.of(result));
    return new JsonValue.ObjectValue(line);
  }

  /**
   * A call that threw. A logical error is {@code remote}, and {@code declared} says whether the caller
   * received the error its description declares or the generic one; the other errors are told apart by
   * their type, as an author's {@code catch} would.
   */
  static JsonValue failed(String id, Throwable thrown) {
    Throwable error = RpcError.unwrap(thrown);
    if (error instanceof RpcRemoteError remote) {
      JsonValue details = remote.details() == null ? JsonValue.NullValue.NULL : Plain.of(remote.details());
      Map<String, JsonValue> line = error(id, "remote", 200, remote.code(), remote.getMessage());
      line.put("details", details);
      line.put("declared", JsonValue.BooleanValue.of(error instanceof RpcDeclaredError));
      return new JsonValue.ObjectValue(line);
    }
    if (error instanceof RpcAuthError auth) {
      return new JsonValue.ObjectValue(error(id, "auth", auth.status(), auth.code(), auth.getMessage()));
    }
    if (error instanceof RpcContractError contract) {
      return new JsonValue.ObjectValue(error(id, "contract", contract.status(), contract.code(), contract.getMessage()));
    }
    if (error instanceof RpcTransportError transport) {
      return new JsonValue.ObjectValue(error(id, "transport", transport.status(), transport.code(), transport.getMessage()));
    }
    // Anything else is not an error of the call: the run must see it as a failure, not as an answer.
    throw new IllegalStateException(id + ": the call threw " + error, error);
  }

  private static Map<String, JsonValue> error(String id, String category, int status, String code, String message) {
    Map<String, JsonValue> line = new LinkedHashMap<>();
    line.put("id", new JsonValue.StringValue(id));
    line.put("outcome", new JsonValue.StringValue("error"));
    line.put("category", new JsonValue.StringValue(category));
    line.put("status", JsonValue.NumberValue.of(status));
    line.put("code", new JsonValue.StringValue(code));
    line.put("message", new JsonValue.StringValue(message == null ? "" : message));
    return line;
  }
}
