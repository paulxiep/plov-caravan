package caravan.rpc.internal.server;

import caravan.rpc.internal.dispatch.Dispatcher;
import caravan.rpc.internal.http.BodyReader;
import caravan.rpc.internal.http.HeadReader;
import caravan.rpc.internal.http.HttpField;
import caravan.rpc.internal.http.HttpSyntax;
import java.net.ProtocolException;
import java.util.ArrayList;
import java.util.List;
import java.util.OptionalLong;

/**
 * What a request head means to the HTTP layer (RFC 9112): its request line, its framing, whether
 * it asks for {@code 100 Continue} and whether its connection may carry another request. A head
 * the HTTP layer cannot pass on is refused here, before the dispatcher sees it ({@code
 * wire/startup-v2.md} §10, "The HTTP layer's boundary"). Nothing here does I/O.
 */
final class Requests {
  private Requests() {}

  /** A head, read: a request to dispatch, or the HTTP layer's own refusal. */
  sealed interface Parsed permits Request, Refused {}

  /**
   * A request the dispatcher can take.
   *
   * @param method the method as received
   * @param target the request target, made origin-form (an absolute-form target loses its scheme
   *     and authority); its query, if any, is the dispatcher's to drop
   * @param http11 whether the request is HTTP/1.1 (otherwise HTTP/1.0)
   * @param fields the header fields in arrival order
   * @param framing the body's framing
   * @param expectsContinue whether the caller asked for {@code 100 Continue}
   * @param keepAlive whether the connection may carry another request after this one
   */
  record Request(String method, String target, boolean http11, List<HttpField> fields, Dispatcher.Framing framing, boolean expectsContinue,
      boolean keepAlive) implements Parsed {
    /** The head the dispatcher takes. */
    Dispatcher.Head head() {
      return new Dispatcher.Head(method, target, headers(fields), framing);
    }

    /** Whether the request carries a body, or may: its length is unknown or not zero. */
    boolean hasBody() {
      return Requests.hasBody(framing);
    }

    /** Whether the answer goes without a body ({@code HEAD}). */
    boolean headOnly() {
      return method.equals("HEAD");
    }
  }

  /**
   * The HTTP layer's refusal of a head: its status and the message of its error.
   *
   * @param status the status
   * @param message what was wrong
   */
  record Refused(int status, String message) implements Parsed {}

  /** Reads {@code head} as a request. */
  static Parsed parse(HeadReader.Head head) {
    String line = head.startLine();
    int a = line.indexOf(' ');
    int b = line.lastIndexOf(' ');
    if (a <= 0 || b <= a + 1 || line.indexOf(' ', a + 1) != b) {
      return new Refused(400, "malformed request line");
    }
    String method = line.substring(0, a);
    String target = line.substring(a + 1, b);
    String version = line.substring(b + 1);
    if (!HttpSyntax.isToken(method) || target.indexOf('\t') >= 0) {
      return new Refused(400, "malformed request line");
    }
    boolean http11;
    if (version.equals("HTTP/1.1")) {
      http11 = true;
    } else if (version.equals("HTTP/1.0")) {
      http11 = false;
    } else if (version.matches("HTTP/[0-9]\\.[0-9]")) {
      return new Refused(505, "HTTP version not supported: " + version);
    } else {
      return new Refused(400, "malformed request line");
    }
    List<HttpField> fields = head.fields();
    int hosts = HttpField.values(fields, "Host").size();
    if (hosts > 1 || http11 && hosts == 0) {
      return new Refused(400, "an HTTP/1.1 request has exactly one Host field");
    }
    List<String> codings = HttpField.values(fields, "Transfer-Encoding");
    List<String> lengths = HttpField.values(fields, "Content-Length");
    Dispatcher.Framing framing;
    if (!codings.isEmpty()) {
      if (!http11) {
        return new Refused(400, "Transfer-Encoding in an HTTP/1.0 request");
      }
      if (!lengths.isEmpty()) {
        return new Refused(400, "both Transfer-Encoding and Content-Length");
      }
      try {
        BodyReader.requireChunkedOnly(codings);
      } catch (ProtocolException e) {
        return new Refused(400, e.getMessage());
      }
      framing = Dispatcher.Framing.CHUNKED;
    } else if (!lengths.isEmpty()) {
      framing = length(lengths);
    } else {
      framing = Dispatcher.Framing.NONE;
    }
    boolean expectsContinue = http11 && hasToken(HttpField.values(fields, "Expect"), "100-continue");
    boolean keepAlive = http11 && !hasToken(HttpField.values(fields, "Connection"), "close");
    return new Request(method, originForm(target), http11, fields, framing, expectsContinue, keepAlive);
  }

  /** The framing that {@code Content-Length} values give: {@code INVALID} when they do not parse or disagree. */
  static Dispatcher.Framing length(List<String> values) {
    try {
      OptionalLong n = HttpSyntax.contentLength(values);
      return n.isPresent() ? Dispatcher.Framing.length(n.getAsLong()) : Dispatcher.Framing.NONE;
    } catch (ProtocolException e) {
      return Dispatcher.Framing.INVALID;
    }
  }

  /** Whether {@code framing} carries a body, or may. */
  static boolean hasBody(Dispatcher.Framing framing) {
    switch (framing.kind()) {
      case NONE:
        return false;
      case LENGTH:
        return framing.length() > 0;
      default:
        return true;
    }
  }

  /** The fields as the dispatcher takes them, in arrival order. */
  static List<Dispatcher.Header> headers(List<HttpField> fields) {
    List<Dispatcher.Header> out = new ArrayList<>(fields.size());
    for (HttpField f : fields) {
      out.add(new Dispatcher.Header(f.name(), f.value()));
    }
    return out;
  }

  /** Whether one of {@code values}, a comma-separated list, holds {@code token}, ignoring ASCII case. */
  static boolean hasToken(List<String> values, String token) {
    for (String value : values) {
      for (String part : value.split(",", -1)) {
        if (HttpSyntax.asciiEqualsIgnoreCase(HttpSyntax.trimOws(part), token)) {
          return true;
        }
      }
    }
    return false;
  }

  /** {@code target} without the scheme and authority of an absolute form (RFC 9112, section 3.2.2). */
  static String originForm(String target) {
    int scheme = target.indexOf("://");
    if (scheme <= 0 || target.charAt(0) == '/') {
      return target;
    }
    for (int i = 0; i < scheme; i++) {
      char c = target.charAt(i);
      if (!(Character.isLetterOrDigit(c) && c < 0x80 || c == '+' || c == '-' || c == '.')) {
        return target;
      }
    }
    int path = target.indexOf('/', scheme + 3);
    int query = target.indexOf('?', scheme + 3);
    if (path < 0 || query >= 0 && query < path) {
      return query < 0 ? "/" : "/" + target.substring(query);
    }
    return target.substring(path);
  }

  /**
   * Whether {@code rawPath} is a route the mount may answer as written: under {@code /_caravan/},
   * with no {@code .} or {@code ..} segment, no empty segment, no percent escape and no backslash.
   * A host routes by the decoded and resolved path, so a path that is not canonical may stand for
   * a route of the application's ({@code /_caravan/../about} is {@code /about}).
   */
  static boolean isCanonicalRoute(String rawPath) {
    if (rawPath == null || !rawPath.startsWith(Mount.CONTEXT) || rawPath.indexOf('%') >= 0 || rawPath.indexOf('\\') >= 0) {
      return false;
    }
    String[] segments = rawPath.substring(1).split("/", -1);
    for (int i = 0; i < segments.length; i++) {
      String s = segments[i];
      boolean last = i == segments.length - 1;
      if (s.equals(".") || s.equals("..") || s.isEmpty() && !last) {
        return false;
      }
    }
    return true;
  }
}
