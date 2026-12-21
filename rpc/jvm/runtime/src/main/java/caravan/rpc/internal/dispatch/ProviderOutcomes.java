package caravan.rpc.internal.dispatch;

import caravan.rpc.RpcDeclaredError;
import caravan.rpc.RpcError;
import caravan.rpc.RpcRemoteError;
import caravan.rpc.internal.codec.CodecFault;
import caravan.rpc.internal.codec.MethodCodec;
import caravan.rpc.internal.codec.RawJson;
import caravan.rpc.internal.codec.WagonCodec;
import caravan.rpc.internal.json.JsonStrings;
import caravan.rpc.json.JsonValue;
import java.util.concurrent.CancellationException;

/**
 * What one provider outcome is on the wire ({@code wire/wire-v2.md} §4, §5): the one place that
 * classifies it. Rows are tried in this order; "reported" means the dispatcher's reporter is told
 * once, with what the provider gave as the cause.
 *
 * <table>
 * <caption>Provider outcomes</caption>
 * <tr><th>The provider's stage gave</th><th>Answer</th><th>Reported</th></tr>
 * <tr><td>a value that fits the result (null for a method that returns nothing)</td><td>200, the result</td><td>no</td></tr>
 * <tr><td>a value that does not fit (null where none is allowed, another type, a map with a name
 *     twice, anything but null for a method that returns nothing)</td><td>500 {@code internal}, {@code encode result: …}</td><td>yes</td></tr>
 * <tr><td>a contract breach found before any outcome ({@link BrokenProvider}: null instead of a
 *     stage, a stage that refuses the completion callback)</td><td>500 {@code internal}, what it did</td><td>yes</td></tr>
 * <tr><td>cancellation ({@link CancellationException}: the stage was cancelled)</td><td>500 {@code internal}, {@code the provider's stage was cancelled}</td><td>yes</td></tr>
 * <tr><td>a JVM {@link Error} ({@code AssertionError}, {@code StackOverflowError}, …)</td><td>500 {@code internal}, {@code the provider failed}; its message is not sent</td><td>yes</td></tr>
 * <tr><td>an {@link RpcRemoteError} with an empty code, a null message, or half of a surrogate pair
 *     in either, whatever its class</td><td>500 {@code internal}</td><td>yes</td></tr>
 * <tr><td>a declared error of this interface's file that the method lists</td><td>200, code, message and details</td><td>no</td></tr>
 * <tr><td>...whose details do not fit</td><td>500 {@code internal}, {@code encode error details: …}</td><td>yes</td></tr>
 * <tr><td>any other {@link RpcDeclaredError} (one the method does not list, or a class outside the
 *     file)</td><td>200, code and message, no details</td><td>yes</td></tr>
 * <tr><td>a generic {@link RpcRemoteError}, its details null or a {@link JsonValue}</td><td>200, code, message and details</td><td>no</td></tr>
 * <tr><td>...its details of another type</td><td>500 {@code internal}</td><td>yes</td></tr>
 * <tr><td>any other {@link RpcError}: an SDK failure of a call the provider made ({@code
 *     RpcTransportError}, {@code RpcContractError}, {@code RpcAuthError}, {@code
 *     RpcInterruptedError})</td><td>500 {@code internal}, {@code the provider failed}; its message
 *     (the downstream address, method and timing) is not sent</td><td>yes</td></tr>
 * <tr><td>any other exception (an author's)</td><td>200, the class's simple name as the code (its full name when it has none), its message or empty</td><td>yes</td></tr>
 * </table>
 *
 * <p>A message with half of a surrogate pair in an exception of the last row is {@code 500
 * internal} too. A call to a provider in the same process sees none of this: its caller receives
 * what the provider gave.
 */
final class ProviderOutcomes {
  private ProviderOutcomes() {}

  /** An answer: its status and body, and what to report (null for nothing). */
  record Answer(int status, String body, Throwable report) {}

  /** The answer to a stage that completed with {@code result}, or with {@code failure} when it is not null. */
  static Answer classify(WagonCodec codec, MethodCodec target, Object result, Throwable failure) {
    String what = target.what();
    if (failure == null) {
      String encoded;
      try {
        encoded = target.encodeResult(result);
      } catch (CodecFault fault) {
        return broken(what, "encode result: " + fault.getMessage(), fault);
      } catch (ClassCastException wrongType) {
        // Only an unchecked cast in the provider gets a value of another type this far.
        return broken(what, "encode result: the result is not of the described type", wrongType);
      }
      return new Answer(200, "{\"ok\":true,\"result\":" + encoded + "}", null);
    }
    Throwable thrown = RpcError.unwrap(failure);
    if (thrown instanceof BrokenProvider) {
      return broken(what, ((BrokenProvider) thrown).breach(), thrown);
    }
    if (thrown instanceof CancellationException) {
      return broken(what, "the provider's stage was cancelled", thrown);
    }
    if (thrown instanceof Error) {
      return broken(what, "the provider failed", thrown);
    }
    if (thrown instanceof RpcRemoteError) {
      return remote(codec, target, (RpcRemoteError) thrown);
    }
    if (thrown instanceof RpcError) {
      // An SDK failure of a call the provider made (a transport, contract, auth or interrupted
      // error): its address, method and timing stay in the report, never on the wire. A provider
      // that wants a logical error for it throws a declared one.
      return broken(what, "the provider failed", thrown);
    }
    String name = thrown.getClass().getSimpleName();
    String message = thrown.getMessage();
    if (message != null && JsonStrings.hasLoneSurrogate(message)) {
      return broken(what, "invalid Unicode in error", thrown);
    }
    return logical(name.isEmpty() ? thrown.getClass().getName() : name, message == null ? "" : message, null, thrown);
  }

  private static Answer remote(WagonCodec codec, MethodCodec target, RpcRemoteError error) {
    String what = target.what();
    String code = error.code();
    String message = error.getMessage();
    // Checked before the kind of error is: no class answers an empty code or broken text.
    if (code == null || code.isEmpty() || message == null) {
      return broken(what, "logical error requires a non-empty string code and a string message", error);
    }
    if (JsonStrings.hasLoneSurrogate(code) || JsonStrings.hasLoneSurrogate(message)) {
      return broken(what, "invalid Unicode in error", error);
    }
    if (error instanceof RpcDeclaredError) {
      RpcDeclaredError declared = (RpcDeclaredError) error;
      if (!codec.declares(declared) || !target.lists(code)) {
        // One the method does not list, or a class outside the file: its code and message only.
        return logical(code, message, null, error);
      }
      try {
        return logical(code, message, codec.encodeDetails(declared), null);
      } catch (CodecFault fault) {
        return broken(what, "encode error details: " + fault.getMessage(), error);
      } catch (ClassCastException wrongType) {
        return broken(what, "encode error details: the details are not of the described type", error);
      }
    }
    Object details = error.details();
    if (details == null) {
      return logical(code, message, null, null);
    }
    if (!(details instanceof JsonValue)) {
      return broken(what, "the details of a generic remote error are a caravan.rpc.json.JsonValue, not a " + details.getClass().getName(), error);
    }
    try {
      return logical(code, message, RawJson.encode((JsonValue) details, 3), null);
    } catch (CodecFault fault) {
      return broken(what, "encode error details: " + fault.getMessage(), error);
    }
  }

  /** A logical error: {@code 200} with {@code code}, {@code message} and {@code details} (JSON text, or null for none). */
  private static Answer logical(String code, String message, String details, Throwable report) {
    StringBuilder out = new StringBuilder("{\"ok\":false,\"error\":{\"code\":");
    JsonStrings.appendQuoted(out, code);
    out.append(",\"message\":");
    JsonStrings.appendQuoted(out, message);
    if (details != null) {
      out.append(",\"details\":").append(details);
    }
    return new Answer(200, out.append("}}").toString(), report);
  }

  /** {@code 500 internal} for a provider that failed or broke its contract, reported with what it gave. */
  private static Answer broken(String what, String message, Throwable cause) {
    StringBuilder out = new StringBuilder("{\"ok\":false,\"error\":{\"code\":\"internal\",\"message\":");
    JsonStrings.appendQuoted(out, message);
    return new Answer(500, out.append("}}").toString(), new IllegalStateException("caravan-rpc: " + what + ": " + message, cause));
  }
}
