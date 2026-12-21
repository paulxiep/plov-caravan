package caravan.rpc.internal.http;

import java.net.ProtocolException;
import java.util.List;
import java.util.OptionalLong;

/**
 * The HTTP/1.1 syntax both sides use (RFC 9110, RFC 9112): tokens, field values, optional white
 * space and {@code Content-Length}. Every check is on bytes, one {@code char} per byte; nothing
 * here folds case beyond ASCII.
 */
public final class HttpSyntax {
  /** The longest {@code Content-Length} read, in digits after leading zeros: 18 fit in a long. */
  private static final int MAX_LENGTH_DIGITS = 18;

  private HttpSyntax() {}

  /**
   * Whether {@code c} is a {@code tchar} (RFC 9110, section 5.6.2).
   *
   * @param c a character
   * @return whether it may stand in a token
   */
  public static boolean isTokenChar(char c) {
    if (c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
      return true;
    }
    return "!#$%&'*+-.^_`|~".indexOf(c) >= 0;
  }

  /**
   * Whether {@code s} is a non-empty token.
   *
   * @param s a string
   * @return whether it is a token
   */
  public static boolean isToken(String s) {
    if (s.isEmpty()) {
      return false;
    }
    for (int i = 0; i < s.length(); i++) {
      if (!isTokenChar(s.charAt(i))) {
        return false;
      }
    }
    return true;
  }

  /**
   * Whether {@code s} may stand as a field value: visible ASCII, {@code obs-text} bytes {@code
   * 0x80}–{@code 0xFF}, space and tab; no other control character, no character above {@code
   * 0xFF}.
   *
   * @param s a field value
   * @return whether it may be written or accepted as one
   */
  public static boolean isFieldValue(String s) {
    for (int i = 0; i < s.length(); i++) {
      char c = s.charAt(i);
      if (c < 0x20 && c != '\t' || c == 0x7f || c > 0xff) {
        return false;
      }
    }
    return true;
  }

  /**
   * {@code s} without leading and trailing optional white space (space and tab only).
   *
   * @param s a string
   * @return the string trimmed of {@code OWS}
   */
  public static String trimOws(String s) {
    int a = 0;
    int b = s.length();
    while (a < b && (s.charAt(a) == ' ' || s.charAt(a) == '\t')) {
      a++;
    }
    while (b > a && (s.charAt(b - 1) == ' ' || s.charAt(b - 1) == '\t')) {
      b--;
    }
    return s.substring(a, b);
  }

  /**
   * Whether {@code a} and {@code b} are equal ignoring ASCII case only.
   *
   * @param a a string
   * @param b a string
   * @return whether they differ in nothing but the case of ASCII letters
   */
  public static boolean asciiEqualsIgnoreCase(String a, String b) {
    if (a.length() != b.length()) {
      return false;
    }
    for (int i = 0; i < a.length(); i++) {
      if (asciiLower(a.charAt(i)) != asciiLower(b.charAt(i))) {
        return false;
      }
    }
    return true;
  }

  /**
   * {@code c} with an ASCII capital letter made small; any other character as it is.
   *
   * @param c a character
   * @return the character, lower case if it is an ASCII letter
   */
  public static char asciiLower(char c) {
    return c >= 'A' && c <= 'Z' ? (char) (c + ('a' - 'A')) : c;
  }

  /**
   * The one length the {@code Content-Length} values give, or empty when there is none. Repeated
   * fields and comma-separated lists are allowed only when every member is the same number
   * (RFC 9110, section 8.6); the digits are compared, not their values.
   *
   * @param values every {@code Content-Length} value, in order
   * @return the length, or empty when {@code values} is empty
   * @throws ProtocolException when a member is not a decimal number, the members differ, or the
   *     number does not fit in 18 digits
   */
  public static OptionalLong contentLength(List<String> values) throws ProtocolException {
    String digits = null;
    for (String value : values) {
      for (String part : value.split(",", -1)) {
        String p = trimOws(part);
        if (p.isEmpty()) {
          throw new ProtocolException("invalid Content-Length: \"" + value + "\"");
        }
        for (int i = 0; i < p.length(); i++) {
          if (p.charAt(i) < '0' || p.charAt(i) > '9') {
            throw new ProtocolException("invalid Content-Length: \"" + value + "\"");
          }
        }
        int z = 0;
        while (z < p.length() - 1 && p.charAt(z) == '0') {
          z++;
        }
        String n = p.substring(z);
        if (digits != null && !digits.equals(n)) {
          throw new ProtocolException("conflicting Content-Length values");
        }
        digits = n;
      }
    }
    if (digits == null) {
      return OptionalLong.empty();
    }
    if (digits.length() > MAX_LENGTH_DIGITS) {
      throw new ProtocolException("Content-Length too large: " + digits.length() + " digits");
    }
    return OptionalLong.of(Long.parseLong(digits));
  }
}
