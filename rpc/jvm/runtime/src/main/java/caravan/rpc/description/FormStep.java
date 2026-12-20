package caravan.rpc.description;

import caravan.rpc.internal.json.JsonNode;
import caravan.rpc.internal.json.JsonStrings;
import caravan.rpc.internal.json.NumberText;
import java.util.ArrayList;
import java.util.List;

/**
 * Step 2 of reading: the byte form ({@code wire/interface.md} §10, §12, §13).
 *
 * <p>The accepted form of a JSON value is defined once, by {@link #canonicalMembers} and {@link
 * #canonicalItems}: members sorted by UTF-16 code units with the empty ones and a void result left
 * out, sorted lists sorted, the two pairs in order. {@link #check} walks the file beside that form
 * and reports the first place they differ; {@link #normalize} gives the value in that form, for the
 * formatter.
 */
final class FormStep {
  private FormStep() {}

  private static final String INDENT = "  ";
  private static final String FORMAT_HINT = "(the format command rewrites the file)";

  /** The value's first token as the accepted form writes it. */
  static String firstToken(JsonNode node) {
    if (node instanceof JsonNode.ObjectNode) {
      return "{";
    }
    if (node instanceof JsonNode.ArrayNode) {
      return "[";
    }
    if (node instanceof JsonNode.StringNode) {
      return JsonStrings.quote(((JsonNode.StringNode) node).value());
    }
    if (node instanceof JsonNode.NumberNode) {
      return NumberText.spell(((JsonNode.NumberNode) node).value());
    }
    return ((JsonNode.LiteralNode) node).literal().text();
  }

  /** The value of the first member called {@code key} of an object, or null. */
  static JsonNode member(JsonNode.ObjectNode node, String key) {
    return node.first(key);
  }

  static boolean isString(JsonNode node, String text) {
    return node instanceof JsonNode.StringNode && ((JsonNode.StringNode) node).value().equals(text);
  }

  /** {@code {"type": "null"}}: the null entry of a nullable reference, or a void result. */
  static boolean isNullType(JsonNode node) {
    if (!(node instanceof JsonNode.ObjectNode)) {
      return false;
    }
    List<JsonNode.Member> members = ((JsonNode.ObjectNode) node).members();
    return members.size() == 1 && members.get(0).key().value().equals("type") && isString(members.get(0).value(), "null");
  }

  /** The rule under which the accepted form leaves {@code m} out, or null when it keeps it. */
  private static Rule dropped(Role role, JsonNode.Member m) {
    Role.Empty empty = role.omittedWhenEmpty(m.key().value());
    if (empty == Role.Empty.OBJECT && m.value() instanceof JsonNode.ObjectNode && ((JsonNode.ObjectNode) m.value()).members().isEmpty()) {
      return Rule.EMPTY_MEMBER;
    }
    if (empty == Role.Empty.ARRAY && m.value() instanceof JsonNode.ArrayNode && ((JsonNode.ArrayNode) m.value()).items().isEmpty()) {
      return Rule.EMPTY_MEMBER;
    }
    if (role == Role.METHOD && m.key().value().equals("result") && isNullType(m.value())) {
      return Rule.VOID_RESULT;
    }
    return null;
  }

  /** The members the accepted form writes, in the order it writes them. */
  private static List<JsonNode.Member> canonicalMembers(JsonNode.ObjectNode node, Role role) {
    List<JsonNode.Member> out = new ArrayList<>();
    for (JsonNode.Member m : node.members()) {
      if (dropped(role, m) == null) {
        out.add(m);
      }
    }
    out.sort((a, b) -> JsonStrings.compare(a.key().value(), b.key().value()));
    return out;
  }

  /** The string a sorted list's element sorts by, or null when it has none. */
  private static String sortKey(JsonNode node, Role role) {
    if (role == Role.METHODS) {
      if (!(node instanceof JsonNode.ObjectNode)) {
        return null;
      }
      JsonNode name = member((JsonNode.ObjectNode) node, "name");
      return name instanceof JsonNode.StringNode ? ((JsonNode.StringNode) name).value() : null;
    }
    return node instanceof JsonNode.StringNode ? ((JsonNode.StringNode) node).value() : null;
  }

  private static boolean pairSwapped(JsonNode.ArrayNode node, Role role) {
    if (!role.isPair() || node.items().size() != 2) {
      return false;
    }
    JsonNode first = node.items().get(0);
    JsonNode second = node.items().get(1);
    if (role == Role.TYPE_KEYWORD) {
      return isString(first, "null") && !isString(second, "null");
    }
    return isNullType(first) && !isNullType(second);
  }

  /**
   * The elements as the accepted form writes them. A sorted list is sorted (stably: two methods
   * of one name keep their order, for the meaning check to refuse); one holding an entry with no
   * string to sort by stays as it is, for the structure check to refuse. A pair written null first
   * is swapped.
   */
  private static List<JsonNode> canonicalItems(JsonNode.ArrayNode node, Role role) {
    List<JsonNode> items = new ArrayList<>(node.items());
    if (role.isSortedList()) {
      for (JsonNode item : items) {
        if (sortKey(item, role) == null) {
          return items;
        }
      }
      items.sort((a, b) -> JsonStrings.compare(sortKey(a, role), sortKey(b, role)));
      return items;
    }
    if (pairSwapped(node, role)) {
      return List.of(items.get(1), items.get(0));
    }
    return items;
  }

  /** {@code node} in the accepted form, positions kept from the file for diagnostics. */
  static JsonNode normalize(JsonNode node, Role role) {
    if (node instanceof JsonNode.ObjectNode) {
      JsonNode.ObjectNode object = (JsonNode.ObjectNode) node;
      List<JsonNode.Member> members = new ArrayList<>();
      for (JsonNode.Member m : canonicalMembers(object, role)) {
        members.add(new JsonNode.Member(m.key(), m.colon(), normalize(m.value(), role.member(m.key().value()))));
      }
      return new JsonNode.ObjectNode(object.start(), object.end(), object.depth(), members);
    }
    if (node instanceof JsonNode.ArrayNode) {
      JsonNode.ArrayNode array = (JsonNode.ArrayNode) node;
      Role element = role.element();
      List<JsonNode> items = new ArrayList<>();
      for (JsonNode item : canonicalItems(array, role)) {
        items.add(normalize(item, element));
      }
      return new JsonNode.ArrayNode(array.start(), array.end(), array.depth(), items);
    }
    return node;
  }

  private static String pairFirstText(JsonNode node) {
    if (node instanceof JsonNode.ObjectNode) {
      JsonNode ref = member((JsonNode.ObjectNode) node, "$ref");
      if (ref instanceof JsonNode.StringNode) {
        return JsonStrings.quote(((JsonNode.StringNode) ref).value());
      }
    }
    return firstToken(node);
  }

  private static boolean isSpace(int b) {
    return b == 0x20 || b == 0x09 || b == 0x0a || b == 0x0d;
  }

  /** Step 2: throws the diagnostic of the first place the file departs from the accepted form. */
  static void check(byte[] bytes, JsonNode root) {
    new Walker(bytes).check(root);
  }

  private static final class Walker {
    private final byte[] bytes;

    Walker(byte[] bytes) {
      this.bytes = bytes;
    }

    /** Compares the whitespace {@code bytes[start:end]} with {@code want}; {@code next} is the token after it. */
    private void space(int start, int end, String want, String next) {
      int length = end - start;
      int i = 0;
      while (i < length && i < want.length() && bytes[start + i] == want.charAt(i)) {
        i += 1;
      }
      if (i == length && i == want.length()) {
        return;
      }
      if (i < length && bytes[start + i] == 0x0d) {
        throw Faults.at(bytes, start + i, Rule.LINE_ENDING, "\n", "lines end in LF only; remove the CR " + FORMAT_HINT);
      }
      boolean breaks = false;
      for (int j = start + 1; j < end && !breaks; j += 1) {
        breaks = bytes[j] == 0x0a || bytes[j] == 0x0d;
      }
      if (want.startsWith("\n") && length > 0 && bytes[start] == 0x0a && i >= 1 && !breaks) {
        throw Faults.at(
            bytes,
            start + 1,
            Rule.INDENTATION,
            want.substring(1),
            "indent each level by two spaces; this line takes " + (want.length() - 1) + " " + FORMAT_HINT);
      }
      String expected = want.substring(i) + next;
      throw Faults.at(
          bytes,
          start + i,
          Rule.LAYOUT,
          expected,
          "the whitespace here departs from the accepted layout; write " + JsonStrings.quote(expected) + " " + FORMAT_HINT);
    }

    /** Checks the whitespace from {@code after} to the next token; returns that token's offset. */
    private int gap(int after, String want, String next) {
      int end = after;
      while (end < bytes.length && isSpace(bytes[end])) {
        end += 1;
      }
      space(after, end, want, next);
      return end;
    }

    void check(JsonNode root) {
      if (root.start() != 0) {
        String want = firstToken(root);
        throw Faults.at(
            bytes,
            0,
            Rule.LAYOUT,
            want,
            "the file starts with " + JsonStrings.quote(want) + "; remove what comes before it " + FORMAT_HINT);
      }
      value(root, Role.ROOT, 0);
      end(root);
    }

    private void end(JsonNode root) {
      int start = root.end();
      int rest = bytes.length - start;
      if (rest == 1 && bytes[start] == 0x0a) {
        return;
      }
      int cr = -1;
      if (rest >= 1 && bytes[start] == 0x0d) {
        cr = 0;
      } else if (rest >= 2 && bytes[start] == 0x0a && bytes[start + 1] == 0x0d) {
        cr = 1;
      }
      if (cr >= 0) {
        throw Faults.at(bytes, start + cr, Rule.LINE_ENDING, "\n", "lines end in LF only; remove the CR " + FORMAT_HINT);
      }
      if (rest == 0) {
        throw Faults.at(
            bytes, start, Rule.FINAL_NEWLINE, "\n", "the file ends in exactly one LF after the final '}'; add it " + FORMAT_HINT);
      }
      if (bytes[start] == 0x0a) {
        throw Faults.at(
            bytes,
            start + 1,
            Rule.FINAL_NEWLINE,
            "",
            "the file ends in exactly one LF after the final '}'; remove what follows it " + FORMAT_HINT);
      }
      space(start, bytes.length, "\n", "");
    }

    private void value(JsonNode node, Role role, int depth) {
      if (node instanceof JsonNode.ObjectNode) {
        object((JsonNode.ObjectNode) node, role, depth);
      } else if (node instanceof JsonNode.ArrayNode) {
        array((JsonNode.ArrayNode) node, role, depth);
      } else if (node instanceof JsonNode.StringNode) {
        JsonNode.StringNode string = (JsonNode.StringNode) node;
        String want = JsonStrings.quote(string.value());
        if (!string.raw().equals(want)) {
          throw Faults.at(
              bytes,
              string.start(),
              Rule.STRING_ESCAPE,
              want,
              "write the string as " + want + ": escapes as RFC 8785 writes them, every other character as itself " + FORMAT_HINT);
        }
      } else if (node instanceof JsonNode.NumberNode) {
        JsonNode.NumberNode number = (JsonNode.NumberNode) node;
        String want = NumberText.spell(number.value());
        if (!number.raw().equals(want)) {
          throw Faults.at(
              bytes,
              number.start(),
              Rule.NUMBER_SPELLING,
              want,
              "spell the number " + want + ", as RFC 8785 (ECMAScript) spells it " + FORMAT_HINT);
        }
      }
    }

    private void object(JsonNode.ObjectNode node, Role role, int depth) {
      List<JsonNode.Member> members = node.members();
      if (members.isEmpty()) {
        gap(node.start() + 1, "", "}");
        return;
      }
      List<JsonNode.Member> order = canonicalMembers(node, role);
      int k = 0;
      int after = node.start() + 1; // just after "{" or the previous ","
      String inner = "\n" + INDENT.repeat(depth + 1);
      for (int i = 0; i < members.size(); i += 1) {
        JsonNode.Member m = members.get(i);
        JsonNode.StringNode key = m.key();
        gap(after, inner, JsonStrings.quote(key.value()));
        Rule rule = dropped(role, m);
        if (rule == Rule.EMPTY_MEMBER) {
          String spelled = JsonStrings.quote(key.value());
          throw Faults.at(
              bytes, key.start(), rule, "no " + spelled, "an empty " + spelled + " is left out; remove the member (the format command does)");
        }
        if (rule == Rule.VOID_RESULT) {
          throw Faults.at(
              bytes,
              key.start(),
              rule,
              "no \"result\"",
              "a method that returns nothing has no \"result\"; remove the member (the format command does)");
        }
        if (order.get(k) != m) {
          String want = JsonStrings.quote(order.get(k).key().value());
          throw Faults.at(
              bytes,
              key.start(),
              Rule.KEY_ORDER,
              want,
              "keys are sorted by UTF-16 code units; " + want + " belongs here (the format command sorts them)");
        }
        k += 1;
        value(key, Role.OTHER, depth + 1);
        gap(key.end(), "", ":");
        gap(m.colon() + 1, " ", firstToken(m.value()));
        value(m.value(), role.member(key.value()), depth + 1);
        if (i + 1 < members.size()) {
          after = gap(m.value().end(), "", ",") + 1;
        }
      }
      gap(members.get(members.size() - 1).value().end(), "\n" + INDENT.repeat(depth), "}");
    }

    private void array(JsonNode.ArrayNode node, Role role, int depth) {
      List<JsonNode> items = node.items();
      if (items.isEmpty()) {
        gap(node.start() + 1, "", "]");
        return;
      }
      List<JsonNode> order = canonicalItems(node, role);
      boolean swapped = pairSwapped(node, role);
      int after = node.start() + 1;
      String inner = "\n" + INDENT.repeat(depth + 1);
      Role element = role.element();
      for (int i = 0; i < items.size(); i += 1) {
        JsonNode item = items.get(i);
        gap(after, inner, firstToken(item));
        if (i == 0 && swapped) {
          String want = pairFirstText(items.get(1));
          throw Faults.at(
              bytes,
              item.start(),
              Rule.PAIR_ORDER,
              want,
              "a nullable type is written type first and null second; " + want + " belongs first (the format command swaps them)");
        }
        if (order.get(i) != item) {
          String want = JsonStrings.quote(sortKey(order.get(i), role));
          throw Faults.at(
              bytes,
              item.start(),
              Rule.LIST_ORDER,
              want,
              "this list is sorted by UTF-16 code units; " + want + " belongs here (the format command sorts it)");
        }
        value(item, element, depth + 1);
        if (i + 1 < items.size()) {
          after = gap(item.end(), "", ",") + 1;
        }
      }
      gap(items.get(items.size() - 1).end(), "\n" + INDENT.repeat(depth), "]");
    }
  }
}
