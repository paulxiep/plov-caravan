package caravan.rpc.internal.wire;

import java.math.BigInteger;
import java.util.HashSet;
import java.util.Locale;
import java.util.Set;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

/**
 * What both sides of Wire 2 read ({@code wire/wire-v2.md} §1, §2, §4 step 5, §5): the paths, the
 * header names, the media type rule, and the interface version rule.
 */
public final class Wire {
  private Wire() {}

  public static final String WIRE_VERSION = "2";
  public static final String RPC_PREFIX = "/_caravan/rpc/";
  public static final String HEALTH_PATH = "/_caravan/health";
  public static final String HEADER_VERSION = "X-Caravan-Rpc-Version";
  public static final String HEADER_INTERFACE = "X-Caravan-Rpc-Interface";

  // HTTP parameter values are tokens or quoted strings (RFC 9110 §5.6.6); a header value's
  // bytes 0x80 to 0xFF are the characters U+0080 to U+00FF.
  private static final String TOKEN = "[A-Za-z0-9!#$%&'*+.^_`|~-]+";
  private static final String QUOTED = "\"(?:[\\t !#-\\[\\]-~\\x80-\\xff]|\\\\[\\t -~\\x80-\\xff])*\"";
  private static final String ASCII_JSON_MEDIA = "[Aa][Pp][Pp][Ll][Ii][Cc][Aa][Tt][Ii][Oo][Nn]/[Jj][Ss][Oo][Nn]";
  private static final Pattern JSON_MEDIA = Pattern.compile(ASCII_JSON_MEDIA + "(?:[ \\t]*;[ \\t]*" + TOKEN + "=(?:" + TOKEN + "|" + QUOTED + "))*");
  private static final Pattern MEDIA_PARAM = Pattern.compile("[ \\t]*;[ \\t]*(" + TOKEN + ")=(?:" + TOKEN + "|" + QUOTED + ")");

  /** {@code value} without leading and trailing HTTP optional whitespace (SP and HTAB only). */
  public static String trimOws(String value) {
    int start = 0;
    int end = value.length();
    while (start < end && (value.charAt(start) == ' ' || value.charAt(start) == '\t')) {
      start++;
    }
    while (end > start && (value.charAt(end - 1) == ' ' || value.charAt(end - 1) == '\t')) {
      end--;
    }
    return value.substring(start, end);
  }

  /** Whether a {@code Content-Type} value has the media type {@code application/json}, with RFC 9110 parameters none of which repeats. */
  public static boolean isJsonMediaType(String value) {
    if (value == null) {
      return false;
    }
    String trimmed = trimOws(value);
    if (!JSON_MEDIA.matcher(trimmed).matches()) {
      return false;
    }
    Set<String> seen = new HashSet<>();
    Matcher m = MEDIA_PARAM.matcher(trimmed);
    int from = "application/json".length();
    while (m.find(from)) {
      if (!seen.add(m.group(1).toLowerCase(Locale.ROOT))) {
        return false;
      }
      from = m.end();
    }
    return true;
  }

  private static final Pattern VERSION = Pattern.compile("(0|[1-9][0-9]*)\\.(0|[1-9][0-9]*)\\.(0|[1-9][0-9]*)");
  private static final BigInteger MAX_COMPONENT = BigInteger.valueOf(9_007_199_254_740_991L);

  /** Whether {@code text} is a version {@code M.n.p}: ASCII digits, no leading zero, each at most 2^53−1 ({@code wire/interface.md} §8). */
  public static boolean isVersion(String text) {
    Matcher m = VERSION.matcher(text);
    if (!m.matches()) {
      return false;
    }
    for (int i = 1; i <= 3; i++) {
      if (new BigInteger(m.group(i)).compareTo(MAX_COMPONENT) > 0) {
        return false;
      }
    }
    return true;
  }

  // What can belong to an identity: a token in a message is bounded on both sides by an end of
  // the message or a character outside this set.
  private static boolean identityChar(char c) {
    return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '@' || c == '.' || c == '_' || c == '+' || c == '-';
  }

  /** The offset of the first occurrence of {@code token} in {@code text} that stands as a token of its own, or -1. */
  private static int tokenAt(String text, String token) {
    if (token.isEmpty()) {
      return -1;
    }
    for (int from = 0;;) {
      int at = text.indexOf(token, from);
      if (at < 0) {
        return -1;
      }
      int end = at + token.length();
      if ((at == 0 || !identityChar(text.charAt(at - 1))) && (end == text.length() || !identityChar(text.charAt(end)))) {
        return at;
      }
      from = at + 1;
    }
  }

  // The message, unless it repeats the caller's header as a token of its own: then the identity
  // alone. The identity is taken out before looking, so a header it contains is not taken for an echo.
  private static String withoutEcho(String message, String header, String identity) {
    if (header.isEmpty()) {
      return message;
    }
    int at = tokenAt(message, identity);
    String rest = at < 0 ? message : message.substring(0, at) + " " + message.substring(at + identity.length());
    return tokenAt(rest, header) >= 0 ? identity : message;
  }

  /**
   * Step 5 for a described provider {@code name} at {@code version}: the {@code
   * interface-mismatch} message, or null when the header is served. A caller is served when it
   * sends the same name and major and a minor not above the provider's; the patch is ignored.
   * Every refusal names the provider's identity once, as a token, and never repeats the caller's
   * header as a token of its own.
   */
  public static String interfaceMismatch(String header, String name, String version) {
    String identity = name + "@" + version;
    String message;
    if (header.isEmpty()) {
      message = "missing " + HEADER_INTERFACE + " header; provider serves " + identity;
    } else {
      int at = header.indexOf('@');
      String callerVersion = at < 0 ? "" : header.substring(at + 1);
      if (at < 0 || !header.substring(0, at).equals(name)) {
        message = "interface mismatch: provider serves " + identity;
      } else if (!isVersion(callerVersion)) {
        message = "caller version is not M.n.p; provider serves " + identity;
      } else {
        String[] own = version.split("\\.");
        String[] theirs = callerVersion.split("\\.");
        if (new BigInteger(theirs[0]).equals(new BigInteger(own[0])) && new BigInteger(theirs[1]).compareTo(new BigInteger(own[1])) <= 0) {
          return null;
        }
        message = "incompatible caller version " + callerVersion + "; provider serves " + identity;
      }
    }
    return withoutEcho(message, header, identity);
  }
}
