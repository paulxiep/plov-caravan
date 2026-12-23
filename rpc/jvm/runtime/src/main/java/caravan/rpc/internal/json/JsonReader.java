package caravan.rpc.internal.json;

import java.util.ArrayList;
import java.util.List;

/**
 * The one JSON tokenizer, shared by everything that reads JSON bytes: descriptions, request
 * bodies and answers.
 *
 * <p>It parses exactly one JSON value (RFC 8259) from bytes, whitespace around it allowed, and
 * decides syntax only: the text is UTF-8 inside strings and nothing but JSON outside them, nests
 * no deeper than its limit, and (unless told to keep them) holds no number beyond the range of a
 * double. It never throws on any input: it gives the value or the first syntax fault, at the
 * first byte of the token where parsing fails. What a reader accepts beyond syntax (a name given
 * twice, half of a surrogate pair, a number spelled one way) is that reader's rule; see {@link
 * JsonRules}.
 */
public final class JsonReader {
  /** What a number beyond the range of a double is. */
  public enum OutOfRange {
    /** A syntax fault at the number. */
    FAULT,
    /** Kept, its value an infinity, for the reader to judge by its type. */
    KEEP
  }

  /** Where the text begins, the deepest an array or object may open, and what an out-of-range number is. */
  public record Options(int start, int maxDepth, OutOfRange outOfRange) {
    /** From offset 0, refusing an out-of-range number. */
    public static Options of(int maxDepth) {
      return new Options(0, maxDepth, OutOfRange.FAULT);
    }
  }

  /** A syntax fault: the offset of the first byte of the token where parsing fails, and why. */
  public record SyntaxFault(int offset, String reason) {}

  /** The outcome of a parse: the value, or the first syntax fault. */
  public sealed interface Result {}

  /** The text is one JSON value. */
  public record Parsed(JsonNode value) implements Result {}

  /** The text is not one JSON value. */
  public record Failed(SyntaxFault fault) implements Result {}

  /** A line and a column, both from 1; the column counts UTF-8 bytes. */
  public record Position(int line, int column) {}

  private JsonReader() {}

  /** Parses {@code bytes} as exactly one JSON value under {@code options}. */
  public static Result parse(byte[] bytes, Options options) {
    Parser parser = new Parser(bytes, options);
    try {
      parser.skipSpace();
      JsonNode value = parser.value(0);
      parser.skipSpace();
      if (parser.pos < bytes.length) {
        throw new Fault(parser.pos, "content after the value");
      }
      return new Parsed(value);
    } catch (Fault fault) {
      return new Failed(new SyntaxFault(fault.offset, fault.reason));
    }
  }

  /** Parses {@code bytes} from offset 0, nesting at most {@code maxDepth}, refusing an out-of-range number. */
  public static Result parse(byte[] bytes, int maxDepth) {
    return parse(bytes, Options.of(maxDepth));
  }

  /**
   * The line and column of {@code offset} in {@code bytes}: lines end at each LF (a CR is an
   * ordinary byte), columns count bytes, and {@code bytes.length} is the end of the text.
   */
  public static Position position(byte[] bytes, int offset) {
    int line = 1;
    int lineStart = 0;
    for (int i = 0; i < offset && i < bytes.length; i += 1) {
      if (bytes[i] == 0x0a) {
        line += 1;
        lineStart = i + 1;
      }
    }
    return new Position(line, offset - lineStart + 1);
  }

  /** Unwinds a parse to its first fault; no stack trace is ever needed. */
  private static final class Fault extends Exception {
    private static final long serialVersionUID = 1L;
    final int offset;
    final String reason;

    Fault(int offset, String reason) {
      super(reason, null, false, false);
      this.offset = offset;
      this.reason = reason;
    }
  }

  private static final class Parser {
    int pos;
    private final byte[] bytes;
    private final int maxDepth;
    private final boolean keepsOutOfRange;

    Parser(byte[] bytes, Options options) {
      this.bytes = bytes;
      this.pos = options.start();
      this.maxDepth = options.maxDepth();
      this.keepsOutOfRange = options.outOfRange() == OutOfRange.KEEP;
    }

    private int at(int i) {
      return i < bytes.length ? bytes[i] & 0xff : -1;
    }

    void skipSpace() {
      while (pos < bytes.length) {
        int c = bytes[pos];
        if (c != 0x20 && c != 0x09 && c != 0x0a && c != 0x0d) {
          return;
        }
        pos += 1;
      }
    }

    /** A value held by {@code outer} arrays and objects. */
    JsonNode value(int outer) throws Fault {
      int c = at(pos);
      if (c < 0) {
        throw new Fault(pos, "the text ends where a value belongs");
      }
      if ((c == '{' || c == '[') && outer + 1 > maxDepth) {
        throw new Fault(pos, "arrays and objects nested more than " + maxDepth + " deep");
      }
      if (c == '{') {
        return object(outer + 1);
      }
      if (c == '[') {
        return array(outer + 1);
      }
      if (c == '"') {
        return string(outer);
      }
      if (c == '-' || isDigit(c)) {
        return number(outer);
      }
      for (JsonNode.Literal literal : JsonNode.Literal.values()) {
        if (startsWith(literal.text())) {
          int start = pos;
          pos += literal.text().length();
          return new JsonNode.LiteralNode(start, pos, outer, literal);
        }
      }
      throw new Fault(pos, "a value expected");
    }

    private static boolean isDigit(int c) {
      return c >= '0' && c <= '9';
    }

    private boolean startsWith(String word) {
      for (int i = 0; i < word.length(); i += 1) {
        if (at(pos + i) != word.charAt(i)) {
          return false;
        }
      }
      return true;
    }

    private JsonNode.ObjectNode object(int depth) throws Fault {
      int start = pos;
      List<JsonNode.Member> members = new ArrayList<>();
      pos += 1;
      skipSpace();
      if (at(pos) == '}') {
        pos += 1;
        return new JsonNode.ObjectNode(start, pos, depth, members);
      }
      for (;;) {
        skipSpace();
        if (at(pos) != '"') {
          throw new Fault(pos, "a key (a string) expected");
        }
        JsonNode.StringNode key = string(depth);
        skipSpace();
        int colon = pos;
        if (at(pos) != ':') {
          throw new Fault(pos, "':' expected after a key");
        }
        pos += 1;
        skipSpace();
        members.add(new JsonNode.Member(key, colon, value(depth)));
        skipSpace();
        int c = at(pos);
        pos += 1;
        if (c == ',') {
          continue;
        }
        if (c == '}') {
          return new JsonNode.ObjectNode(start, pos, depth, members);
        }
        throw new Fault(pos - 1, "',' or '}' expected");
      }
    }

    private JsonNode.ArrayNode array(int depth) throws Fault {
      int start = pos;
      List<JsonNode> items = new ArrayList<>();
      pos += 1;
      skipSpace();
      if (at(pos) == ']') {
        pos += 1;
        return new JsonNode.ArrayNode(start, pos, depth, items);
      }
      for (;;) {
        skipSpace();
        items.add(value(depth));
        skipSpace();
        int c = at(pos);
        pos += 1;
        if (c == ',') {
          continue;
        }
        if (c == ']') {
          return new JsonNode.ArrayNode(start, pos, depth, items);
        }
        throw new Fault(pos - 1, "',' or ']' expected");
      }
    }

    private static int hexValue(int b) {
      if (b >= '0' && b <= '9') {
        return b - '0';
      }
      if (b >= 'a' && b <= 'f') {
        return b - 'a' + 10;
      }
      if (b >= 'A' && b <= 'F') {
        return b - 'A' + 10;
      }
      return -1;
    }

    /** The code unit of the four hexadecimal digits at {@code from}, or -1. */
    private int hex4(int from) {
      int unit = 0;
      for (int i = 0; i < 4; i += 1) {
        int digit = hexValue(at(from + i));
        if (digit < 0) {
          return -1;
        }
        unit = unit * 16 + digit;
      }
      return unit;
    }

    private JsonNode.StringNode string(int depth) throws Fault {
      int start = pos;
      pos += 1;
      StringBuilder text = new StringBuilder();
      int run = pos;
      boolean lone = false;
      for (;;) {
        int c = at(pos);
        if (c < 0) {
          throw new Fault(pos, "the text ends inside a string");
        }
        if (c == '"') {
          text.append(Utf8.decode(bytes, run, pos));
          pos += 1;
          String raw = Utf8.decode(bytes, start, pos);
          return new JsonNode.StringNode(start, pos, depth, text.toString(), raw, lone);
        }
        if (c < 0x20) {
          throw new Fault(pos, "a control character written raw in a string");
        }
        if (c >= 0x80) {
          int size = Utf8.sequenceSize(bytes, pos, bytes.length);
          if (size == 0) {
            throw new Fault(pos, "a byte that is not UTF-8 in a string");
          }
          pos += size;
          continue;
        }
        if (c != '\\') {
          pos += 1;
          continue;
        }
        text.append(Utf8.decode(bytes, run, pos));
        int e = at(pos + 1);
        if (e < 0) {
          throw new Fault(pos, "the text ends inside an escape");
        }
        switch (e) {
          case '"':
            text.append('"');
            pos += 2;
            break;
          case '\\':
            text.append('\\');
            pos += 2;
            break;
          case '/':
            text.append('/');
            pos += 2;
            break;
          case 'b':
            text.append('\b');
            pos += 2;
            break;
          case 'f':
            text.append('\f');
            pos += 2;
            break;
          case 'n':
            text.append('\n');
            pos += 2;
            break;
          case 'r':
            text.append('\r');
            pos += 2;
            break;
          case 't':
            text.append('\t');
            pos += 2;
            break;
          case 'u':
            {
              int unit = hex4(pos + 2);
              if (unit < 0) {
                throw new Fault(pos, "a \\u escape without four hexadecimal digits");
              }
              pos += 6;
              if (unit >= 0xd800 && unit <= 0xdbff) {
                int low = at(pos) == '\\' && at(pos + 1) == 'u' ? hex4(pos + 2) : -1;
                if (low >= 0xdc00 && low <= 0xdfff) {
                  text.append((char) unit).append((char) low);
                  pos += 6;
                } else {
                  lone = true;
                  text.append((char) unit);
                }
              } else {
                if (unit >= 0xdc00 && unit <= 0xdfff) {
                  lone = true;
                }
                text.append((char) unit);
              }
              break;
            }
          default:
            throw new Fault(pos, "an unknown escape");
        }
        run = pos;
      }
    }

    private JsonNode.NumberNode number(int depth) throws Fault {
      int start = pos;
      int i = start;
      if (at(i) == '-') {
        i += 1;
      }
      if (at(i) == '0') {
        i += 1;
      } else if (isDigit(at(i))) {
        while (isDigit(at(i))) {
          i += 1;
        }
      } else {
        throw new Fault(i, "a digit expected in a number");
      }
      if (at(i) == '.') {
        i += 1;
        if (!isDigit(at(i))) {
          throw new Fault(i, "a digit expected after the decimal point");
        }
        while (isDigit(at(i))) {
          i += 1;
        }
      }
      if (at(i) == 'e' || at(i) == 'E') {
        i += 1;
        if (at(i) == '+' || at(i) == '-') {
          i += 1;
        }
        if (!isDigit(at(i))) {
          throw new Fault(i, "a digit expected in the exponent");
        }
        while (isDigit(at(i))) {
          i += 1;
        }
      }
      String raw = Utf8.decode(bytes, start, i);
      double value = NumberText.parse(raw);
      if (Double.isInfinite(value) && !keepsOutOfRange) {
        throw new Fault(start, "a number outside the range of an IEEE-754 double");
      }
      pos = i;
      return new JsonNode.NumberNode(start, i, depth, raw, value);
    }
  }
}
