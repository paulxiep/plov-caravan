package caravan.rpc.internal.server;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertTrue;

import org.junit.jupiter.api.Test;

/**
 * The check the repository's Rust driver makes of every described provider ({@code
 * conformance-rust-unsent-body}), made here in the JVM on the standalone and the mounted socket:
 * a call whose {@code X-Caravan-Rpc-Interface} is refused, sent with a {@code Content-Length} and
 * none of its body, gets the whole {@code 400 interface-mismatch} naming the served identity
 * exactly once as a token; the control, with a served header, gets no answer while its body is
 * unsent and {@code 200} with a {@code null} result once it is sent.
 */
class UnsentBodyTest {
  private static final String BODY = "{\"args\":{}}";
  private static final String REFUSED = "Conformance@1.3.0";
  private static final String SERVED = "Conformance@1.1.0";

  private final Fixture fixture = new Fixture();

  /** How often {@code token} stands in {@code text} as a whole token: not next to a letter, a digit, {@code @ . _ - +}. */
  static int tokenCount(String text, String token) {
    int n = 0;
    for (int at = text.indexOf(token); at >= 0; at = text.indexOf(token, at + 1)) {
      boolean before = at == 0 || !inToken(text.charAt(at - 1));
      int end = at + token.length();
      boolean after = end == text.length() || !inToken(text.charAt(end));
      if (before && after) {
        n++;
      }
    }
    return n;
  }

  private static boolean inToken(char c) {
    return Character.isLetterOrDigit(c) || "@._-+".indexOf(c) >= 0;
  }

  private static void check(String where, int port) {
    String head = "POST /_caravan/rpc/Conformance/ping HTTP/1.1\r\nHost: 127.0.0.1\r\nX-Caravan-Rpc-Version: 2\r\nAuthorization: Bearer " + Fixture.TOKEN
        + "\r\nContent-Type: application/json\r\nContent-Length: " + BODY.length() + "\r\nX-Caravan-Rpc-Interface: ";
    try (RawClient refused = new RawClient(port).reading(); RawClient control = new RawClient(port).reading()) {
      refused.send(head + REFUSED + "\r\n\r\n");
      int status = refused.awaitAnswer(3000);
      String body = refused.finals().isEmpty() ? "" : refused.finals().get(0).body();
      assertEquals(400, status, where + ": " + refused.text());
      assertTrue(body.contains("\"code\":\"interface-mismatch\""), body);
      assertEquals(1, tokenCount(body, Fixture.IDENTITY), body);

      control.send(head + SERVED + "\r\n\r\n");
      Fixture.sleep(500);
      int before = control.bytes();
      control.send(BODY);
      int after = control.awaitAnswer(3000);
      assertEquals(0, before, where + ": an answer came while the body was unsent: " + control.text());
      assertEquals(200, after, control.text());
      assertEquals("{\"ok\":true,\"result\":null}", control.finals().get(0).body());
      System.out.println("PASS unsent-body where=" + where + " jdk=" + Fixture.jdk() + " refused=" + status + " " + body + " control: nothing while unsent, then "
          + after);
    }
  }

  @Test
  void onTheListener() throws Exception {
    try (Listener l = fixture.listen(ListenerLimits.defaults())) {
      check("listener", l.address().getPort());
    }
  }

  @Test
  void onTheMount() throws Exception {
    try (Host host = new Host(fixture)) {
      check("mount", host.port());
    }
  }
}
