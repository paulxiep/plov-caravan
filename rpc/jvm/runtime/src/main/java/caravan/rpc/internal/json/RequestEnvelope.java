package caravan.rpc.internal.json;

import java.util.Optional;

/**
 * A request body read as the request envelope ({@code wire/wire-v2.md} §3, §4), saying where a
 * fault lies, since that decides the answer: step 6 ({@code 400 bad-request}) for the body as a
 * JSON text and the envelope, step 7 ({@code 400 bad-argument}) for the arguments.
 *
 * <p>The earliest step wins. Step 6: the bytes are UTF-8 and one JSON value nesting at most 256
 * deep, checked over the whole body first, so a syntax fault anywhere comes before a repeated
 * argument earlier in it; then the envelope is an object whose names keep the rules and are
 * exactly {@code "args"}, once, after escapes are decoded, and {@code "args"} is an object. Step
 * 7: within {@code "args"}, a repeated name or half of a surrogate pair anywhere, an argument's
 * name included. A number beyond the range of a double is kept: whether it is a fault depends on
 * the argument's type, which the codec judges at step 7.
 */
public final class RequestEnvelope {
  private RequestEnvelope() {}

  /** Arrays and objects in a message nest at most this deep, the envelope being 1. */
  public static final int MAX_DEPTH = 256;

  /** The step whose check a fault fails. */
  public enum Step {
    /** Step 6: the body as JSON, and the envelope: {@code 400 bad-request}. */
    BODY,
    /** Step 7: the arguments: {@code 400 bad-argument}. */
    ARGUMENTS
  }

  /** What the body gives: the arguments, or the fault and its step. */
  public sealed interface Outcome {}

  /** The envelope keeps every rule: its {@code "args"} object, whose names and strings keep them too. */
  public record Arguments(JsonNode.ObjectNode args) implements Outcome {}

  /** The body is refused at {@code step}; {@code offset} is the byte the fault names. */
  public record Refused(Step step, int offset, String reason) implements Outcome {}

  /** Reads {@code body} as a request envelope. */
  public static Outcome read(byte[] body) {
    JsonReader.Result parsed = JsonReader.parse(body, new JsonReader.Options(0, MAX_DEPTH, JsonReader.OutOfRange.KEEP));
    if (parsed instanceof JsonReader.Failed) {
      JsonReader.SyntaxFault fault = ((JsonReader.Failed) parsed).fault();
      return new Refused(Step.BODY, fault.offset(), "the body is not one JSON text: " + fault.reason());
    }
    JsonNode root = ((JsonReader.Parsed) parsed).value();
    if (!(root instanceof JsonNode.ObjectNode)) {
      return new Refused(Step.BODY, root.start(), "the body is not an object");
    }
    JsonNode.ObjectNode envelope = (JsonNode.ObjectNode) root;
    Optional<JsonRules.Break> names = JsonRules.firstBreakInNames(envelope);
    if (names.isPresent()) {
      return new Refused(Step.BODY, names.get().offset(), "the envelope: " + names.get().reason());
    }
    if (envelope.members().size() != 1 || !envelope.members().get(0).key().value().equals("args")) {
      return new Refused(Step.BODY, envelope.start(), "the body must be an object with the sole key \"args\"");
    }
    JsonNode args = envelope.members().get(0).value();
    if (!(args instanceof JsonNode.ObjectNode)) {
      return new Refused(Step.BODY, args.start(), "\"args\" must be an object");
    }
    Optional<JsonRules.Break> inside = JsonRules.firstBreak(args);
    if (inside.isPresent()) {
      return new Refused(Step.ARGUMENTS, inside.get().offset(), inside.get().reason());
    }
    return new Arguments((JsonNode.ObjectNode) args);
  }
}
