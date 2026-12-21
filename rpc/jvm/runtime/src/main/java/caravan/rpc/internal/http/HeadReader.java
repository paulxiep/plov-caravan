package caravan.rpc.internal.http;

import java.io.EOFException;
import java.io.IOException;
import java.io.InputStream;
import java.net.ProtocolException;
import java.util.ArrayList;
import java.util.List;

/**
 * Reads one HTTP/1.1 message head (RFC 9112, sections 2 to 5): a start line, header fields and
 * the empty line, within a bound on its bytes. Shared by the client and the listener; the start
 * line is the reader's to interpret.
 */
public final class HeadReader {
  private HeadReader() {}

  /**
   * One head as read: its start line and its fields in arrival order.
   *
   * @param startLine the status line or request line, without its line ending
   * @param fields the header fields in arrival order
   */
  public record Head(String startLine, List<HttpField> fields) {
    /** Copies the fields. */
    public Head {
      fields = List.copyOf(fields);
    }
  }

  /**
   * Reads one head from {@code in}. Empty lines before the start line are skipped (RFC 9112,
   * section 2.2) and count toward the bound. A line ends with CRLF or a bare LF. A field line
   * folded onto the line before, a field name that is not a token, a carriage return or other
   * control character inside a line, or a start line that is not visible text is refused.
   *
   * @param in the stream, positioned at the head; it is read one byte at a time, so it should
   *     buffer
   * @param maxBytes the most bytes the head may take, line endings included
   * @return the head
   * @throws EOFException when the stream ends before the head does
   * @throws ProtocolException when the head is malformed or over {@code maxBytes}
   * @throws IOException when reading fails
   */
  public static Head read(InputStream in, int maxBytes) throws IOException {
    List<String> lines = new ArrayList<>();
    StringBuilder line = new StringBuilder();
    int total = 0;
    while (true) {
      int b = in.read();
      if (b < 0) {
        throw new EOFException(total == 0 ? "end of stream before the head" : "end of stream inside the head");
      }
      if (++total > maxBytes) {
        throw new ProtocolException("head over " + maxBytes + " bytes");
      }
      if (b != '\n') {
        line.append((char) b);
        continue;
      }
      int n = line.length();
      if (n > 0 && line.charAt(n - 1) == '\r') {
        line.setLength(n - 1);
      }
      if (line.length() == 0) {
        if (lines.isEmpty()) {
          continue;
        }
        return new Head(startLine(lines.get(0)), fields(lines));
      }
      lines.add(line.toString());
      line.setLength(0);
    }
  }

  private static String startLine(String line) throws ProtocolException {
    for (int i = 0; i < line.length(); i++) {
      char c = line.charAt(i);
      if (c < 0x20 && c != '\t' || c == 0x7f) {
        throw new ProtocolException("control character in the start line");
      }
    }
    return line;
  }

  private static List<HttpField> fields(List<String> lines) throws ProtocolException {
    List<HttpField> out = new ArrayList<>(lines.size() - 1);
    for (int i = 1; i < lines.size(); i++) {
      String l = lines.get(i);
      char first = l.charAt(0);
      if (first == ' ' || first == '\t') {
        throw new ProtocolException("folded header line");
      }
      int colon = l.indexOf(':');
      if (colon <= 0) {
        throw new ProtocolException("header line without a name and a colon");
      }
      String name = l.substring(0, colon);
      if (!HttpSyntax.isToken(name)) {
        throw new ProtocolException("header name is not a token");
      }
      String value = HttpSyntax.trimOws(l.substring(colon + 1));
      if (!HttpSyntax.isFieldValue(value)) {
        throw new ProtocolException("control character in the value of " + name);
      }
      out.add(new HttpField(name, value));
    }
    return out;
  }
}
