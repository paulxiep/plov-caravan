package caravan.rpc.internal.client;

import caravan.rpc.RpcAuthError;
import caravan.rpc.RpcContractError;
import caravan.rpc.RpcDeclaredError;
import caravan.rpc.RpcRemoteError;
import caravan.rpc.RpcTransportError;
import caravan.rpc.internal.codec.CodecFault;
import caravan.rpc.internal.codec.MethodCodec;
import caravan.rpc.internal.codec.RawJson;
import caravan.rpc.internal.codec.WagonCodec;
import caravan.rpc.internal.http.Outcome;
import caravan.rpc.internal.http.ResponseHead;
import caravan.rpc.internal.json.JsonNode;
import caravan.rpc.internal.json.JsonReader;
import caravan.rpc.internal.json.Utf8;
import caravan.rpc.internal.wire.Wire;
import caravan.rpc.json.JsonValue;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.Set;

/**
 * What one exchange's outcome means to the caller ({@code wire/wire-v2.md} §5): the result in
 * code, or the error it maps to. A {@code 200} answer is checked as strictly as the wire states,
 * and one that breaks the contract is a transport error, never a remote one; any other status sets
 * the category, and its code and message are taken only from a whole, valid error envelope under
 * both Wire 2 headers. No partial body is ever parsed. Nothing here names the credential.
 */
public final class Answers {
  private Answers() {}

  /** The most of a body that is no envelope kept as a message, and the most of a fallback diagnostic. */
  static final int MAX_TEXT = 500;
  static final int MAX_DIAG = 512;

  /** The call an outcome answers: for messages, and to decode with. */
  public record Call(String what, String url, WagonCodec codec, MethodCodec method) {}

  /**
   * The deadline that bounds a call: when, on {@link System#nanoTime()}, and which it is. {@code
   * ms} is the client's timeout for {@link Kind#TIMEOUT}, and for {@link Kind#CONTEXT} the time
   * from the call to the context's deadline.
   */
  public record Deadline(long nanos, Kind kind, long ms) {
    /** Which deadline. */
    public enum Kind {
      /** The client's timeout, which ran from the call. */
      TIMEOUT,
      /** The call context's deadline, earlier than the client's timeout. */
      CONTEXT,
      /** The call context's deadline, which had passed when the call was made. */
      CONTEXT_PASSED
    }

    /** What an answer that did not come in time says, after "no complete answer from {@code url}". */
    String phrase(String url) {
      switch (kind) {
        case CONTEXT:
          return "no complete answer from " + url + " by the call context's deadline, " + ms + " ms after the call was made";
        case CONTEXT_PASSED:
          return "the call context's deadline had passed when the call to " + url + " was made";
        default:
          return "no complete answer from " + url + " within " + ms + " ms, the client's timeout";
      }
    }
  }

  /** What an outcome settles: a result, or an error. */
  public record Settled(Object result, RuntimeException error) {
    static Settled ok(Object result) {
      return new Settled(result, null);
    }

    static Settled failed(RuntimeException error) {
      return new Settled(null, error);
    }
  }

  /**
   * The outcome as the caller receives it. An {@link Outcome.Aborted} is the caller's own doing
   * and is answered with a transport error the caller never sees.
   */
  public static Settled settle(Call call, Deadline limit, Outcome outcome) {
    if (outcome instanceof Outcome.Reply) {
      Outcome.Reply reply = (Outcome.Reply) outcome;
      return interpret(call, reply.head(), reply.body());
    }
    if (outcome instanceof Outcome.ShortReply) {
      ResponseHead head = ((Outcome.ShortReply) outcome).head();
      Throwable cause = ((Outcome.ShortReply) outcome).cause();
      if (head.status() != 200) {
        return Settled.failed(non200(call, head.status(), "", "incomplete response body" + reason(cause), false, cause));
      }
      return Settled.failed(new RpcTransportError(call.what() + ": HTTP 200 whose body ended early" + reason(cause), 200, "", true, false, cause));
    }
    if (outcome instanceof Outcome.Refused) {
      Outcome.Refused refused = (Outcome.Refused) outcome;
      return Settled.failed(new RpcTransportError("overloaded: " + call.what() + " was not sent to " + call.url() + ": " + refused.why(), 0, "", false, false,
          true, refused.cause()));
    }
    if (outcome instanceof Outcome.NotSent) {
      Throwable cause = ((Outcome.NotSent) outcome).cause();
      return Settled.failed(new RpcTransportError(call.what() + ": the request to " + call.url() + " failed before it was written" + reason(cause), 0, "", false,
          false, cause));
    }
    if (outcome instanceof Outcome.Failed) {
      Throwable cause = ((Outcome.Failed) outcome).cause();
      return Settled.failed(new RpcTransportError(call.what() + ": the request to " + call.url() + " failed after it was written, so it may have been"
          + " delivered" + reason(cause), 0, "", true, false, cause));
    }
    if (outcome instanceof Outcome.Expired) {
      Outcome.Expired expired = (Outcome.Expired) outcome;
      int status = expired.head() == null ? 0 : expired.head().status();
      boolean written = expired.stage().requestMayHaveArrived();
      return Settled.failed(new RpcTransportError(call.what() + ": " + limit.phrase(call.url())
          + (written ? "; the request may have been delivered" : "; nothing was sent"), status, "", written, true, null));
    }
    Outcome.Aborted aborted = (Outcome.Aborted) outcome;
    return Settled.failed(new RpcTransportError(call.what() + ": the call was ended by its caller", 0, "", aborted.stage().requestMayHaveArrived(), false, null));
  }

  private static String reason(Throwable cause) {
    String message = cause == null ? null : cause.getMessage();
    return message == null || message.isEmpty() ? "" : " (" + cap(message, 200) + ")";
  }

  // ----- a whole reply -----

  static Settled interpret(Call call, ResponseHead head, byte[] body) {
    int status = head.status();
    if (status != 200) {
      ErrorFields fields = errorFields(head, body);
      return Settled.failed(non200(call, status, fields.code, fields.message, fields.valid, null));
    }
    String version = only(head, Wire.HEADER_VERSION);
    if (version == null || !Wire.trimOws(version).equals(Wire.WIRE_VERSION)) {
      return broken(call, "without exactly one " + Wire.HEADER_VERSION + ": " + Wire.WIRE_VERSION);
    }
    if (!Wire.isJsonMediaType(only(head, "Content-Type"))) {
      return broken(call, "without exactly one Content-Type that is application/json");
    }
    JsonReader.Result parsed = JsonReader.parse(body, new JsonReader.Options(0, 256, JsonReader.OutOfRange.KEEP));
    if (parsed instanceof JsonReader.Failed) {
      JsonReader.SyntaxFault fault = ((JsonReader.Failed) parsed).fault();
      return broken(call, "with malformed JSON: " + fault.reason() + " at byte " + fault.offset());
    }
    Map<String, JsonNode> envelope = object(((JsonReader.Parsed) parsed).value());
    if (envelope == null) {
      return broken(call, "whose answer is not a JSON object with unique keys");
    }
    JsonNode ok = envelope.get("ok");
    if (!(ok instanceof JsonNode.LiteralNode) || ((JsonNode.LiteralNode) ok).literal() == JsonNode.Literal.NULL) {
      return broken(call, "whose \"ok\" is not a boolean");
    }
    if (((JsonNode.LiteralNode) ok).literal() == JsonNode.Literal.TRUE) {
      JsonNode result = envelope.get("result");
      if (result == null || envelope.size() != 2) {
        return broken(call, "whose answer is not exactly \"ok\" and \"result\"");
      }
      try {
        return Settled.ok(call.method().decodeResult(result));
      } catch (CodecFault fault) {
        return broken(call, "whose result does not fit the description: " + fault.getMessage());
      }
    }
    JsonNode errorNode = envelope.get("error");
    if (errorNode == null || envelope.size() != 2) {
      return broken(call, "whose answer is not exactly \"ok\" and \"error\"");
    }
    Map<String, JsonNode> error = object(errorNode);
    if (error == null) {
      return broken(call, "whose \"error\" is not a JSON object with unique keys");
    }
    for (String key : error.keySet()) {
      if (!key.equals("code") && !key.equals("message") && !key.equals("details")) {
        return broken(call, "whose \"error\" has the unknown key " + caravan.rpc.internal.json.JsonStrings.quote(key));
      }
    }
    JsonNode code = error.get("code");
    JsonNode message = error.get("message");
    if (!(code instanceof JsonNode.StringNode) || ((JsonNode.StringNode) code).value().isEmpty()) {
      return broken(call, "whose \"error.code\" is not a non-empty string");
    }
    if (!(message instanceof JsonNode.StringNode)) {
      return broken(call, "whose \"error.message\" is not a string");
    }
    if (((JsonNode.StringNode) code).lone() || ((JsonNode.StringNode) message).lone()) {
      return broken(call, "whose error code or message holds half of a surrogate pair");
    }
    return remote(call, ((JsonNode.StringNode) code).value(), ((JsonNode.StringNode) message).value(), error.get("details"));
  }

  /**
   * The declared error when the method lists {@code code} and the details fit its declaration
   * ({@code wire/interface.md} §6); otherwise the generic remote error, its details a {@link
   * JsonValue} as sent (null when absent or {@code null}).
   */
  private static Settled remote(Call call, String code, String message, JsonNode details) {
    if (call.method().lists(code)) {
      Optional<RpcDeclaredError> declared = call.codec().declaredError(code, message, details);
      if (declared.isPresent()) {
        return Settled.failed(declared.get());
      }
    }
    JsonValue raw = null;
    if (details != null && !(details instanceof JsonNode.LiteralNode && ((JsonNode.LiteralNode) details).literal() == JsonNode.Literal.NULL)) {
      try {
        raw = RawJson.decode(details);
      } catch (CodecFault fault) {
        return broken(call, "whose \"error.details\" is not plain JSON: " + fault.getMessage());
      }
    }
    return Settled.failed(new RpcRemoteError(code, message, raw));
  }

  private static Settled broken(Call call, String why) {
    return Settled.failed(new RpcTransportError(call.what() + ": HTTP 200 " + why, 200, "", true, false, null));
  }

  /** The error of a status other than 200, as the status sets its category. */
  static RuntimeException non200(Call call, int status, String code, String message, boolean valid, Throwable cause) {
    String safe = valid ? message : cap(message, MAX_DIAG);
    if (status == 401) {
      return new RpcAuthError(401, code, safe);
    }
    if (status == 400 || status == 404 || status == 413) {
      return new RpcContractError(status, code, safe);
    }
    if (valid) {
      return new RpcTransportError(message, status, code, true, false, cause);
    }
    String diag = status >= 300 && status < 400 && message.isEmpty()
        ? call.what() + ": answered with a redirect (" + status + "), which is never followed"
        : call.what() + ": HTTP " + status + (message.isEmpty() ? "" : ": " + message);
    return new RpcTransportError(cap(diag, MAX_DIAG), status, code, true, false, cause);
  }

  // ----- the error fields of a status other than 200 -----

  private record ErrorFields(String code, String message, boolean valid) {}

  /**
   * The code and message of the body of a status other than 200: those of its envelope when both
   * Wire 2 headers are valid and the body is a strict error envelope that keeps the rules of JSON
   * text, otherwise no code and the beginning of its text, with invalid UTF-8 dropped. Nothing is
   * repaired.
   */
  private static ErrorFields errorFields(ResponseHead head, byte[] body) {
    String version = only(head, Wire.HEADER_VERSION);
    if (version != null && Wire.trimOws(version).equals(Wire.WIRE_VERSION) && Wire.isJsonMediaType(only(head, "Content-Type"))) {
      JsonReader.Result parsed = JsonReader.parse(body, new JsonReader.Options(0, 256, JsonReader.OutOfRange.FAULT));
      if (parsed instanceof JsonReader.Parsed && !breaksRules(((JsonReader.Parsed) parsed).value())) {
        Map<String, JsonNode> envelope = object(((JsonReader.Parsed) parsed).value());
        if (envelope != null && envelope.size() == 2) {
          JsonNode ok = envelope.get("ok");
          JsonNode errorNode = envelope.get("error");
          if (ok instanceof JsonNode.LiteralNode && ((JsonNode.LiteralNode) ok).literal() == JsonNode.Literal.FALSE && errorNode != null) {
            Map<String, JsonNode> fields = object(errorNode);
            if (fields != null && fields.keySet().stream().allMatch(k -> k.equals("code") || k.equals("message") || k.equals("details"))) {
              JsonNode code = fields.get("code");
              JsonNode message = fields.get("message");
              if (code instanceof JsonNode.StringNode && !((JsonNode.StringNode) code).value().isEmpty() && message instanceof JsonNode.StringNode) {
                return new ErrorFields(((JsonNode.StringNode) code).value(), ((JsonNode.StringNode) message).value(), true);
              }
            }
          }
        }
      }
    }
    String text = trim(validText(body));
    return new ErrorFields("", text.length() > MAX_TEXT ? cut(text, MAX_TEXT) + "\u2026" : text, false);
  }

  /** The value of the one field named {@code name}, or null when there is none or more than one. */
  private static String only(ResponseHead head, String name) {
    List<String> values = head.values(name);
    return values.size() == 1 ? values.get(0) : null;
  }

  /** An object node's members, or null when it is no object or repeats a name. */
  private static Map<String, JsonNode> object(JsonNode node) {
    if (!(node instanceof JsonNode.ObjectNode)) {
      return null;
    }
    Map<String, JsonNode> out = new LinkedHashMap<>();
    for (JsonNode.Member member : ((JsonNode.ObjectNode) node).members()) {
      if (out.put(member.key().value(), member.value()) != null) {
        return null;
      }
    }
    return out;
  }

  /** Whether {@code node} has a name given twice or half of a surrogate pair anywhere. */
  private static boolean breaksRules(JsonNode node) {
    if (node instanceof JsonNode.StringNode) {
      return ((JsonNode.StringNode) node).lone();
    }
    if (node instanceof JsonNode.ArrayNode) {
      for (JsonNode item : ((JsonNode.ArrayNode) node).items()) {
        if (breaksRules(item)) {
          return true;
        }
      }
      return false;
    }
    if (node instanceof JsonNode.ObjectNode) {
      Set<String> names = new HashSet<>();
      for (JsonNode.Member member : ((JsonNode.ObjectNode) node).members()) {
        if (member.key().lone() || !names.add(member.key().value()) || breaksRules(member.value())) {
          return true;
        }
      }
    }
    return false;
  }

  /** {@code body} as text with every invalid UTF-8 sequence dropped, never replaced. */
  static String validText(byte[] body) {
    StringBuilder out = new StringBuilder();
    int i = 0;
    while (i < body.length) {
      int bad = Utf8.firstInvalid(body, i, body.length);
      int end = bad < 0 ? body.length : bad;
      out.append(Utf8.decode(body, i, end));
      if (bad < 0) {
        break;
      }
      int size = Utf8.sequenceSize(body, bad, body.length);
      i = bad + Math.max(1, size);
    }
    return out.toString();
  }

  /** {@code text} without leading and trailing white space and line ends, as ECMAScript's {@code trim} counts them. */
  static String trim(String text) {
    int start = 0;
    int end = text.length();
    while (start < end && blank(text.charAt(start))) {
      start++;
    }
    while (end > start && blank(text.charAt(end - 1))) {
      end--;
    }
    return text.substring(start, end);
  }

  private static boolean blank(char c) {
    return c == '\t' || c == '\n' || c == 0x0b || c == '\f' || c == '\r' || c == 0xfeff || c == 0x2028 || c == 0x2029
        || Character.getType(c) == Character.SPACE_SEPARATOR;
  }

  /** {@code text} cut to at most {@code limit} UTF-16 units, never between the halves of a pair. */
  static String cut(String text, int limit) {
    if (text.length() <= limit) {
      return text;
    }
    return text.substring(0, Character.isHighSurrogate(text.charAt(limit - 1)) ? limit - 1 : limit);
  }

  /** {@code text}, or its beginning and an ellipsis when it is longer than {@code limit}: at most {@code limit} units. */
  static String cap(String text, int limit) {
    return text.length() > limit ? cut(text, limit - 1) + "\u2026" : text;
  }
}
