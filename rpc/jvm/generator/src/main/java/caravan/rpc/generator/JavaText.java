package caravan.rpc.generator;

import java.util.ArrayList;
import java.util.List;

/**
 * Java string literals as the generator writes them.
 *
 * <p>Below the head, a literal is written in ASCII: a character outside printable ASCII is an
 * escape ({@code \n}, an octal escape for other control characters, a backslash, {@code u} and four
 * hexadecimal digits from U+0080 on), so the file compiles the same under any source encoding. The
 * head is read by the wagon list, where a backslash followed by {@code u} is not allowed: there a literal keeps its
 * characters as UTF-8 and escapes only {@code "} and {@code \}.
 *
 * <p>A class file holds a string constant whose modified UTF-8 form is at most {@link
 * #CONSTANT_BYTES} bytes. In the body, every text is written by {@link #expression}: one literal,
 * or, for a longer text, pieces below {@link #PIECE_BYTES} joined at run time ({@code
 * caravan.rpc.generated.Plumbing.text}), never by {@code +}, which the compiler would fold back
 * into one constant. The only other writers are {@link #pieceLiterals}, for the description's own
 * text, whose pieces are below the limit by construction, and {@link #headLiteral}, for the head's
 * annotation, which must be a constant and refuses a text that one constant cannot hold. The
 * literal itself is private, so no other path writes a string the limit could break.
 */
final class JavaText {
  private JavaText() {}

  /** The most bytes of modified UTF-8 one constant of a class file holds. */
  static final int CONSTANT_BYTES = 65_535;

  /** The most bytes of modified UTF-8 in one piece of a split text. */
  static final int PIECE_BYTES = 60_000;

  /** {@code text} as one literal of the body, which the caller has split below the limit. */
  private static String literal(String text) {
    StringBuilder out = new StringBuilder(text.length() + 2).append('"');
    for (int i = 0; i < text.length(); i++) {
      char c = text.charAt(i);
      switch (c) {
        case '"':
          out.append("\\\"");
          break;
        case '\\':
          out.append("\\\\");
          break;
        case '\n':
          out.append("\\n");
          break;
        case '\r':
          out.append("\\r");
          break;
        case '\t':
          out.append("\\t");
          break;
        case '\b':
          out.append("\\b");
          break;
        case '\f':
          out.append("\\f");
          break;
        default:
          if (c < 0x20 || c == 0x7f) {
            String octal = Integer.toOctalString(c);
            out.append('\\').append("0".repeat(3 - octal.length())).append(octal);
          } else if (c < 0x7f) {
            out.append(c);
          } else {
            String hex = Integer.toHexString(c);
            out.append("\\u").append("0".repeat(4 - hex.length())).append(hex);
          }
      }
    }
    return out.append('"').toString();
  }

  /**
   * {@code text} as one literal of the head: UTF-8 kept, {@code "} and {@code \} escaped. Control
   * characters are refused before.
   *
   * @throws Refusal when one constant cannot hold {@code text}
   */
  static String headLiteral(String text) {
    int bytes = modifiedLength(text);
    if (bytes > CONSTANT_BYTES) {
      throw new Refusal("the generated file's marker would hold a text of " + bytes + " bytes, which one class-file constant cannot hold (at most "
          + CONSTANT_BYTES + ")");
    }
    return '"' + text.replace("\\", "\\\\").replace("\"", "\\\"") + '"';
  }

  /** The bytes of {@code text} in modified UTF-8, as a class file stores a constant, a name or a descriptor. */
  static int modifiedLength(String text) {
    int bytes = 0;
    for (int i = 0; i < text.length(); i++) {
      bytes += modifiedBytes(text.charAt(i));
    }
    return bytes;
  }

  /** The bytes of {@code c} in modified UTF-8, as a class file stores a constant. */
  private static int modifiedBytes(char c) {
    if (c != 0 && c < 0x80) {
      return 1;
    }
    return c < 0x800 ? 2 : 3;
  }

  /** {@code text} split into pieces of at most {@code limit} bytes of modified UTF-8, never inside a surrogate pair. */
  static List<String> pieces(String text, int limit) {
    List<String> out = new ArrayList<>();
    int start = 0;
    int bytes = 0;
    for (int i = 0; i < text.length(); i++) {
      char c = text.charAt(i);
      int size = modifiedBytes(c);
      boolean pair = Character.isHighSurrogate(c) && i + 1 < text.length() && Character.isLowSurrogate(text.charAt(i + 1));
      int needed = pair ? size + modifiedBytes(text.charAt(i + 1)) : size;
      if (bytes + needed > limit) {
        out.add(text.substring(start, i));
        start = i;
        bytes = 0;
      }
      bytes += needed;
      if (pair) {
        i++;
      }
    }
    if (start < text.length() || out.isEmpty()) {
      out.add(text.substring(start));
    }
    return out;
  }

  /** {@code text} as an expression of the body: one literal, or the joining of its pieces. */
  static String expression(String text) {
    List<String> pieces = pieces(text, PIECE_BYTES);
    if (pieces.size() == 1) {
      return literal(text);
    }
    StringBuilder out = new StringBuilder("caravan.rpc.generated.Plumbing.text(");
    for (int i = 0; i < pieces.size(); i++) {
      out.append(i == 0 ? "" : ", ").append(literal(pieces.get(i)));
    }
    return out.append(')').toString();
  }

  /** The pieces of {@code text}, each as one literal below the limit, for a caller that lays them out itself as the arguments of {@code Plumbing.text}. */
  static List<String> pieceLiterals(String text) {
    List<String> out = new ArrayList<>();
    for (String piece : pieces(text, PIECE_BYTES)) {
      out.add(literal(piece));
    }
    return out;
  }

  /** How many pieces {@code text} is written in. */
  static int pieceCount(String text) {
    return pieces(text, PIECE_BYTES).size();
  }
}
