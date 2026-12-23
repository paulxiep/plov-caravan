package caravan.rpc.internal.server;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertInstanceOf;
import static org.junit.jupiter.api.Assertions.assertTrue;

import caravan.rpc.internal.dispatch.Dispatcher;
import caravan.rpc.internal.http.HeadReader;
import caravan.rpc.internal.http.HttpField;
import java.util.ArrayList;
import java.util.List;
import org.junit.jupiter.api.Test;

/** What a request head means to the listener's HTTP layer, without a socket. */
class RequestsTest {
  private static Requests.Parsed parse(String startLine, String... fields) {
    List<HttpField> list = new ArrayList<>();
    for (int i = 0; i < fields.length; i += 2) {
      list.add(new HttpField(fields[i], fields[i + 1]));
    }
    return Requests.parse(new HeadReader.Head(startLine, list));
  }

  private static Requests.Request request(String startLine, String... fields) {
    return assertInstanceOf(Requests.Request.class, parse(startLine, fields));
  }

  private static int refused(String startLine, String... fields) {
    return assertInstanceOf(Requests.Refused.class, parse(startLine, fields)).status();
  }

  @Test
  void framing() {
    assertEquals(Dispatcher.Framing.NONE, request("POST / HTTP/1.1", "Host", "x").framing());
    assertEquals(Dispatcher.Framing.length(5), request("POST / HTTP/1.1", "Host", "x", "Content-Length", "5").framing());
    assertEquals(Dispatcher.Framing.length(5), request("POST / HTTP/1.1", "Host", "x", "Content-Length", "5", "content-length", "005").framing());
    assertEquals(Dispatcher.Framing.INVALID, request("POST / HTTP/1.1", "Host", "x", "Content-Length", "5", "Content-Length", "6").framing());
    assertEquals(Dispatcher.Framing.INVALID, request("POST / HTTP/1.1", "Host", "x", "Content-Length", "-1").framing());
    assertEquals(Dispatcher.Framing.CHUNKED, request("POST / HTTP/1.1", "Host", "x", "Transfer-Encoding", "Chunked").framing());
    assertEquals(400, refused("POST / HTTP/1.1", "Host", "x", "Transfer-Encoding", "chunked", "Content-Length", "5"));
    assertEquals(400, refused("POST / HTTP/1.1", "Host", "x", "Transfer-Encoding", "gzip, chunked"));
    assertEquals(400, refused("POST / HTTP/1.0", "Transfer-Encoding", "chunked"));
    assertFalse(Requests.hasBody(Dispatcher.Framing.length(0)));
    assertTrue(Requests.hasBody(Dispatcher.Framing.INVALID));
  }

  @Test
  void requestLine() {
    Requests.Request r = request("GET /_caravan/health?x=1 HTTP/1.1", "Host", "x");
    assertEquals("/_caravan/health?x=1", r.target());
    assertTrue(r.http11() && r.keepAlive() && !r.expectsContinue());
    assertFalse(request("GET / HTTP/1.0").keepAlive());
    assertFalse(request("GET / HTTP/1.1", "Host", "x", "Connection", "keep-alive, Close").keepAlive());
    assertTrue(request("POST / HTTP/1.1", "Host", "x", "Expect", "100-Continue").expectsContinue());
    assertFalse(request("POST / HTTP/1.0", "Expect", "100-continue").expectsContinue());
    assertEquals(400, refused("GET / HTTP/1.1"));
    assertEquals(400, refused("GET / HTTP/1.1", "Host", "a", "host", "b"));
    assertEquals(400, refused("GET /"));
    assertEquals(400, refused("G(T / HTTP/1.1", "Host", "x"));
    assertEquals(400, refused("GET / x HTTP/1.1", "Host", "x"));
    assertEquals(505, refused("GET / HTTP/2.0", "Host", "x"));
    assertEquals(400, refused("GET / HTTPS/1.1", "Host", "x"));
  }

  @Test
  void originForm() {
    assertEquals("/a/b?q", Requests.originForm("/a/b?q"));
    assertEquals("/a/b?q", Requests.originForm("http://h:1/a/b?q"));
    assertEquals("/", Requests.originForm("http://h"));
    assertEquals("/?q", Requests.originForm("http://h?q"));
    assertEquals("*", Requests.originForm("*"));
    assertEquals("h:443", Requests.originForm("h:443"));
  }

  @Test
  void canonicalRoutes() {
    for (String yes : List.of("/_caravan/", "/_caravan/health", "/_caravan/rpc/Billing/charge")) {
      assertTrue(Requests.isCanonicalRoute(yes), yes);
    }
    for (String no : List.of("/_caravanx", "/about", "/_caravan/../about", "/_caravan/./health", "/_caravan//health", "/_caravan/rpc/%42illing/charge",
        "/_caravan/rpc\\x", "/_caravan/rpc/..")) {
      assertFalse(Requests.isCanonicalRoute(no), no);
    }
    assertFalse(Requests.isCanonicalRoute(null));
  }
}
