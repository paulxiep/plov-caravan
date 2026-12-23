package caravan.rpc.internal.server;

import caravan.rpc.internal.dispatch.Dispatcher;
import caravan.rpc.internal.json.JsonStrings;
import java.nio.charset.StandardCharsets;

/**
 * The bytes of an answer on the listener's own connections: the status line, the dispatcher's
 * headers, {@code Content-Length}, {@code Connection: close} when the connection ends with it, and
 * the body. Also the HTTP layer's own refusals, in the wire's error envelope. Nothing here does I/O.
 */
final class Answers {
  /** The interim answer that tells a caller to send its body. */
  static final byte[] CONTINUE = "HTTP/1.1 100 Continue\r\n\r\n".getBytes(StandardCharsets.ISO_8859_1);

  private Answers() {}

  /** The HTTP layer's refusal: {@code status}, {@code bad-request} or {@code internal}, and {@code message}. */
  static Dispatcher.Response refusal(int status, String message) {
    StringBuilder body = new StringBuilder("{\"ok\":false,\"error\":{\"code\":");
    JsonStrings.appendQuoted(body, status >= 500 && status != 505 ? "internal" : "bad-request");
    body.append(",\"message\":");
    JsonStrings.appendQuoted(body, message);
    body.append("}}");
    return new Dispatcher.Response(status, Dispatcher.ANSWER_HEADERS, body.toString().getBytes(StandardCharsets.UTF_8), 0, 0, true);
  }

  /** {@code response} as bytes: the whole answer, or its head alone when {@code headOnly}. */
  static byte[] bytes(Dispatcher.Response response, boolean close, boolean headOnly) {
    StringBuilder h = new StringBuilder(160);
    h.append("HTTP/1.1 ").append(response.status()).append(' ').append(reason(response.status())).append("\r\n");
    for (Dispatcher.Header header : response.headers()) {
      h.append(header.name()).append(": ").append(header.value()).append("\r\n");
    }
    h.append("Content-Length: ").append(response.body().length).append("\r\n");
    if (close) {
      h.append("Connection: close\r\n");
    }
    h.append("\r\n");
    byte[] head = h.toString().getBytes(StandardCharsets.ISO_8859_1);
    if (headOnly) {
      return head;
    }
    byte[] all = new byte[head.length + response.body().length];
    System.arraycopy(head, 0, all, 0, head.length);
    System.arraycopy(response.body(), 0, all, head.length, response.body().length);
    return all;
  }

  /** The reason phrase of {@code status} (RFC 9110, section 15). */
  static String reason(int status) {
    switch (status) {
      case 200:
        return "OK";
      case 400:
        return "Bad Request";
      case 401:
        return "Unauthorized";
      case 404:
        return "Not Found";
      case 405:
        return "Method Not Allowed";
      case 413:
        return "Content Too Large";
      case 500:
        return "Internal Server Error";
      case 503:
        return "Service Unavailable";
      case 505:
        return "HTTP Version Not Supported";
      default:
        return "Status";
    }
  }
}
