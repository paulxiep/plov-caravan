package caravan.rpc.internal.json;

/**
 * Strings as JSON writes them: RFC 8785's escapes, which are ECMAScript's {@code JSON.stringify}
 * ({@code wire/interface.md} §10), and the one order of strings, by UTF-16 code units.
 */
public final class JsonStrings {
  private JsonStrings() {}

  private static final char[] HEX = "0123456789abcdef".toCharArray();

  /**
   * {@code text} as a JSON string, quotes included: {@code "} and {@code \} escaped, U+0008,
   * U+0009, U+000A, U+000C and U+000D as their short escapes, every other character below U+0020
   * as a backslash, {@code u00} and two lowercase hexadecimal digits, every other character as
   * itself. Half of a surrogate pair is written as such an escape of four lowercase digits, as
   * {@code JSON.stringify} writes it; a
   * writer that must not send one checks with {@link #hasLoneSurrogate} first.
   */
  public static String quote(String text) {
    StringBuilder out = new StringBuilder(text.length() + 2);
    appendQuoted(out, text);
    return out.toString();
  }

  /** Appends {@code text} as {@link #quote} spells it. */
  public static void appendQuoted(StringBuilder out, String text) {
    out.append('"');
    int length = text.length();
    for (int i = 0; i < length; i += 1) {
      char c = text.charAt(i);
      switch (c) {
        case '"':
          out.append("\\\"");
          break;
        case '\\':
          out.append("\\\\");
          break;
        case '\b':
          out.append("\\b");
          break;
        case '\t':
          out.append("\\t");
          break;
        case '\n':
          out.append("\\n");
          break;
        case '\f':
          out.append("\\f");
          break;
        case '\r':
          out.append("\\r");
          break;
        default:
          if (c < 0x20) {
            unicodeEscape(out, c);
          } else if (Character.isHighSurrogate(c)) {
            if (i + 1 < length && Character.isLowSurrogate(text.charAt(i + 1))) {
              out.append(c).append(text.charAt(i + 1));
              i += 1;
            } else {
              unicodeEscape(out, c);
            }
          } else if (Character.isLowSurrogate(c)) {
            unicodeEscape(out, c);
          } else {
            out.append(c);
          }
      }
    }
    out.append('"');
  }

  private static void unicodeEscape(StringBuilder out, char c) {
    out.append("\\u")
        .append(HEX[(c >> 12) & 0xf])
        .append(HEX[(c >> 8) & 0xf])
        .append(HEX[(c >> 4) & 0xf])
        .append(HEX[c & 0xf]);
  }

  /** Whether {@code text} holds half of a surrogate pair: a high one not followed by a low one, or a low one alone. */
  public static boolean hasLoneSurrogate(String text) {
    int length = text.length();
    for (int i = 0; i < length; i += 1) {
      char c = text.charAt(i);
      if (Character.isHighSurrogate(c)) {
        if (i + 1 < length && Character.isLowSurrogate(text.charAt(i + 1))) {
          i += 1;
        } else {
          return true;
        }
      } else if (Character.isLowSurrogate(c)) {
        return true;
      }
    }
    return false;
  }

  /**
   * Compares by UTF-16 code units, with no normalization (RFC 8785 §3.2.3): U+10000, the pair
   * {@code D800 DC00}, sorts before U+E000. This is {@link String#compareTo}.
   */
  public static int compare(String a, String b) {
    return a.compareTo(b);
  }
}
