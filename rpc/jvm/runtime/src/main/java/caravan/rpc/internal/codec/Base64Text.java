package caravan.rpc.internal.codec;

/**
 * Bytes on the wire ({@code wire/wire-v2.md} §3): RFC 4648 §4 standard base64 with {@code =}
 * padding, no whitespace, no URL-safe alphabet, and zero pad bits. The JDK's decoder accepts text
 * without padding and with pad bits set, so the check is the SDK's own.
 */
final class Base64Text {
  private Base64Text() {}

  private static final int NO_SEXTET = 64;
  private static final byte[] SEXTET = new byte[128];

  static {
    java.util.Arrays.fill(SEXTET, (byte) NO_SEXTET);
    String alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
    for (int i = 0; i < alphabet.length(); i++) {
      SEXTET[alphabet.charAt(i)] = (byte) i;
    }
  }

  /** The bytes of padded standard base64 with zero pad bits, or null for any other text. */
  static byte[] decode(String text) {
    if (text.length() % 4 != 0) {
      return null;
    }
    int pad = text.endsWith("==") ? 2 : text.endsWith("=") ? 1 : 0;
    int end = text.length() - pad;
    byte[] out = new byte[text.length() / 4 * 3 - pad];
    int o = 0;
    int held = 0;
    int bits = 0;
    for (int i = 0; i < end; i++) {
      char c = text.charAt(i);
      int sextet = c < 128 ? SEXTET[c] : NO_SEXTET;
      if (sextet == NO_SEXTET) {
        return null;
      }
      held = ((held << 6) | sextet) & 0xffff;
      bits += 6;
      if (bits >= 8) {
        bits -= 8;
        out[o++] = (byte) (held >> bits);
      }
    }
    // What is left over is the pad bits, which must be zero.
    return (held & ((1 << bits) - 1)) == 0 ? out : null;
  }
}
