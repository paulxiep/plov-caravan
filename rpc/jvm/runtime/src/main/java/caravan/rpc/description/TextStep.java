package caravan.rpc.description;

import caravan.rpc.internal.json.JsonNode;
import caravan.rpc.internal.json.JsonReader;
import caravan.rpc.internal.json.JsonStrings;
import caravan.rpc.internal.json.Utf8;
import java.util.HashSet;
import java.util.Set;

/** Step 1 of reading: the bytes as a JSON text ({@code wire/interface.md} §12, §13). */
final class TextStep {
  private TextStep() {}

  /** Arrays and objects nest at most this deep, the top-level object being 1. */
  static final int MAX_DEPTH = 256;

  private static boolean startsWithBom(byte[] bytes) {
    return bytes.length >= 3 && (bytes[0] & 0xff) == 0xef && (bytes[1] & 0xff) == 0xbb && (bytes[2] & 0xff) == 0xbf;
  }

  /**
   * UTF-8 over the whole file, then no byte-order mark, then one JSON value, then (in file order)
   * no lone surrogate, no duplicate key and no equal entries in a sorted list. With {@code
   * allowBom} (the formatter) a leading byte-order mark is skipped.
   *
   * @throws DescriptionException at the first fault
   */
  static JsonNode read(byte[] bytes, boolean allowBom) {
    int bad = Utf8.firstInvalid(bytes);
    if (bad >= 0) {
      throw Faults.at(bytes, bad, Rule.UTF8, "UTF-8", "the file is not valid UTF-8; save it as UTF-8");
    }
    int start = 0;
    if (startsWithBom(bytes)) {
      if (!allowBom) {
        throw Faults.at(bytes, 0, Rule.BOM, "{", "the file starts with a byte-order mark; remove it (the format command does)");
      }
      start = 3;
    }
    JsonReader.Result parsed = JsonReader.parse(bytes, new JsonReader.Options(start, MAX_DEPTH, JsonReader.OutOfRange.FAULT));
    if (parsed instanceof JsonReader.Failed) {
      JsonReader.SyntaxFault fault = ((JsonReader.Failed) parsed).fault();
      throw Faults.at(
          bytes, fault.offset(), Rule.JSON_SYNTAX, "JSON", "the file is not one JSON value: " + fault.reason() + "; correct the JSON syntax");
    }
    JsonNode root = ((JsonReader.Parsed) parsed).value();
    check(bytes, root, Role.ROOT);
    return root;
  }

  private static DescriptionException lone(byte[] bytes, JsonNode.StringNode node) {
    return Faults.at(
        bytes,
        node.start(),
        Rule.LONE_SURROGATE,
        "no lone surrogate",
        "the string holds half of a surrogate pair; write the whole character or remove the escape");
  }

  /** Duplicate keys, lone surrogates and equal entries of a sorted list, in file order. */
  private static void check(byte[] bytes, JsonNode node, Role role) {
    if (node instanceof JsonNode.StringNode) {
      if (((JsonNode.StringNode) node).lone()) {
        throw lone(bytes, (JsonNode.StringNode) node);
      }
    } else if (node instanceof JsonNode.ObjectNode) {
      Set<String> seen = new HashSet<>();
      for (JsonNode.Member member : ((JsonNode.ObjectNode) node).members()) {
        JsonNode.StringNode key = member.key();
        if (key.lone()) {
          throw lone(bytes, key);
        }
        if (!seen.add(key.value())) {
          String spelled = JsonStrings.quote(key.value());
          throw Faults.at(
              bytes, key.start(), Rule.DUPLICATE_KEY, "no second " + spelled, "the object has a second member " + spelled + "; keep one of them");
        }
        check(bytes, member.value(), role.member(key.value()));
      }
    } else if (node instanceof JsonNode.ArrayNode) {
      boolean sorted = role.isSortedStrings();
      Set<String> entries = new HashSet<>();
      for (JsonNode item : ((JsonNode.ArrayNode) node).items()) {
        check(bytes, item, role.element());
        if (sorted && item instanceof JsonNode.StringNode) {
          String value = ((JsonNode.StringNode) item).value();
          if (!entries.add(value)) {
            String spelled = JsonStrings.quote(value);
            throw Faults.at(
                bytes, item.start(), Rule.DUPLICATE_ENTRY, "no second " + spelled, "the sorted list holds " + spelled + " twice; keep one");
          }
        }
      }
    }
  }
}
