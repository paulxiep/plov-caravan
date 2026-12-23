package caravan.rpc.internal.http;

import java.nio.charset.StandardCharsets;
import java.util.List;
import java.util.Locale;
import java.util.Set;

/**
 * Writes the head of one request: {@code POST <path> HTTP/1.1}, {@code Host}, the caller's fields
 * in order, {@code Content-Length} and {@code Connection: close}. Everything is checked before a
 * byte is written, so a request that cannot be written is refused before any I/O.
 */
final class RequestHead {
  /** Fields the transport writes or that would change how the request is framed or routed. */
  private static final Set<String> RESERVED =
      Set.of(
          "host",
          "content-length",
          "transfer-encoding",
          "connection",
          "expect",
          "te",
          "trailer",
          "upgrade",
          "keep-alive",
          "proxy-connection");

  private RequestHead() {}

  static byte[] write(PeerAddress peer, String path, List<HttpField> fields, int bodyLength) {
    checkPath(path);
    StringBuilder h = new StringBuilder(256);
    h.append("POST ").append(path).append(" HTTP/1.1\r\n");
    h.append("Host: ").append(peer.hostHeader()).append("\r\n");
    for (HttpField f : fields) {
      checkField(f);
      h.append(f.name()).append(": ").append(f.value()).append("\r\n");
    }
    h.append("Content-Length: ").append(bodyLength).append("\r\n");
    h.append("Connection: close\r\n\r\n");
    return h.toString().getBytes(StandardCharsets.ISO_8859_1);
  }

  private static void checkPath(String path) {
    if (path.isEmpty() || path.charAt(0) != '/') {
      throw new IllegalArgumentException("request path must begin with /: \"" + path + "\"");
    }
    for (int i = 0; i < path.length(); i++) {
      char c = path.charAt(i);
      if (c <= 0x20 || c >= 0x7f || c == '#') {
        throw new IllegalArgumentException("request path holds a character a request line cannot: \"" + path + "\"");
      }
    }
  }

  private static void checkField(HttpField f) {
    if (!HttpSyntax.isToken(f.name())) {
      throw new IllegalArgumentException("header name is not a token: \"" + f.name() + "\"");
    }
    if (RESERVED.contains(f.name().toLowerCase(Locale.ROOT))) {
      throw new IllegalArgumentException("header written by the transport or not allowed: " + f.name());
    }
    if (!HttpSyntax.isFieldValue(f.value())) {
      throw new IllegalArgumentException("header value of " + f.name() + " holds a character a field cannot");
    }
  }
}
