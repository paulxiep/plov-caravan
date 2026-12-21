package caravan.rpc;

import caravan.rpc.internal.codec.MethodCodec;
import caravan.rpc.internal.codec.RawJson;
import caravan.rpc.internal.json.JsonNode;
import caravan.rpc.internal.json.JsonReader;
import caravan.rpc.internal.json.JsonWriter;
import caravan.rpc.internal.json.RequestEnvelope;
import caravan.rpc.json.JsonValue;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.Base64;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/** The shared wire vectors ({@code conformance/vectors/wire-v2.json}), read where they are, and what the tests need of them. */
final class WireVectors {
  private WireVectors() {}

  static final JsonValue.ObjectValue SUITE = Repository.json(Repository.ROOT.resolve("conformance/vectors/wire-v2.json"));
  static final String SHARED_TOKEN = Repository.string(SUITE, "sharedToken");
  static final long MAX_BODY_BYTES = (long) ((JsonValue.NumberValue) SUITE.members().get("maxBodyBytes")).value();

  static List<JsonValue.ObjectValue> all() {
    List<JsonValue.ObjectValue> out = new ArrayList<>();
    for (JsonValue item : ((JsonValue.ArrayValue) SUITE.members().get("vectors")).items()) {
      out.add((JsonValue.ObjectValue) item);
    }
    return out;
  }

  static List<JsonValue.ObjectValue> ofKind(String kind) {
    List<JsonValue.ObjectValue> out = new ArrayList<>();
    for (JsonValue.ObjectValue vector : all()) {
      if (kind.equals(Repository.string(vector, "kind"))) {
        out.add(vector);
      }
    }
    return out;
  }

  static JsonValue.ObjectValue object(JsonValue.ObjectValue parent, String name) {
    JsonValue value = parent.members().get(name);
    return value instanceof JsonValue.ObjectValue ? (JsonValue.ObjectValue) value : null;
  }

  static long number(JsonValue.ObjectValue parent, String name, long otherwise) {
    JsonValue value = parent.members().get(name);
    return value instanceof JsonValue.NumberValue ? (long) ((JsonValue.NumberValue) value).value() : otherwise;
  }

  static boolean flag(JsonValue.ObjectValue parent, String name) {
    return parent.members().get(name) == JsonValue.BooleanValue.TRUE || JsonValue.BooleanValue.TRUE.equals(parent.members().get(name));
  }

  /** The body of a {@code server-raw} vector, as the runner builds it. */
  static byte[] rawBody(JsonValue.ObjectValue vector) {
    String raw = Repository.string(vector, "raw_body");
    String base64 = Repository.string(vector, "raw_body_base64");
    if (base64 != null) {
      return Base64.getDecoder().decode(base64);
    }
    String text = raw == null ? "" : raw;
    long pad = number(vector, "pad_body_to_bytes", -1);
    long repeat = number(vector, "repeat_body_bytes", 0);
    if (pad >= 0) {
      text = text + " ".repeat((int) (pad - text.getBytes(StandardCharsets.UTF_8).length));
    } else if (repeat > 0) {
      text = "{\"args\":{\"pad\":\"" + "a".repeat((int) repeat) + "\"}}";
    }
    return text.getBytes(StandardCharsets.UTF_8);
  }

  /** The {@code args} object of a {@code call} vector, without the ones it omits, as a request body. */
  static byte[] callBody(JsonValue.ObjectValue vector) {
    Map<String, JsonValue> args = new LinkedHashMap<>();
    JsonValue.ObjectValue given = object(vector, "args");
    if (given != null) {
      args.putAll(given.members());
    }
    JsonValue omit = vector.members().get("omit_args");
    if (omit instanceof JsonValue.ArrayValue) {
      for (JsonValue name : ((JsonValue.ArrayValue) omit).items()) {
        args.remove(((JsonValue.StringValue) name).value());
      }
    }
    return JsonWriter.write(new JsonValue.ObjectValue(Map.of("args", new JsonValue.ObjectValue(args))), 256);
  }

  /** The {@code <Method>Args} record a {@code call} vector's arguments decode to. */
  static Object callArgs(MethodCodec method, JsonValue.ObjectValue vector) {
    RequestEnvelope.Outcome envelope = RequestEnvelope.read(callBody(vector));
    return method.decodeArguments(((RequestEnvelope.Arguments) envelope).args());
  }

  static JsonValue parse(byte[] text) {
    JsonReader.Result result = JsonReader.parse(text, 256);
    if (!(result instanceof JsonReader.Parsed)) {
      throw new AssertionError("not JSON: " + new String(text, StandardCharsets.UTF_8));
    }
    return ((JsonReader.Parsed) result).value().toValue();
  }

  static JsonValue parse(String text) {
    return parse(text.getBytes(StandardCharsets.UTF_8));
  }

  /** What a caller observed, in the driver's terms: category, status, code, message, details, and whether a deadline ended it. */
  record Observed(String outcome, JsonValue result, String category, int status, String code, String message, JsonValue details, boolean timeout) {
    static Observed ok(JsonValue result) {
      return new Observed("ok", result, null, 0, null, null, null, false);
    }
  }

  /** The error a call gave, in the driver's terms. */
  static Observed error(Caller<?, ?> wagon, Throwable thrown) {
    Throwable failure = RpcError.unwrap(thrown);
    if (failure instanceof RpcDeclaredError) {
      RpcDeclaredError declared = (RpcDeclaredError) failure;
      JsonValue details = declared.details() == null ? null : parse(wagon.codec.encodeDetails(declared));
      return new Observed("error", null, "remote", 200, declared.code(), declared.getMessage(), details, false);
    }
    if (failure instanceof RpcRemoteError) {
      RpcRemoteError remote = (RpcRemoteError) failure;
      return new Observed("error", null, "remote", 200, remote.code(), remote.getMessage(), (JsonValue) remote.details(), false);
    }
    if (failure instanceof RpcAuthError) {
      RpcAuthError auth = (RpcAuthError) failure;
      return new Observed("error", null, "auth", auth.status(), auth.code(), auth.getMessage(), null, false);
    }
    if (failure instanceof RpcContractError) {
      RpcContractError contract = (RpcContractError) failure;
      return new Observed("error", null, "contract", contract.status(), contract.code(), contract.getMessage(), null, false);
    }
    if (failure instanceof RpcTransportError) {
      RpcTransportError transport = (RpcTransportError) failure;
      return new Observed("error", null, "transport", transport.status(), transport.code(), transport.getMessage(), null, transport.timedOut());
    }
    throw new AssertionError("not an error of the call: " + failure, failure);
  }

  /** Whether {@code observed} meets the vector's {@code expect}; the reason when it does not. */
  static String mismatch(JsonValue.ObjectValue vector, Observed observed) {
    return mismatch(vector, observed, null);
  }

  /**
   * {@code value} as the method's result type spells it, so that results compare as the described
   * run compares them: numbers by value, an omittable field left out and {@code null} alike.
   */
  static JsonValue canon(MethodCodec method, JsonValue value) {
    if (method == null || value == null) {
      return value;
    }
    try {
      JsonReader.Result node = JsonReader.parse(JsonWriter.write(value, 256), new JsonReader.Options(0, 256, JsonReader.OutOfRange.KEEP));
      return parse(method.encodeResult(method.decodeResult(((JsonReader.Parsed) node).value())));
    } catch (RuntimeException e) {
      return value;
    }
  }

  static String mismatch(JsonValue.ObjectValue vector, Observed observed, MethodCodec method) {
    JsonValue.ObjectValue expect = object(vector, "expect");
    String outcome = Repository.string(expect, "outcome");
    if (!outcome.equals(observed.outcome())) {
      return "outcome " + observed;
    }
    if (outcome.equals("ok")) {
      JsonValue result = expect.members().get("result");
      return result == null || canon(method, result).equals(canon(method, observed.result())) ? null : "result " + observed.result() + ", expected " + result;
    }
    String category = Repository.string(expect, "category");
    if (category != null && !category.equals(observed.category())) {
      return "category " + observed;
    }
    long status = number(expect, "status", -1);
    if (status >= 0 && status != observed.status()) {
      return "status " + observed;
    }
    String code = Repository.string(expect, "code");
    if (code != null && !code.equals(observed.code())) {
      return "code " + observed;
    }
    String message = Repository.string(expect, "message");
    if (message != null && !message.equals(observed.message())) {
      return "message " + observed;
    }
    JsonValue details = expect.members().get("details");
    JsonValue seen = observed.details() == null ? JsonValue.NullValue.NULL : observed.details();
    if (details != null && !details.equals(seen)) {
      return "details " + observed;
    }
    if (flag(expect, "timeout") != observed.timeout()) {
      return "timeout " + observed;
    }
    return null;
  }

  /** {@code node} as plain JSON. */
  static JsonValue plain(JsonNode node) {
    return RawJson.decode(node);
  }
}
