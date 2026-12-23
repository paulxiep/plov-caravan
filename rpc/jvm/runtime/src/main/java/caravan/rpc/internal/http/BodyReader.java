package caravan.rpc.internal.http;

import java.io.ByteArrayOutputStream;
import java.io.EOFException;
import java.io.IOException;
import java.io.InputStream;
import java.net.ProtocolException;
import java.util.Arrays;
import java.util.List;
import java.util.OptionalLong;

/**
 * Reads a message body as its head frames it (RFC 9112, section 6), within a bound on its bytes:
 * {@code Transfer-Encoding: chunked}, {@code Content-Length}, or, for a response only, everything
 * up to the end of the connection. A body is returned whole or not at all: a short or broken
 * transfer throws, and no prefix is handed on. A body over its bound throws {@link
 * BodyTooLargeException}, apart from broken framing. Shared by the client and the listener.
 */
public final class BodyReader {
  /** The longest chunk-size or trailer line read. */
  private static final int MAX_LINE = 8192;
  /** The most trailer lines read after the last chunk. */
  private static final int MAX_TRAILERS = 100;
  /** The first array a fixed-length body is read into, and the piece a chunk is read in. */
  private static final int FIRST_PIECE = 64 * 1024;

  private BodyReader() {}

  /**
   * Reads the body of a response with status {@code status} and header fields {@code fields}.
   * Responses with a {@code 1xx}, {@code 204} or {@code 304} status have none. A transfer coding
   * other than {@code chunked} alone is refused (none was asked for); {@code Transfer-Encoding}
   * overrides {@code Content-Length}; with neither, the body runs to the end of the connection.
   *
   * @param in the stream, positioned after the head
   * @param status the response status
   * @param fields the response's header fields
   * @param maxBytes the most body bytes accepted
   * @return the whole body
   * @throws EOFException when the stream ends before the body does
   * @throws ProtocolException when the framing is broken or the body is over {@code maxBytes}
   * @throws IOException when reading fails
   */
  public static byte[] readResponse(InputStream in, int status, List<HttpField> fields, long maxBytes) throws IOException {
    if (status < 200 || status == 204 || status == 304) {
      return new byte[0];
    }
    List<String> codings = HttpField.values(fields, "Transfer-Encoding");
    if (!codings.isEmpty()) {
      requireChunkedOnly(codings);
      return readChunked(in, maxBytes);
    }
    OptionalLong length = HttpSyntax.contentLength(HttpField.values(fields, "Content-Length"));
    if (length.isPresent()) {
      return readFixed(in, length.getAsLong(), maxBytes);
    }
    return readToEnd(in, maxBytes);
  }

  /**
   * Checks that the {@code Transfer-Encoding} values name {@code chunked} once and nothing else.
   *
   * @param values every {@code Transfer-Encoding} value, in order
   * @throws ProtocolException otherwise
   */
  public static void requireChunkedOnly(List<String> values) throws ProtocolException {
    int chunked = 0;
    for (String value : values) {
      for (String part : value.split(",", -1)) {
        String coding = HttpSyntax.trimOws(part);
        if (coding.isEmpty()) {
          continue;
        }
        if (!HttpSyntax.asciiEqualsIgnoreCase(coding, "chunked")) {
          throw new ProtocolException("unsupported transfer coding: " + coding);
        }
        chunked++;
      }
    }
    if (chunked != 1) {
      throw new ProtocolException("Transfer-Encoding must name chunked once");
    }
  }

  /**
   * Reads exactly {@code length} bytes.
   *
   * @param in the stream
   * @param length the declared length
   * @param maxBytes the most body bytes accepted
   * @return the body
   * @throws EOFException when the stream ends first
   * @throws BodyTooLargeException when {@code length} is over {@code maxBytes}
   * @throws IOException when reading fails
   */
  public static byte[] readFixed(InputStream in, long length, long maxBytes) throws IOException {
    if (length > maxBytes || length > Integer.MAX_VALUE - 8) {
      throw new BodyTooLargeException("body of " + length + " bytes is over the limit of " + maxBytes);
    }
    // The array starts at FIRST_PIECE and grows as bytes arrive, to at most twice what has arrived: a
    // peer that announces a large body and sends little costs what it sent, not what it announced.
    int total = (int) length;
    byte[] b = new byte[Math.min(total, FIRST_PIECE)];
    int got = 0;
    while (got < total) {
      if (got == b.length) {
        b = Arrays.copyOf(b, (int) Math.min(total, 2L * b.length));
      }
      int n = in.read(b, got, b.length - got);
      if (n < 0) {
        throw new EOFException("end of stream after " + got + " of " + length + " body bytes");
      }
      got += n;
    }
    return b;
  }

  /**
   * Reads a chunked body and its trailer section, which is dropped (RFC 9112, section 7.1).
   *
   * @param in the stream
   * @param maxBytes the most body bytes accepted, chunk data only
   * @return the body
   * @throws EOFException when the stream ends inside the body
   * @throws BodyTooLargeException when the body is over {@code maxBytes}
   * @throws ProtocolException when the framing is broken
   * @throws IOException when reading fails
   */
  public static byte[] readChunked(InputStream in, long maxBytes) throws IOException {
    ByteArrayOutputStream out = new ByteArrayOutputStream();
    while (true) {
      String line = line(in);
      int semi = line.indexOf(';');
      String hex = HttpSyntax.trimOws(semi >= 0 ? line.substring(0, semi) : line);
      if (hex.isEmpty() || hex.length() > 15) {
        throw new ProtocolException("invalid chunk size");
      }
      long size = 0;
      for (int i = 0; i < hex.length(); i++) {
        int digit = Character.digit(hex.charAt(i), 16);
        if (digit < 0 || hex.charAt(i) > 'f') {
          throw new ProtocolException("invalid chunk size");
        }
        size = size * 16 + digit;
      }
      if (size == 0) {
        for (int i = 0; !line(in).isEmpty(); i++) {
          if (i >= MAX_TRAILERS) {
            throw new ProtocolException("too many trailer lines");
          }
        }
        return out.toByteArray();
      }
      if (out.size() + size > maxBytes || out.size() + size > Integer.MAX_VALUE - 8) {
        throw new BodyTooLargeException("chunked body over the limit of " + maxBytes + " bytes");
      }
      // Read in pieces: a chunk's announced size is not allocated before its bytes arrive.
      byte[] piece = new byte[(int) Math.min(size, FIRST_PIECE)];
      for (long left = size; left > 0; ) {
        int n = in.read(piece, 0, (int) Math.min(left, piece.length));
        if (n < 0) {
          throw new EOFException("end of stream inside a chunk");
        }
        out.write(piece, 0, n);
        left -= n;
      }
      if (!line(in).isEmpty()) {
        throw new ProtocolException("no line ending after chunk data");
      }
    }
  }

  /**
   * Reads everything up to the end of the stream.
   *
   * @param in the stream
   * @param maxBytes the most bytes accepted
   * @return the bytes
   * @throws BodyTooLargeException when there are more than {@code maxBytes}
   * @throws IOException when reading fails
   */
  public static byte[] readToEnd(InputStream in, long maxBytes) throws IOException {
    ByteArrayOutputStream out = new ByteArrayOutputStream();
    byte[] buf = new byte[8192];
    int n;
    while ((n = in.read(buf)) >= 0) {
      if (out.size() + (long) n > maxBytes || out.size() + (long) n > Integer.MAX_VALUE - 8) {
        throw new BodyTooLargeException("body over the limit of " + maxBytes + " bytes");
      }
      out.write(buf, 0, n);
    }
    return out.toByteArray();
  }

  private static String line(InputStream in) throws IOException {
    StringBuilder b = new StringBuilder();
    int c;
    while ((c = in.read()) != '\n') {
      if (c < 0) {
        throw new EOFException("end of stream inside chunked framing");
      }
      if (b.length() >= MAX_LINE) {
        throw new ProtocolException("chunked framing line over " + MAX_LINE + " bytes");
      }
      b.append((char) c);
    }
    int n = b.length();
    if (n > 0 && b.charAt(n - 1) == '\r') {
      b.setLength(n - 1);
    }
    return b.toString();
  }
}
