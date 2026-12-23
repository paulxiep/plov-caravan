package caravan.rpc.internal.json;

import java.nio.charset.StandardCharsets;

/**
 * Well-formed UTF-8 (Unicode Table 3-7), checked byte by byte so that a reader can name the
 * offset of the first byte that is not. No charset is ever detected: bytes are UTF-8 or refused.
 */
public final class Utf8 {
  private Utf8() {}

  /** The offset of the first byte in {@code [start, end)} that is not part of well-formed UTF-8, or -1. */
  public static int firstInvalid(byte[] bytes, int start, int end) {
    int i = start;
    while (i < end) {
      if (bytes[i] >= 0) {
        i += 1;
        continue;
      }
      int size = sequenceSize(bytes, i, end);
      if (size == 0) {
        return i;
      }
      i += size;
    }
    return -1;
  }

  /** The offset of the first byte of {@code bytes} that is not part of well-formed UTF-8, or -1. */
  public static int firstInvalid(byte[] bytes) {
    return firstInvalid(bytes, 0, bytes.length);
  }

  /**
   * The length of the well-formed multi-byte sequence whose lead byte is at {@code i}, or 0 when
   * there is none (an ASCII byte is not a multi-byte sequence and also gives 0).
   */
  public static int sequenceSize(byte[] bytes, int i, int end) {
    int b = bytes[i] & 0xff;
    if (b >= 0xc2 && b <= 0xdf) {
      return continuation(bytes, i + 1, end, 0x80, 0xbf) ? 2 : 0;
    }
    if (b == 0xe0) {
      return continuation(bytes, i + 1, end, 0xa0, 0xbf) && continuation(bytes, i + 2, end, 0x80, 0xbf) ? 3 : 0;
    }
    if ((b >= 0xe1 && b <= 0xec) || b == 0xee || b == 0xef) {
      return continuation(bytes, i + 1, end, 0x80, 0xbf) && continuation(bytes, i + 2, end, 0x80, 0xbf) ? 3 : 0;
    }
    if (b == 0xed) {
      return continuation(bytes, i + 1, end, 0x80, 0x9f) && continuation(bytes, i + 2, end, 0x80, 0xbf) ? 3 : 0;
    }
    if (b == 0xf0) {
      return continuation(bytes, i + 1, end, 0x90, 0xbf)
              && continuation(bytes, i + 2, end, 0x80, 0xbf)
              && continuation(bytes, i + 3, end, 0x80, 0xbf)
          ? 4
          : 0;
    }
    if (b >= 0xf1 && b <= 0xf3) {
      return continuation(bytes, i + 1, end, 0x80, 0xbf)
              && continuation(bytes, i + 2, end, 0x80, 0xbf)
              && continuation(bytes, i + 3, end, 0x80, 0xbf)
          ? 4
          : 0;
    }
    if (b == 0xf4) {
      return continuation(bytes, i + 1, end, 0x80, 0x8f)
              && continuation(bytes, i + 2, end, 0x80, 0xbf)
              && continuation(bytes, i + 3, end, 0x80, 0xbf)
          ? 4
          : 0;
    }
    return 0;
  }

  private static boolean continuation(byte[] bytes, int at, int end, int low, int high) {
    if (at >= end) {
      return false;
    }
    int c = bytes[at] & 0xff;
    return c >= low && c <= high;
  }

  /** The text of well-formed UTF-8 bytes; check them first, since this does not. */
  public static String decode(byte[] bytes, int start, int end) {
    return new String(bytes, start, end - start, StandardCharsets.UTF_8);
  }

  /**
   * The UTF-8 bytes of {@code text}, which must hold no half of a surrogate pair: the JDK's
   * encoder would write a {@code ?} in its place, so this refuses it instead.
   *
   * @throws IllegalArgumentException when {@code text} holds half of a surrogate pair
   */
  public static byte[] encode(String text) {
    if (JsonStrings.hasLoneSurrogate(text)) {
      throw new IllegalArgumentException("the text holds half of a surrogate pair");
    }
    return text.getBytes(StandardCharsets.UTF_8);
  }
}
