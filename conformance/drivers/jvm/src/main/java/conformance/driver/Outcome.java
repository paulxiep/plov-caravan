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

/**
 * What a call came to, as the one line of JSON a driver prints for it (wire/wire-v2.md §7). The client driver
 * makes many calls and names each by its {@code id}; the start-up pair caller makes one, and its line has the
 * same members without {@code id}, {@code details} and {@code declared} (conformance/startup-driver.md, "Caller
 * protocol").
 */
final class Outcome {
  private Outcome() {}

  /** The only call of a process answered: {@code result} is what the typed caller returned. */
  static JsonValue ok(Object result) {
    return new JsonValue.ObjectValue(answered(result));
  }

  /** The only call of a process threw; see {@link #failed(String, Throwable)}. */
  static JsonValue failed(Throwable thrown) {
    return new JsonValue.ObjectValue(threw("", RpcError.unwrap(thrown)));
  }

  /** The call {@code id} answered: {@code result} is what the typed caller returned. */
  static JsonValue ok(String id, Object result) {
    return new JsonValue.ObjectValue(named(id, answered(result)));
  }

  /**
   * The call {@code id} threw. A logical error is {@code remote}, and {@code declared} says whether the caller
   * received the error its description declares or the generic one; the other errors are told apart by
   * their type, as an author's {@code catch} would.
   */
  static JsonValue failed(String id, Throwable thrown) {
    Throwable error = RpcError.unwrap(thrown);
    Map<String, JsonValue> line = named(id, threw(id + ": ", error));
    if (error instanceof RpcRemoteError remote) {
      line.put("details", remote.details() == null ? JsonValue.NullValue.NULL : Plain.of(remote.details()));
      line.put("declared", JsonValue.BooleanValue.of(error instanceof RpcDeclaredError));
    }
    return new JsonValue.ObjectValue(line);
  }

  private static Map<String, JsonValue> named(String id, Map<String, JsonValue> outcome) {
    Map<String, JsonValue> line = new LinkedHashMap<>();
    line.put("id", new JsonValue.StringValue(id));
    line.putAll(outcome);
    return line;
  }

  private static Map<String, JsonValue> answered(Object result) {
    Map<String, JsonValue> line = new LinkedHashMap<>();
    line.put("outcome", new JsonValue.StringValue("ok"));
    line.put("result", Plain.of(result));
    return line;
  }

  private static Map<String, JsonValue> threw(String prefix, Throwable error) {
    if (error instanceof RpcRemoteError remote) {
      return error("remote", 200, remote.code(), remote.getMessage());
    }
    if (error instanceof RpcAuthError auth) {
      return error("auth", auth.status(), auth.code(), auth.getMessage());
    }
    if (error instanceof RpcContractError contract) {
      return error("contract", contract.status(), contract.code(), contract.getMessage());
    }
    if (error instanceof RpcTransportError transport) {
      return error("transport", transport.status(), transport.code(), transport.getMessage());
    }
    // Anything else is not an error of the call: the run must see it as a failure, not as an answer.
    throw new IllegalStateException(prefix + "the call threw " + error, error);
  }

  private static Map<String, JsonValue> error(String category, int status, String code, String message) {
    Map<String, JsonValue> line = new LinkedHashMap<>();
    line.put("outcome", new JsonValue.StringValue("error"));
    line.put("category", new JsonValue.StringValue(category));
    line.put("status", JsonValue.NumberValue.of(status));
    line.put("code", new JsonValue.StringValue(code));
    line.put("message", new JsonValue.StringValue(message == null ? "" : message));
    return line;
  }
}
