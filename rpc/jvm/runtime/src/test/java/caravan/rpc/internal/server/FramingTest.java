package caravan.rpc.internal.server;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.nio.charset.StandardCharsets;
import org.junit.jupiter.api.Test;

/**
 * Repeated {@code Authorization}, conflicting and agreeing lengths, and bodies over the limit, on
 * the standalone and the mounted socket ({@code wire/startup-v2.md} §7, §10): a repeated {@code
 * Authorization} fails authentication; lengths that disagree are a {@code 400} (on the mount the
 * host may give its own); a body over the limit is a {@code 413}, before any byte of it is sent
 * when its length says so.
 */
class FramingTest {
  private static final String PATH = "/_caravan/rpc/Conformance/ping";
  private static final String VALID = "X-Caravan-Rpc-Version: 2\r\nX-Caravan-Rpc-Interface: " + Fixture.IDENTITY + "\r\nContent-Type: application/json\r\n";

  private final Fixture fixture = new Fixture();

  @org.junit.jupiter.api.AfterEach
  void nothingWasReported() {
    assertTrue(fixture.reports.isEmpty(), "a caller's behaviour is no fault to report: " + fixture.reports);
  }

  private static RawClient send(int port, String request) {
    RawClient c = new RawClient(port).reading();
    c.send(request);
    c.awaitAnswer(3000);
    return c;
  }

  private static String post(String fields, String body) {
    return "POST " + PATH + " HTTP/1.1\r\nHost: x\r\n" + VALID + fields + "\r\n" + body;
  }

  private static String auth() {
    return "Authorization: Bearer " + Fixture.TOKEN + "\r\n";
  }

  /** The cases both sockets answer alike. */
  private void common(String where, int port) {
    try (RawClient c = send(port, post(auth() + auth() + "Content-Length: 11\r\n", "{\"args\":{}}"))) {
      assertEquals(401, c.status(), where + " repeated Authorization: " + c.text());
      assertTrue(c.finals().get(0).body().contains("\"unauthenticated\""), c.text());
    }
    try (RawClient c = send(port, post(auth() + "Authorization: Bearer other\r\nContent-Length: 11\r\n", "{\"args\":{}}"))) {
      assertEquals(401, c.status(), where + " repeated Authorization, second wrong: " + c.text());
    }
    try (RawClient c = send(port, post(auth() + "Content-Length: " + (Fixture.LIMIT + 1) + "\r\n", ""))) {
      assertEquals(413, c.status(), where + " oversize length, no byte sent: " + c.text());
      assertTrue(c.finals().get(0).body().contains("\"payload-too-large\""), c.text());
      assertTrue(c.finals().get(0).closes(), "an unread body ends the connection");
    }
    String big = "10001\r\n" + new String(Fixture.zeros(0x10001), StandardCharsets.ISO_8859_1) + "\r\n0\r\n\r\n";
    try (RawClient c = send(port, post(auth() + "Transfer-Encoding: chunked\r\n", big))) {
      assertEquals(413, c.status(), where + " oversize chunked: " + c.text());
    }
    try (RawClient c = send(port, post(auth() + "Content-Length: 11\r\n", "{\"args\":{}}"))) {
      assertEquals(200, c.status(), where + " control: " + c.text());
    }
    assertEquals(1, fixture.provider.runs.get(), "only the control ran");
  }

  @Test
  void onTheListener() throws Exception {
    try (Listener l = fixture.listen(Fixture.PROBE)) {
      int port = l.address().getPort();
      common("listener", port);
      try (RawClient c = send(port, post(auth() + "Content-Length: 3\r\nContent-Length: 5\r\n", "{\"a\":1}"))) {
        assertEquals(400, c.status(), c.text());
        assertTrue(c.finals().get(0).body().contains("invalid or conflicting Content-Length"), c.text());
        assertTrue(c.finals().get(0).closes());
      }
      try (RawClient c = send(port, post("Content-Length: 3, 5\r\n", "{\"a\":1}"))) {
        assertEquals(401, c.status(), "authentication comes first: " + c.text());
      }
      for (String agreeing : new String[] {"Content-Length: 11\r\nContent-Length: 11\r\n", "Content-Length: 11, 11\r\n"}) {
        try (RawClient c = send(port, post(auth() + agreeing, "{\"args\":{}}"))) {
          assertEquals(200, c.status(), "agreeing lengths: " + c.text());
        }
      }
      try (RawClient c = send(port, post(auth() + "Content-Length: 11\r\nTransfer-Encoding: chunked\r\n", "{\"args\":{}}"))) {
        assertEquals(400, c.status(), "both framings: " + c.text());
      }
      assertEquals(3, fixture.provider.runs.get());
    }
  }

  @Test
  void onTheMount() throws Exception {
    try (Host host = new Host(fixture)) {
      int port = host.port();
      common("mount", port);
      try (RawClient c = send(port, post(auth() + "Content-Length: 3\r\nContent-Length: 5\r\n", "{\"a\":1}"))) {
        System.out.println("RESULT case=mount-conflicting-lengths jdk=" + Fixture.jdk() + " status=" + c.status() + " body=" + c.text().replace("\r\n", " | "));
        assertEquals(400, c.status(), c.text());
      }
      for (String agreeing : new String[] {"Content-Length: 11\r\nContent-Length: 11\r\n", "Content-Length: 11, 11\r\n"}) {
        try (RawClient c = send(port, post(auth() + agreeing, "{\"args\":{}}"))) {
          System.out.println("RESULT case=mount-agreeing-lengths jdk=" + Fixture.jdk() + " fields=" + agreeing.replace("\r\n", " | ") + " status=" + c.status());
          assertTrue(c.status() == 200 || c.status() == 400, "the wire core or the host's own 400: " + c.text());
        }
      }
    }
  }
}
