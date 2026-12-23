package caravan.rpc.internal.http;

import java.net.URI;
import java.util.Locale;

/**
 * A peer's base address, read from a URI under the start-up contract's rule: {@code http} or
 * {@code https}, a host, an optional port, an optional trailing {@code /}, and nothing else. The
 * authority is read here rather than by {@link URI}, which gives no host for a name with {@code
 * _} in it.
 *
 * @param https whether the peer is {@code https}
 * @param host the host to look up: a name, an IPv4 literal, or an IPv6 literal without brackets
 * @param port the port, explicit or the scheme's
 * @param hostHeader the {@code Host} field's value: the host as written (an IPv6 literal in
 *     brackets) and the port when it was given
 */
record PeerAddress(boolean https, String host, int port, String hostHeader) {
  static PeerAddress parse(URI uri) {
    String scheme = uri.getScheme() == null ? "" : uri.getScheme().toLowerCase(Locale.ROOT);
    if (!scheme.equals("http") && !scheme.equals("https")) {
      throw new IllegalArgumentException("peer address must be http or https: " + uri);
    }
    if (uri.isOpaque() || uri.getRawAuthority() == null) {
      throw new IllegalArgumentException("peer address has no host: " + uri);
    }
    String path = uri.getRawPath();
    if (path != null && !path.isEmpty() && !path.equals("/")) {
      throw new IllegalArgumentException("peer address has a path: " + uri);
    }
    if (uri.getRawQuery() != null || uri.getRawFragment() != null) {
      throw new IllegalArgumentException("peer address has a query or a fragment: " + uri);
    }
    boolean https = scheme.equals("https");
    String authority = uri.getRawAuthority();
    String host;
    String hostText;
    String rest;
    if (authority.startsWith("[")) {
      int close = authority.indexOf(']');
      if (close < 0) {
        throw new IllegalArgumentException("peer address has an unclosed bracket: " + uri);
      }
      host = authority.substring(1, close);
      if (!isIpv6Literal(host)) {
        throw new IllegalArgumentException("peer address has an invalid IPv6 address: " + uri);
      }
      hostText = authority.substring(0, close + 1);
      rest = authority.substring(close + 1);
    } else {
      int colon = authority.indexOf(':');
      host = colon < 0 ? authority : authority.substring(0, colon);
      hostText = host;
      rest = colon < 0 ? "" : authority.substring(colon);
      if (!isRegName(host)) {
        throw new IllegalArgumentException("peer address has an invalid host: " + uri);
      }
    }
    int port = https ? 443 : 80;
    if (!rest.isEmpty()) {
      port = port(rest);
      if (port < 0) {
        throw new IllegalArgumentException("peer address has an invalid port: " + uri);
      }
    }
    return new PeerAddress(https, host, port, rest.isEmpty() ? hostText : hostText + ":" + port);
  }

  /** The port after a colon, 1 to 65535 in decimal; -1 when it is not one. */
  private static int port(String rest) {
    if (rest.length() < 2 || rest.length() > 6 || rest.charAt(0) != ':') {
      return -1;
    }
    int port = 0;
    for (int i = 1; i < rest.length(); i++) {
      char c = rest.charAt(i);
      if (c < '0' || c > '9') {
        return -1;
      }
      port = port * 10 + (c - '0');
    }
    return port >= 1 && port <= 65535 ? port : -1;
  }

  /** A host name: ASCII letters, digits, {@code -}, {@code .}, {@code _} and {@code ~}; not empty. */
  private static boolean isRegName(String host) {
    if (host.isEmpty()) {
      return false;
    }
    for (int i = 0; i < host.length(); i++) {
      char c = host.charAt(i);
      boolean ok = c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || "-._~".indexOf(c) >= 0;
      if (!ok) {
        return false;
      }
    }
    return true;
  }

  /**
   * An IPv6 address in RFC 4291 text form: eight groups of one to four hexadecimal digits, or
   * fewer with one {@code ::}, the last two groups possibly an IPv4 address. No zone.
   */
  static boolean isIpv6Literal(String s) {
    if (s.isEmpty() || s.indexOf('%') >= 0) {
      return false;
    }
    int doubleColon = s.indexOf("::");
    if (doubleColon >= 0 && s.indexOf("::", doubleColon + 1) >= 0) {
      return false;
    }
    String[] halves = doubleColon >= 0 ? new String[] {s.substring(0, doubleColon), s.substring(doubleColon + 2)} : new String[] {s};
    int groups = 0;
    for (int h = 0; h < halves.length; h++) {
      if (halves[h].isEmpty()) {
        continue;
      }
      String[] parts = halves[h].split(":", -1);
      for (int i = 0; i < parts.length; i++) {
        String p = parts[i];
        boolean last = h == halves.length - 1 && i == parts.length - 1;
        if (last && p.indexOf('.') >= 0) {
          if (!isIpv4(p)) {
            return false;
          }
          groups += 2;
          continue;
        }
        if (p.isEmpty() || p.length() > 4) {
          return false;
        }
        for (int k = 0; k < p.length(); k++) {
          if (Character.digit(p.charAt(k), 16) < 0 || p.charAt(k) > 'f') {
            return false;
          }
        }
        groups++;
      }
    }
    return doubleColon >= 0 ? groups <= 7 : groups == 8;
  }

  private static boolean isIpv4(String s) {
    String[] parts = s.split("\\.", -1);
    if (parts.length != 4) {
      return false;
    }
    for (String p : parts) {
      if (p.isEmpty() || p.length() > 3 || p.length() > 1 && p.charAt(0) == '0') {
        return false;
      }
      for (int i = 0; i < p.length(); i++) {
        if (p.charAt(i) < '0' || p.charAt(i) > '9') {
          return false;
        }
      }
      if (Integer.parseInt(p) > 255) {
        return false;
      }
    }
    return true;
  }
}
