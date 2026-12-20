package caravan.rpc.internal.json;

import java.util.HashSet;
import java.util.Optional;
import java.util.Set;

/**
 * Two of the three rules of JSON text ({@code wire/wire-v2.md} §3) that a syntax check alone does
 * not decide, on a parsed tree: within each object every member name is distinct after its
 * escapes are decoded, compared exactly (case sensitively, with no normalization); and every name
 * and string holds whole characters, no half of a surrogate pair. (The third, depth, is the
 * reader's limit; UTF-8 is its syntax.)
 */
public final class JsonRules {
  private JsonRules() {}

  /** Which rule a text breaks. */
  public enum Kind {
    /** An object holds two members with one name. */
    REPEATED_NAME,
    /** A name or a string holds half of a surrogate pair. */
    LONE_SURROGATE
  }

  /**
   * Where a rule is broken: the offset of the second name's opening quote for a repeated name, or
   * of the string's opening quote for half of a surrogate pair; and a reason to show.
   */
  public record Break(Kind kind, int offset, String reason) {}

  /**
   * The first break of either rule anywhere in {@code node}, in file order: within an object, a
   * name holding half of a pair comes before that name's repetition, and both before anything
   * inside the member's value.
   */
  public static Optional<Break> firstBreak(JsonNode node) {
    if (node instanceof JsonNode.StringNode) {
      JsonNode.StringNode string = (JsonNode.StringNode) node;
      return string.lone() ? Optional.of(lone(string)) : Optional.empty();
    }
    if (node instanceof JsonNode.ObjectNode) {
      Set<String> seen = new HashSet<>();
      for (JsonNode.Member member : ((JsonNode.ObjectNode) node).members()) {
        Optional<Break> own = nameBreak(member.key(), seen);
        if (own.isPresent()) {
          return own;
        }
        Optional<Break> inner = firstBreak(member.value());
        if (inner.isPresent()) {
          return inner;
        }
      }
      return Optional.empty();
    }
    if (node instanceof JsonNode.ArrayNode) {
      for (JsonNode item : ((JsonNode.ArrayNode) node).items()) {
        Optional<Break> inner = firstBreak(item);
        if (inner.isPresent()) {
          return inner;
        }
      }
    }
    return Optional.empty();
  }

  /** The first break among the names of {@code object} itself, not looking inside its values. */
  public static Optional<Break> firstBreakInNames(JsonNode.ObjectNode object) {
    Set<String> seen = new HashSet<>();
    for (JsonNode.Member member : object.members()) {
      Optional<Break> own = nameBreak(member.key(), seen);
      if (own.isPresent()) {
        return own;
      }
    }
    return Optional.empty();
  }

  private static Optional<Break> nameBreak(JsonNode.StringNode key, Set<String> seen) {
    if (key.lone()) {
      return Optional.of(lone(key));
    }
    if (!seen.add(key.value())) {
      return Optional.of(new Break(Kind.REPEATED_NAME, key.start(), "the name " + JsonStrings.quote(key.value()) + " is given twice"));
    }
    return Optional.empty();
  }

  private static Break lone(JsonNode.StringNode string) {
    return new Break(Kind.LONE_SURROGATE, string.start(), "a string holds half of a surrogate pair");
  }
}
