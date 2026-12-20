package caravan.rpc.generator;

import java.nio.charset.StandardCharsets;
import java.util.Set;

/**
 * The head of a Java file, read by the grammar the wagon list reads it by ({@code wire/wagons.md}
 * §6.9): an optional byte-order mark, the package declaration and the marker annotation, to its
 * closing parenthesis, with white space and comments between tokens. The generator reads it to
 * tell a file it wrote from one it did not, and a stale file from an edited one. It passes the
 * shared head vectors of {@code testdata/wagons/java-heads.json}, which the list's own reader
 * passes too.
 */
final class Head {
  /** What a file's head is. */
  enum Kind {
    /** The file does not hold the bytes {@code caravan.rpc.generated.}: nothing is said of it. */
    NONE("none"),
    /** A provider's marker, read in full. */
    WAGON("wagon"),
    /** A caller's marker, read in full. */
    CALLER("caller"),
    /** A comment or string opened in the head is not closed. */
    SOURCE_MALFORMED("source-malformed"),
    /** The file names the package but does not begin as a generated file. */
    MARKER_NOT_LISTED("marker-not-listed"),
    /** The annotation's shape is wrong, or its form is not {@code "java"}. */
    MARKER_MALFORMED("marker-malformed"),
    /** An argument is not one string literal, or cannot be read as one. */
    MARKER_NOT_LITERAL("marker-not-literal");

    final String spelling;

    Kind(String spelling) {
      this.spelling = spelling;
    }
  }

  /** A head as read: its kind, the five strings when it is a marker read in full, and where it stands. */
  record Read(Kind kind, String form, String file, String name, String version, String digest, int line, int column) {
    static Read of(Kind kind, byte[] data, int offset) {
      int[] position = position(data, offset);
      return new Read(kind, "", "", "", "", "", position[0], position[1]);
    }
  }

  private static final byte[] PACKAGE = "caravan.rpc.generated.".getBytes(StandardCharsets.US_ASCII);

  private Head() {}

  /** Reads the head of {@code data}. */
  static Read read(byte[] data) {
    int mention = indexOf(data, PACKAGE, 0);
    if (mention < 0) {
      return new Read(Kind.NONE, "", "", "", "", "", 0, 0);
    }
    Reader r = new Reader(data);
    Call call = r.head();
    if (r.bad >= 0) {
      return Read.of(Kind.SOURCE_MALFORMED, data, r.bad);
    }
    if (r.rejected || call == null) {
      return Read.of(Kind.MARKER_NOT_LISTED, data, mention);
    }
    switch (call.fault) {
      case SHAPE:
        return Read.of(Kind.MARKER_MALFORMED, data, call.at);
      case NOT_LITERAL:
      case ESCAPE:
        return Read.of(Kind.MARKER_NOT_LITERAL, data, call.at);
      default:
        break;
    }
    if (!call.values[0].equals("java")) {
      return Read.of(Kind.MARKER_MALFORMED, data, call.at);
    }
    int[] position = position(data, call.at);
    return new Read(call.caller ? Kind.CALLER : Kind.WAGON, call.values[0], call.values[1], call.values[2], call.values[3], call.values[4],
        position[0], position[1]);
  }

  /** The line and column, from 1, of byte {@code offset}: lines end at LF, columns count bytes. */
  static int[] position(byte[] data, int offset) {
    int at = Math.min(Math.max(offset, 0), data.length);
    int line = 1;
    int start = 0;
    for (int i = 0; i < at; i++) {
      if (data[i] == '\n') {
        line++;
        start = i + 1;
      }
    }
    return new int[] {line, at - start + 1};
  }

  private static int indexOf(byte[] data, byte[] needle, int from) {
    outer:
    for (int i = from; i + needle.length <= data.length; i++) {
      for (int j = 0; j < needle.length; j++) {
        if (data[i + j] != needle[j]) {
          continue outer;
        }
      }
      return i;
    }
    return -1;
  }

  private static boolean startsWith(byte[] data, int at, byte[] prefix) {
    if (at + prefix.length > data.length) {
      return false;
    }
    for (int j = 0; j < prefix.length; j++) {
      if (data[at + j] != prefix[j]) {
        return false;
      }
    }
    return true;
  }

  private enum Fault {
    NONE,
    SHAPE,
    NOT_LITERAL,
    ESCAPE
  }

  private static final class Call {
    boolean caller;
    int at;
    Fault fault = Fault.NONE;
    final String[] values = new String[5];
  }

  private enum Tok {
    STOP,
    EOF,
    IDENT,
    STRING,
    TEXT_BLOCK,
    UNICODE,
    AT,
    SEMI,
    DOT,
    COMMA,
    LPAREN,
    RPAREN,
    LBRACE,
    RBRACE,
    OTHER
  }

  private record Token(Tok kind, int at, int from, int to) {}

  /** A UTF-8 character at an offset: its code point, or -1 when the bytes there are not UTF-8, and its length. */
  private static long decode(byte[] data, int at) {
    int b0 = data[at] & 0xff;
    if (b0 < 0x80) {
      return ((long) b0 << 8) | 1;
    }
    int length;
    int cp;
    if (b0 >= 0xc2 && b0 <= 0xdf) {
      length = 2;
      cp = b0 & 0x1f;
    } else if (b0 >= 0xe0 && b0 <= 0xef) {
      length = 3;
      cp = b0 & 0x0f;
    } else if (b0 >= 0xf0 && b0 <= 0xf4) {
      length = 4;
      cp = b0 & 0x07;
    } else {
      return (-1L << 8) | 1;
    }
    if (at + length > data.length) {
      return (-1L << 8) | 1;
    }
    for (int k = 1; k < length; k++) {
      int b = data[at + k] & 0xff;
      if ((b & 0xc0) != 0x80) {
        return (-1L << 8) | 1;
      }
      cp = (cp << 6) | (b & 0x3f);
    }
    if ((length == 3 && (cp < 0x800 || (cp >= 0xd800 && cp <= 0xdfff))) || (length == 4 && (cp < 0x10000 || cp > 0x10ffff))) {
      return (-1L << 8) | 1;
    }
    return ((long) cp << 8) | length;
  }

  private static int codePoint(long decoded) {
    return (int) (decoded >> 8);
  }

  private static int size(long decoded) {
    return (int) (decoded & 0xff);
  }

  /**
   * Java's rule for the first character of an identifier, as the wagon list's recognizer applies
   * it: ASCII letters, {@code $} and {@code _}, and above ASCII {@link IdentifierTable}, never the
   * running JDK's own Unicode tables.
   */
  static boolean identStart(int c) {
    if (c < 0x80) {
      return c == '$' || c == '_' || ((c | 0x20) >= 'a' && (c | 0x20) <= 'z');
    }
    return IdentifierTable.start(c);
  }

  /** Java's rule for the rest of an identifier, as the recognizer applies it. */
  static boolean identPart(int c) {
    if (c < 0) {
      return false;
    }
    if (c < 0x80) {
      return identStart(c) || (c >= '0' && c <= '9') || c <= 8 || (c >= 0x0e && c <= 0x1b) || c == 0x7f;
    }
    return IdentifierTable.part(c);
  }

  private static final class Reader {
    final byte[] data;
    int at;
    int bad = -1;
    boolean rejected;

    Reader(byte[] data) {
      this.data = data;
    }

    boolean stopped() {
      return bad >= 0 || rejected;
    }

    Call head() {
      if (data.length >= 3 && (data[0] & 0xff) == 0xef && (data[1] & 0xff) == 0xbb && (data[2] & 0xff) == 0xbf) {
        at = 3;
      }
      Token t = next();
      if (t.kind != Tok.IDENT || !text(t).equals("package")) {
        return null;
      }
      while (true) {
        t = next();
        if (t.kind != Tok.IDENT || KEYWORDS.contains(text(t))) {
          return null;
        }
        Tok after = next().kind;
        if (after == Tok.DOT) {
          continue;
        }
        if (after != Tok.SEMI) {
          return null;
        }
        break;
      }
      Token marker = next();
      if (marker.kind != Tok.AT) {
        return null;
      }
      skip();
      if (stopped() || !startsWith(data, at, PACKAGE)) {
        return null;
      }
      at += PACKAGE.length;
      Call call = new Call();
      call.at = marker.at;
      if (word("Wagon")) {
        call.caller = false;
      } else if (word("Caller")) {
        call.caller = true;
      } else {
        return null;
      }
      if (next().kind != Tok.LPAREN) {
        return null;
      }
      arguments(call);
      return call;
    }

    boolean word(String w) {
      byte[] bytes = w.getBytes(StandardCharsets.US_ASCII);
      if (!startsWith(data, at, bytes)) {
        return false;
      }
      int after = at + bytes.length;
      if (after < data.length) {
        long d = decode(data, after);
        if (identPart(codePoint(d))) {
          return false;
        }
      }
      at = after;
      return true;
    }

    void arguments(Call call) {
      if (structural().kind != Tok.LBRACE) {
        call.fault = Fault.SHAPE;
        return;
      }
      for (int i = 0; i < 5; i++) {
        Token t = next();
        switch (t.kind) {
          case STRING: {
            String value = literal(data, t.from, t.to);
            if (value == null) {
              call.fault = Fault.ESCAPE;
              return;
            }
            call.values[i] = value;
            break;
          }
          case COMMA:
          case RBRACE:
          case RPAREN:
          case SEMI:
          case EOF:
          case STOP:
            call.fault = Fault.SHAPE;
            return;
          default:
            call.fault = Fault.NOT_LITERAL;
            return;
        }
        Tok s = structural().kind;
        switch (s) {
          case COMMA:
            break;
          case RBRACE:
            if (i < 4) {
              call.fault = Fault.SHAPE;
              return;
            }
            closing(call);
            return;
          case RPAREN:
          case SEMI:
          case EOF:
          case STOP:
            call.fault = Fault.SHAPE;
            return;
          default:
            call.fault = Fault.NOT_LITERAL;
            return;
        }
      }
      if (structural().kind != Tok.RBRACE) {
        call.fault = Fault.SHAPE;
        return;
      }
      closing(call);
    }

    void closing(Call call) {
      if (structural().kind != Tok.RPAREN) {
        call.fault = Fault.SHAPE;
      }
    }

    Token structural() {
      Token t = next();
      if (t.kind == Tok.UNICODE) {
        rejected = true;
        return new Token(Tok.STOP, t.at, t.at, t.at);
      }
      return t;
    }

    void skip() {
      while (at < data.length && !stopped()) {
        byte c = data[at];
        if (c == ' ' || c == '\t' || c == '\f' || c == '\n' || c == '\r') {
          at++;
        } else if (c == '/' && at + 1 < data.length && data[at + 1] == '/') {
          int end = at + 2;
          while (end < data.length && data[end] != '\n' && data[end] != '\r') {
            end++;
          }
          passed(end);
        } else if (c == '/' && at + 1 < data.length && data[at + 1] == '*') {
          int close = indexOf(data, new byte[] {'*', '/'}, at + 2);
          if (close < 0) {
            bad = at;
            return;
          }
          passed(close + 2);
        } else {
          return;
        }
      }
    }

    void passed(int end) {
      for (int i = at; i + 1 < end; i++) {
        if (data[i] == '\\' && data[i + 1] == 'u') {
          rejected = true;
        }
      }
      at = end;
    }

    Token next() {
      skip();
      if (stopped()) {
        return new Token(Tok.STOP, at, at, at);
      }
      if (at >= data.length) {
        return new Token(Tok.EOF, at, at, at);
      }
      int start = at;
      switch (data[start]) {
        case '@':
          return one(Tok.AT, start);
        case ';':
          return one(Tok.SEMI, start);
        case '.':
          return one(Tok.DOT, start);
        case ',':
          return one(Tok.COMMA, start);
        case '(':
          return one(Tok.LPAREN, start);
        case ')':
          return one(Tok.RPAREN, start);
        case '{':
          return one(Tok.LBRACE, start);
        case '}':
          return one(Tok.RBRACE, start);
        case '"': {
          if (start + 2 < data.length && data[start + 1] == '"' && data[start + 2] == '"') {
            at += 3;
            return new Token(Tok.TEXT_BLOCK, start, start, start);
          }
          int end = scanString(data, start);
          if (end < 0) {
            bad = start;
            return new Token(Tok.STOP, start, start, start);
          }
          at = end;
          return new Token(Tok.STRING, start, start + 1, end - 1);
        }
        case '\\':
          if (start + 1 < data.length && data[start + 1] == 'u') {
            at += 2;
            return new Token(Tok.UNICODE, start, start, start);
          }
          return one(Tok.OTHER, start);
        default:
          break;
      }
      long d = decode(data, start);
      if (identStart(codePoint(d))) {
        int i = start + size(d);
        while (i < data.length) {
          long e = decode(data, i);
          if (!identPart(codePoint(e))) {
            break;
          }
          i += size(e);
        }
        at = i;
        return new Token(Tok.IDENT, start, start, i);
      }
      at += Math.max(size(d), 1);
      return new Token(Tok.OTHER, start, start, start);
    }

    Token one(Tok kind, int start) {
      at++;
      return new Token(kind, start, start, start + 1);
    }

    String text(Token t) {
      return new String(data, t.from, t.to - t.from, StandardCharsets.UTF_8);
    }
  }

  /** The offset after the string literal opening at {@code i}, or -1 when a line ends first, escaped or not. */
  private static int scanString(byte[] data, int i) {
    for (int j = i + 1; j < data.length; ) {
      byte c = data[j];
      if (c == '"') {
        return j + 1;
      }
      if (c == '\n' || c == '\r') {
        return -1;
      }
      if (c == '\\') {
        if (j + 1 == data.length || data[j + 1] == '\n' || data[j + 1] == '\r') {
          return -1;
        }
        j += 2;
      } else {
        j++;
      }
    }
    return -1;
  }

  /**
   * The text of a string literal's body, as Java reads it: UTF-8 source, the escapes {@code \b \s
   * \t \n \f \r \" \' \\} and octal escapes naming a character (U+0000 to U+00FF). {@code null}
   * when the body holds a backslash followed by {@code u}, any other escape, or bytes that are not UTF-8.
   */
  static String literal(byte[] data, int from, int to) {
    for (int i = from; i + 1 < to; i++) {
      if (data[i] == '\\' && data[i + 1] == 'u') {
        return null;
      }
    }
    StringBuilder out = new StringBuilder();
    for (int i = from; i < to; ) {
      if (data[i] != '\\') {
        long d = decode(data, i);
        if (codePoint(d) < 0 || i + size(d) > to) {
          return null;
        }
        out.appendCodePoint(codePoint(d));
        i += size(d);
        continue;
      }
      if (i + 1 == to) {
        return null;
      }
      byte e = data[i + 1];
      switch (e) {
        case 'b':
          out.append('\b');
          i += 2;
          break;
        case 's':
          out.append(' ');
          i += 2;
          break;
        case 't':
          out.append('\t');
          i += 2;
          break;
        case 'n':
          out.append('\n');
          i += 2;
          break;
        case 'f':
          out.append('\f');
          i += 2;
          break;
        case 'r':
          out.append('\r');
          i += 2;
          break;
        case '"':
        case '\'':
        case '\\':
          out.append((char) e);
          i += 2;
          break;
        default:
          if (e >= '0' && e <= '7') {
            int limit = e <= '3' ? 3 : 2;
            int value = e - '0';
            int n = 1;
            while (n < limit && i + 1 + n < to && data[i + 1 + n] >= '0' && data[i + 1 + n] <= '7') {
              value = value * 8 + (data[i + 1 + n] - '0');
              n++;
            }
            out.append((char) value);
            i += 1 + n;
          } else {
            return null;
          }
      }
    }
    return out.toString();
  }

  /** The keywords of JLS 3.9, {@code _} included, and {@code true}, {@code false}, {@code null}: not identifiers. */
  static final Set<String> KEYWORDS = JavaNames.RESERVED_WORDS;
}
