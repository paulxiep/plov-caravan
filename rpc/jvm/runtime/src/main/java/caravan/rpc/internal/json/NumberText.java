package caravan.rpc.internal.json;

import java.math.BigDecimal;
import java.math.BigInteger;
import java.math.MathContext;
import java.math.RoundingMode;

/**
 * Number text, both ways, computed exactly and the same on every JDK.
 *
 * <p>{@link #spell} writes a double as RFC 8785 §3.2.2.3 spells it, which is ECMAScript's
 * Number-to-String: the shortest digits that read back as the double, the nearer of two when
 * there are two, the even one on a tie, laid out as ECMAScript lays them out. The digits are found
 * with {@link BigDecimal} against the exact interval of decimals that round to the double, never
 * with {@link Double#toString}, whose digits are not the shortest on JDK 17.
 *
 * <p>{@link #parse} reads a JSON number token as the IEEE-754 double nearest to it, ties to even,
 * by exact integer arithmetic.
 */
public final class NumberText {
  private NumberText() {}

  private static final double TWO_TO_53 = 0x1p53;
  private static final long SIGNIFICAND_MASK = (1L << 52) - 1;
  private static final BigInteger FIVE = BigInteger.valueOf(5);

  /**
   * The double as ECMAScript's Number-to-String spells it: {@code 1}, {@code 0} for -0,
   * {@code 0.1}, {@code 9007199254740991}, {@code 1e+21}, {@code 5e-324}.
   *
   * @throws IllegalArgumentException for NaN and the infinities, which JSON cannot hold
   */
  public static String spell(double value) {
    if (Double.isNaN(value) || Double.isInfinite(value)) {
      throw new IllegalArgumentException("a number that is not finite has no JSON spelling: " + value);
    }
    if (value == 0) {
      return "0";
    }
    boolean negative = value < 0;
    double magnitude = Math.abs(value);
    String body;
    if (magnitude < TWO_TO_53 && magnitude == Math.rint(magnitude)) {
      // An integer every double near it differs from by at least 1: its digits are the shortest.
      body = Long.toString((long) magnitude);
    } else {
      BigDecimal digits = shortest(magnitude);
      String s = digits.unscaledValue().toString();
      int k = s.length();
      int n = k - digits.scale();
      body = layout(s, k, n);
    }
    return negative ? "-" + body : body;
  }

  /**
   * ECMAScript's layout (Number::toString, step 6 onwards) of the digits {@code s}, {@code k} of
   * them, for the value {@code s × 10^(n - k)}.
   */
  private static String layout(String s, int k, int n) {
    if (k <= n && n <= 21) {
      return s + "0".repeat(n - k);
    }
    if (0 < n && n <= 21) {
      return s.substring(0, n) + "." + s.substring(n);
    }
    if (-6 < n && n <= 0) {
      return "0." + "0".repeat(-n) + s;
    }
    int exponent = n - 1;
    String mantissa = k == 1 ? s : s.charAt(0) + "." + s.substring(1);
    return mantissa + "e" + (exponent < 0 ? "-" : "+") + Math.abs(exponent);
  }

  /**
   * The shortest decimal that rounds to the positive finite double {@code magnitude}, trailing
   * zeros stripped. Of two with as few digits, the one nearer the double; of two as near, the one
   * whose last digit is even.
   */
  private static BigDecimal shortest(double magnitude) {
    long bits = Double.doubleToRawLongBits(magnitude);
    int biased = (int) (bits >>> 52) & 0x7ff;
    long fraction = bits & SIGNIFICAND_MASK;
    long m;
    int q;
    if (biased == 0) {
      m = fraction;
      q = -1074;
    } else {
      m = fraction | (1L << 52);
      q = biased - 1075;
    }
    // The double is m × 2^q. Every decimal strictly between the midpoints to its neighbors rounds
    // to it, and a midpoint itself does when m is even (ties to even). At a power of two the
    // neighbor below is half as far as the one above.
    boolean closerBelow = fraction == 0 && biased > 1;
    BigDecimal exact = exact(BigInteger.valueOf(m), q);
    BigDecimal high = exact(BigInteger.valueOf(2 * m + 1), q - 1);
    BigDecimal low = closerBelow ? exact(BigInteger.valueOf(4 * m - 1), q - 2) : exact(BigInteger.valueOf(2 * m - 1), q - 1);
    boolean inclusive = (m & 1) == 0;
    for (int precision = 1; precision <= 17; precision += 1) {
      BigDecimal down = exact.round(new MathContext(precision, RoundingMode.FLOOR));
      BigDecimal up = exact.round(new MathContext(precision, RoundingMode.CEILING));
      boolean downFits = within(down, low, high, inclusive);
      boolean upFits = within(up, low, high, inclusive);
      if (downFits && upFits && down.compareTo(up) != 0) {
        int nearer = exact.subtract(down).compareTo(up.subtract(exact));
        if (nearer < 0) {
          return down.stripTrailingZeros();
        }
        if (nearer > 0) {
          return up.stripTrailingZeros();
        }
        BigDecimal step = up.subtract(down);
        boolean downEven = !down.divide(step).toBigIntegerExact().testBit(0);
        return (downEven ? down : up).stripTrailingZeros();
      }
      if (downFits) {
        return down.stripTrailingZeros();
      }
      if (upFits) {
        return up.stripTrailingZeros();
      }
    }
    // Seventeen significant digits always identify a double.
    throw new AssertionError("no decimal of 17 digits rounds to " + magnitude);
  }

  private static boolean within(BigDecimal candidate, BigDecimal low, BigDecimal high, boolean inclusive) {
    int above = candidate.compareTo(low);
    int below = candidate.compareTo(high);
    return inclusive ? above >= 0 && below <= 0 : above > 0 && below < 0;
  }

  /** {@code n × 2^e} as an exact decimal. */
  private static BigDecimal exact(BigInteger n, int e) {
    if (e >= 0) {
      return new BigDecimal(n.shiftLeft(e));
    }
    // n × 2^e = n × 5^-e / 10^-e
    return new BigDecimal(n.multiply(FIVE.pow(-e)), -e);
  }

  // ----- reading -----

  /**
   * Whether a JSON number token is an integer token: no fraction and no exponent. {@code 7} is
   * one; {@code 7.0} and {@code 7e0} are not, though they denote the same double.
   */
  public static boolean isIntegerToken(String token) {
    for (int i = 0; i < token.length(); i += 1) {
      char c = token.charAt(i);
      if (c == '.' || c == 'e' || c == 'E') {
        return false;
      }
    }
    return true;
  }

  /** Significant digits kept when reading; one more nonzero digit stands for every one dropped. */
  private static final int KEPT_DIGITS = 800;

  /**
   * The IEEE-754 double nearest to the value of a JSON number token (RFC 8259 §6 grammar, which
   * the caller has checked), ties to even: {@code -0} for a negative token that is zero or rounds
   * to zero, and an infinity for a token beyond the largest double, which the caller refuses or
   * keeps as it chooses.
   */
  public static double parse(String token) {
    int i = 0;
    int length = token.length();
    boolean negative = token.charAt(0) == '-';
    if (negative) {
      i += 1;
    }
    StringBuilder digits = new StringBuilder();
    // The value is digits × 10^(written + shift - fractionDigits).
    long fractionDigits = 0;
    long shift = 0;
    long written = 0;
    boolean nonzeroDropped = false;
    boolean inFraction = false;
    for (; i < length; i += 1) {
      char c = token.charAt(i);
      if (c == '.') {
        inFraction = true;
        continue;
      }
      if (c == 'e' || c == 'E') {
        written = exponentOf(token, i + 1);
        break;
      }
      if (inFraction) {
        fractionDigits += 1;
      }
      if (digits.length() == 0 && c == '0') {
        continue; // a leading zero carries nothing
      }
      if (digits.length() < KEPT_DIGITS) {
        digits.append(c);
      } else {
        // A digit dropped from the right: one before the point still scales the value by ten,
        // one after it no longer counts as a fraction digit.
        if (inFraction) {
          fractionDigits -= 1;
        } else {
          shift += 1;
        }
        nonzeroDropped |= c != '0';
      }
    }
    double zero = negative ? -0.0 : 0.0;
    if (digits.length() == 0) {
      return zero;
    }
    if (nonzeroDropped) {
      // A nonzero digit after the kept ones: enough to round correctly, since a tie needs all of them zero.
      digits.append('1');
      shift -= 1;
    }
    long scale10 = written + shift - fractionDigits;
    long leading = scale10 + digits.length() - 1;
    if (leading > 309) {
      return negative ? Double.NEGATIVE_INFINITY : Double.POSITIVE_INFINITY;
    }
    if (leading < -325) {
      return zero; // below 1e-325, under half the smallest subnormal
    }
    BigInteger d = new BigInteger(digits.toString());
    BigInteger numerator;
    BigInteger denominator;
    if (scale10 >= 0) {
      numerator = d.multiply(BigInteger.TEN.pow((int) scale10));
      denominator = BigInteger.ONE;
    } else {
      numerator = d;
      denominator = BigInteger.TEN.pow((int) -scale10);
    }
    double magnitude = nearest(numerator, denominator);
    return negative ? -magnitude : magnitude;
  }

  /** The exponent after {@code e} at {@code at}, saturated far beyond any double's range. */
  private static long exponentOf(String token, int at) {
    int i = at;
    boolean negative = false;
    if (token.charAt(i) == '+' || token.charAt(i) == '-') {
      negative = token.charAt(i) == '-';
      i += 1;
    }
    long value = 0;
    for (; i < token.length(); i += 1) {
      if (value < 1_000_000_000L) {
        value = value * 10 + (token.charAt(i) - '0');
      }
    }
    return negative ? -value : value;
  }

  /** The double nearest to {@code numerator / denominator}, both positive, ties to even. */
  private static double nearest(BigInteger numerator, BigInteger denominator) {
    // Find s with 2^52 <= numerator × 2^s / denominator < 2^53: the quotient's 53 bits are the significand.
    int s = 52 - (numerator.bitLength() - denominator.bitLength());
    BigInteger[] qr;
    for (;;) {
      qr = divide(numerator, denominator, s);
      int bits = qr[0].bitLength();
      if (bits > 53) {
        s -= 1;
      } else if (bits < 53) {
        s += 1;
      } else {
        break;
      }
    }
    boolean subnormal = s > 1074;
    if (subnormal) {
      // Below the smallest normal: the significand has fewer bits, at the fixed scale 2^-1074.
      s = 1074;
      qr = divide(numerator, denominator, s);
    }
    long q = qr[0].longValueExact();
    int half = qr[1].shiftLeft(1).compareTo(divisor(denominator, s));
    if (half > 0 || (half == 0 && (q & 1) == 1)) {
      q += 1;
    }
    if (subnormal) {
      // A significand that rounds up to 2^52 is the smallest normal, whose bits are the same number.
      return Double.longBitsToDouble(q);
    }
    if (q == (1L << 53)) {
      q >>= 1;
      s -= 1;
    }
    int unbiased = 52 - s;
    if (unbiased > 1023) {
      return Double.POSITIVE_INFINITY;
    }
    long bits = ((long) (unbiased + 1023) << 52) | (q & SIGNIFICAND_MASK);
    return Double.longBitsToDouble(bits);
  }

  /** The quotient and remainder of {@code numerator × 2^s / denominator}. */
  private static BigInteger[] divide(BigInteger numerator, BigInteger denominator, int s) {
    return s >= 0 ? numerator.shiftLeft(s).divideAndRemainder(denominator) : numerator.divideAndRemainder(denominator.shiftLeft(-s));
  }

  /** The divisor {@link #divide} used for {@code s}. */
  private static BigInteger divisor(BigInteger denominator, int s) {
    return s >= 0 ? denominator : denominator.shiftLeft(-s);
  }
}
