package caravan.rpc.internal.http;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.io.ByteArrayInputStream;
import java.io.EOFException;
import java.io.IOException;
import java.io.InputStream;
import java.net.ProtocolException;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.util.List;
import java.util.OptionalLong;
import org.junit.jupiter.api.Test;

/** The HTTP/1.1 module on bytes alone: heads, framing, syntax, the peer address and the request head. */
class Http1Test {
  private static InputStream bytes(String s) {
    return new ByteArrayInputStream(s.getBytes(StandardCharsets.ISO_8859_1));
  }

  private static List<HttpField> fields(String... nameValue) {
    List<HttpField> out = new java.util.ArrayList<>();
    for (int i = 0; i < nameValue.length; i += 2) {
      out.add(new HttpField(nameValue[i], nameValue[i + 1]));
    }
    return out;
  }

  @Test
  void aHeadKeepsEveryFieldInOrderAndTrimsOnlySpaceAndTab() throws IOException {
    HeadReader.Head h = HeadReader.read(bytes("\r\nHTTP/1.1 200 OK\r\nA: 1\nX-V: \t two \t\r\nA: 3\r\n\r\nrest"), 1024);
    assertEquals("HTTP/1.1 200 OK", h.startLine());
    assertEquals(fields("A", "1", "X-V", "two", "A", "3"), h.fields());
    assertEquals(List.of("1", "3"), HttpField.values(h.fields(), "a"));
  }

  @Test
  void aHeadIsRefusedWhenMalformedShortOrOverItsBound() {
    assertThrows(ProtocolException.class, () -> HeadReader.read(bytes("HTTP/1.1 200 OK\r\nA: 1\r\n folded\r\n\r\n"), 1024));
    assertThrows(ProtocolException.class, () -> HeadReader.read(bytes("HTTP/1.1 200 OK\r\nNo colon\r\n\r\n"), 1024));
    assertThrows(ProtocolException.class, () -> HeadReader.read(bytes("HTTP/1.1 200 OK\r\nBad Name: x\r\n\r\n"), 1024));
    assertThrows(ProtocolException.class, () -> HeadReader.read(bytes("HTTP/1.1 200 OK\r\nA: x\ry\r\n\r\n"), 1024));
    assertThrows(ProtocolException.class, () -> HeadReader.read(bytes("HTTP/1.1 200 OK\r\nA: " + "x".repeat(100) + "\r\n\r\n"), 64));
    assertThrows(EOFException.class, () -> HeadReader.read(bytes("HTTP/1.1 200 OK\r\nA: 1\r\n"), 1024));
    assertThrows(EOFException.class, () -> HeadReader.read(bytes(""), 1024));
  }

  @Test
  void contentLengthAcceptsOnlyOneRepeatedNumber() throws ProtocolException {
    assertEquals(OptionalLong.empty(), HttpSyntax.contentLength(List.of()));
    assertEquals(OptionalLong.of(5), HttpSyntax.contentLength(List.of("5")));
    assertEquals(OptionalLong.of(5), HttpSyntax.contentLength(List.of("5, 005", " 5 ")));
    assertThrows(ProtocolException.class, () -> HttpSyntax.contentLength(List.of("5", "6")));
    assertThrows(ProtocolException.class, () -> HttpSyntax.contentLength(List.of("5,")));
    assertThrows(ProtocolException.class, () -> HttpSyntax.contentLength(List.of("-1")));
    assertThrows(ProtocolException.class, () -> HttpSyntax.contentLength(List.of("1".repeat(19))));
    assertThrows(ProtocolException.class, () -> HttpSyntax.contentLength(List.of("\u0661")));
  }

  @Test
  void namesCompareInAsciiOnly() {
    assertTrue(HttpSyntax.asciiEqualsIgnoreCase("Content-Type", "content-TYPE"));
    assertFalse(HttpSyntax.asciiEqualsIgnoreCase("\u017f", "s"));
    assertFalse(HttpSyntax.asciiEqualsIgnoreCase("K", "\u212a"));
  }

  @Test
  void aBodyIsReadWholeAsFramedOrNotAtAll() throws IOException {
    byte[] ok = "hello".getBytes(StandardCharsets.UTF_8);
    assertArrayEquals(ok, BodyReader.readResponse(bytes("hello, and more"), 200, fields("Content-Length", "5"), 100));
    assertArrayEquals(ok, BodyReader.readResponse(bytes("2;x=y\r\nhe\r\n3\r\nllo\r\n0\r\nT: 1\r\n\r\n"), 200, fields("Transfer-Encoding", "Chunked"), 100));
    assertArrayEquals(ok, BodyReader.readResponse(bytes("hello"), 200, fields(), 100));
    assertArrayEquals(new byte[0], BodyReader.readResponse(bytes("ignored"), 204, fields("Content-Length", "7"), 100));
    assertArrayEquals(new byte[0], BodyReader.readResponse(bytes("ignored"), 304, fields(), 100));
    assertThrows(EOFException.class, () -> BodyReader.readResponse(bytes("hell"), 401, fields("Content-Length", "5"), 100));
    assertThrows(EOFException.class, () -> BodyReader.readResponse(bytes("5\r\nhel"), 200, fields("Transfer-Encoding", "chunked"), 100));
    assertThrows(ProtocolException.class, () -> BodyReader.readResponse(bytes("5\r\nhelloX\r\n0\r\n\r\n"), 200, fields("Transfer-Encoding", "chunked"), 100));
    assertThrows(ProtocolException.class, () -> BodyReader.readResponse(bytes("hello"), 200, fields("Content-Length", "5"), 4));
    assertThrows(ProtocolException.class, () -> BodyReader.readResponse(bytes("hello"), 200, fields(), 4));
    assertThrows(ProtocolException.class, () -> BodyReader.readResponse(bytes("5\r\nhello\r\n0\r\n\r\n"), 200, fields("Transfer-Encoding", "chunked"), 4));
    assertThrows(ProtocolException.class, () -> BodyReader.readResponse(bytes("x"), 200, fields("Transfer-Encoding", "gzip, chunked"), 100));
    assertThrows(ProtocolException.class, () -> BodyReader.readResponse(bytes("x"), 200, fields("Transfer-Encoding", "chunked", "Transfer-Encoding", "chunked"), 100));
    assertThrows(ProtocolException.class, () -> BodyReader.readResponse(bytes("\uff11\r\nh\r\n0\r\n\r\n"), 200, fields("Transfer-Encoding", "chunked"), 100));
  }

  @Test
  void aPeerAddressIsABaseAddressAndNothingElse() {
    PeerAddress a = PeerAddress.parse(URI.create("http://billing:8080/"));
    assertEquals(new PeerAddress(false, "billing", 8080, "billing:8080"), a);
    assertEquals(new PeerAddress(true, "billing_1.internal", 443, "billing_1.internal"), PeerAddress.parse(URI.create("https://billing_1.internal")));
    assertEquals(new PeerAddress(false, "::1", 9000, "[::1]:9000"), PeerAddress.parse(URI.create("http://[::1]:9000")));
    assertEquals(new PeerAddress(false, "::ffff:127.0.0.1", 80, "[::ffff:127.0.0.1]"), PeerAddress.parse(URI.create("HTTP://[::ffff:127.0.0.1]")));
    for (String bad :
        new String[] {
          "ftp://billing", "http://billing/path", "http://billing?q", "http://billing#f", "http://user@billing", "http://billing:0",
          "http://billing:65536", "http://billing:", "http://[1::2::3]", "http://[::1%25eth0]:80", "http://[fe80::1:2:3:4:5:6:7]", "mailto:x@y",
          "http:///x"
        }) {
      assertThrows(IllegalArgumentException.class, () -> PeerAddress.parse(URI.create(bad)), bad);
    }
  }

  @Test
  void theRequestHeadIsWrittenInOrderAndRefusesWhatItCannotWrite() {
    PeerAddress peer = PeerAddress.parse(URI.create("http://[::1]:9000"));
    byte[] head = RequestHead.write(peer, "/_caravan/rpc/Billing/charge", fields("X-Caravan-Rpc-Version", "2", "Authorization", "Bearer t"), 11);
    assertEquals(
        "POST /_caravan/rpc/Billing/charge HTTP/1.1\r\nHost: [::1]:9000\r\nX-Caravan-Rpc-Version: 2\r\nAuthorization: Bearer t\r\nContent-Length: 11\r\nConnection: close\r\n\r\n",
        new String(head, StandardCharsets.ISO_8859_1));
    for (String reserved : new String[] {"Host", "content-length", "Transfer-Encoding", "Connection", "Expect", "TE", "Upgrade", "Keep-Alive"}) {
      assertThrows(IllegalArgumentException.class, () -> RequestHead.write(peer, "/x", fields(reserved, "v"), 0), reserved);
    }
    assertThrows(IllegalArgumentException.class, () -> RequestHead.write(peer, "/x", fields("Bad Name", "v"), 0));
    assertThrows(IllegalArgumentException.class, () -> RequestHead.write(peer, "/x", fields("X", "a\r\nInjected: 1"), 0));
    assertThrows(IllegalArgumentException.class, () -> RequestHead.write(peer, "/x", fields("X", "\u0100"), 0));
    assertThrows(IllegalArgumentException.class, () -> RequestHead.write(peer, "x", fields(), 0));
    assertThrows(IllegalArgumentException.class, () -> RequestHead.write(peer, "/a b", fields(), 0));
  }
}
