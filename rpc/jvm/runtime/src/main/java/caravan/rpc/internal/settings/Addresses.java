package caravan.rpc.internal.settings;

import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

/**
 * The addresses a process setting may hold ({@code wire/startup-v2.md} §3, §6, §8), checked by
 * hand and the same in every SDK: a base address ({@code http} or {@code https}, a host, an
 * optional port, an optional trailing {@code /}), a bind address ({@code host:port}) and a port.
 *
 * <p>A host whose last label is a number must be an IPv4 address that the WHATWG URL parser
 * accepts (decimal, {@code 0x} hexadecimal or leading-zero octal parts), so that every SDK reads
 * the same setting as the same peer; a bracketed host must be an IPv6 address in RFC 4291 text
 * form.
 */
public final class Addresses {
  private Addresses() {}

  private static final Pattern DOTTED_OCTET = Pattern.compile("0|[1-9][0-9]{0,2}");
  private static final Pattern HEXTET = Pattern.compile("[0-9A-Fa-f]{1,4}");
  private static final String HOST = "(\\[[0-9A-Fa-f:.]*:[0-9A-Fa-f:.]*\\]|[A-Za-z0-9.-]+)";
  private static final Pattern BASE_ADDRESS = Pattern.compile("(https?)://" + HOST + "(?::([0-9]{1,5}))?/?");
  private static final Pattern BIND_ADDRESS = Pattern.compile(HOST + ":([1-9][0-9]{0,4})");
  private static final Pattern PORT = Pattern.compile("[1-9][0-9]{0,4}");
  private static final Pattern DIGITS = Pattern.compile("[0-9]+");
  private static final Pattern HEX_DIGITS = Pattern.compile("[0-9A-Fa-f]+");
  private static final Pattern OCTAL_DIGITS = Pattern.compile("[0-7]+");

  /** An accepted base address: {@code port} is -1 when the address names none. */
  public record BaseAddress(String scheme, String host, int port) {}

  /** An accepted bind address; an IPv6 host keeps its brackets. */
  public record BindAddress(String host, int port) {}

  /** A decimal {@code 1} to {@code 65535} with no sign, space or leading zero ({@code PORT}); otherwise -1. */
  public static int parsePort(String text) {
    if (!PORT.matcher(text).matches()) {
      return -1;
    }
    int port = Integer.parseInt(text);
    return port <= 65535 ? port : -1;
  }

  private static boolean isDottedQuad(String text) {
    String[] octets = text.split("\\.", -1);
    if (octets.length != 4) {
      return false;
    }
    for (String octet : octets) {
      if (!DOTTED_OCTET.matcher(octet).matches() || Integer.parseInt(octet) > 255) {
        return false;
      }
    }
    return true;
  }

  /** RFC 4291 §2.2 text form: eight groups, {@code ::} for one or more zero groups at most once, a dotted quad last. */
  public static boolean isIPv6(String text) {
    String[] halves = text.split("::", -1);
    if (halves.length > 2) {
      return false;
    }
    List<String> groups = new ArrayList<>();
    for (String half : halves) {
      if (!half.isEmpty()) {
        groups.addAll(Arrays.asList(half.split(":", -1)));
      }
    }
    String last = groups.isEmpty() ? null : groups.get(groups.size() - 1);
    boolean embedded = last != null && last.contains(".");
    if (embedded && (!text.endsWith(last) || text.endsWith("::"))) {
      return false;
    }
    List<String> hextets = embedded ? groups.subList(0, groups.size() - 1) : groups;
    for (String group : hextets) {
      if (!HEXTET.matcher(group).matches()) {
        return false;
      }
    }
    if (embedded && !isDottedQuad(last)) {
      return false;
    }
    int count = hextets.size() + (embedded ? 2 : 0);
    return halves.length == 2 ? count <= 7 : count == 8;
  }

  /**
   * The URL standard's IPv4 number: decimal, {@code 0x} hexadecimal, or leading-zero octal; an
   * empty rest after the prefix is 0. Null when the part is no number. The value may exceed a
   * 32-bit address; it is compared afterwards.
   */
  private static Double ipv4Number(String part) {
    if (part.isEmpty()) {
      return null;
    }
    int radix = 10;
    String digits = part;
    if (part.startsWith("0x") || part.startsWith("0X")) {
      radix = 16;
      digits = part.substring(2);
    } else if (part.length() >= 2 && part.startsWith("0")) {
      radix = 8;
      digits = part.substring(1);
    }
    if (digits.isEmpty()) {
      return 0.0;
    }
    Pattern pattern = radix == 16 ? HEX_DIGITS : radix == 8 ? OCTAL_DIGITS : DIGITS;
    if (!pattern.matcher(digits).matches()) {
      return null;
    }
    return new java.math.BigInteger(digits, radix).doubleValue();
  }

  /** A trailing dot is dropped unless it is the whole host. */
  private static List<String> withoutTrailingDot(List<String> labels) {
    return labels.size() > 1 && labels.get(labels.size() - 1).isEmpty() ? labels.subList(0, labels.size() - 1) : labels;
  }

  private static boolean endsInNumber(List<String> labels) {
    List<String> parts = withoutTrailingDot(labels);
    String last = parts.isEmpty() ? null : parts.get(parts.size() - 1);
    return last != null && !last.isEmpty() && (DIGITS.matcher(last).matches() || ipv4Number(last) != null);
  }

  private static boolean ipv4Parses(List<String> labels) {
    List<String> parts = withoutTrailingDot(labels);
    if (parts.size() > 4) {
      return false;
    }
    Double last = ipv4Number(parts.get(parts.size() - 1));
    if (last == null) {
      return false;
    }
    for (String part : parts.subList(0, parts.size() - 1)) {
      Double n = ipv4Number(part);
      if (n == null || n > 255) {
        return false;
      }
    }
    return last < Math.pow(256, 5 - parts.size());
  }

  private static boolean isDomain(String host) {
    List<String> labels = Arrays.asList(host.split("\\.", -1));
    return !endsInNumber(labels) || ipv4Parses(labels);
  }

  private static boolean isHost(String host) {
    return host.startsWith("[") ? isIPv6(host.substring(1, host.length() - 1)) : isDomain(host);
  }

  /** {@code http} or {@code https}, a host, an optional port and an optional trailing {@code /}, nothing else; otherwise null. */
  public static BaseAddress parseBaseAddress(String text) {
    Matcher match = BASE_ADDRESS.matcher(text);
    if (!match.matches() || !isHost(match.group(2))) {
      return null;
    }
    String digits = match.group(3);
    int port = digits == null ? -1 : Integer.parseInt(digits);
    if (digits != null && (port < 1 || port > 65535)) {
      return null;
    }
    return new BaseAddress(match.group(1), match.group(2), port);
  }

  /** The host and port of {@code host:port} ({@code CARAVAN_RPC_BIND_ADDR}); an IPv6 host is bracketed and kept so. */
  public static BindAddress parseBindAddress(String text) {
    Matcher match = BIND_ADDRESS.matcher(text);
    if (!match.matches()) {
      return null;
    }
    String host = match.group(1);
    int port = parsePort(match.group(2));
    if (port < 0) {
      return null;
    }
    return host.startsWith("[") && !isIPv6(host.substring(1, host.length() - 1)) ? null : new BindAddress(host, port);
  }
}
