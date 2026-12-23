package caravan.rpc.internal.json;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import caravan.rpc.Repository;
import java.math.BigDecimal;
import java.math.BigInteger;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.List;
import java.util.stream.Stream;
import org.junit.jupiter.api.DynamicTest;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.TestFactory;

/**
 * Number text against {@code testdata/interface/number-spellings.txt}: each line is a double's
 * IEEE-754 bits and its spelling as ECMAScript writes it. Every spelling must come out exactly,
 * and read back as the same double.
 */
class NumberTextTest {
  /** One line of the table. */
  private record Spelling(int line, long bits, String text) {}

  private static List<Spelling> table() {
    String[] lines = new String(Repository.bytes(Repository.NUMBER_SPELLINGS), StandardCharsets.UTF_8).split("\n", -1);
    List<Spelling> out = new ArrayList<>();
    for (int i = 0; i < lines.length; i += 1) {
      String line = lines[i];
      if (line.isEmpty() || line.startsWith("#")) {
        continue;
      }
      String[] parts = line.split(" ", -1);
      assertEquals(2, parts.length, "line " + (i + 1));
      out.add(new Spelling(i + 1, Long.parseUnsignedLong(parts[0], 16), parts[1]));
    }
    return out;
  }

  @Test
  void theTableHas554Spellings() {
    assertEquals(554, table().size());
  }

  @TestFactory
  Stream<DynamicTest> everySpelling() {
    return table().stream()
        .map(
            s ->
                DynamicTest.dynamicTest(
                    "line " + s.line() + ": " + s.text(),
                    () -> {
                      double value = Double.longBitsToDouble(s.bits());
                      assertEquals(s.text(), NumberText.spell(value), "spelled");
                      double back = NumberText.parse(s.text());
                      // -0 is spelled 0, which reads back as 0.
                      long want = value == 0 ? 0L : s.bits();
                      assertEquals(Long.toHexString(want), Long.toHexString(Double.doubleToRawLongBits(back)), "read back");
                    }));
  }

  @Test
  void theDigitsAreTheShortest() {
    // Double.toString on JDK 17 gives 2.8480945388892178E-306 here; the shortest is one digit less.
    assertEquals("2.848094538889218e-306", NumberText.spell(2.848094538889218e-306));
    assertEquals("5e-324", NumberText.spell(Double.MIN_VALUE));
    assertEquals("1e-323", NumberText.spell(2 * Double.MIN_VALUE));
    assertEquals("1.7976931348623157e+308", NumberText.spell(Double.MAX_VALUE));
    assertEquals("1e+21", NumberText.spell(1e21));
    assertEquals("100000000000000000000", NumberText.spell(1e20));
    assertEquals("1e-7", NumberText.spell(1e-7));
    assertEquals("0.000001", NumberText.spell(1e-6));
    assertEquals("-1.5", NumberText.spell(-1.5));
    assertEquals("0", NumberText.spell(-0.0));
    assertEquals("9007199254740992", NumberText.spell(9007199254740992.0));
    assertEquals("1152921504606847000", NumberText.spell(0x1p60));
  }

  @Test
  void notFiniteHasNoSpelling() {
    assertThrows(IllegalArgumentException.class, () -> NumberText.spell(Double.NaN));
    assertThrows(IllegalArgumentException.class, () -> NumberText.spell(Double.POSITIVE_INFINITY));
    assertThrows(IllegalArgumentException.class, () -> NumberText.spell(Double.NEGATIVE_INFINITY));
  }

  /** The exact decimal of {@code n × 2^e}, as a plain token. */
  private static String exact(BigInteger n, int e) {
    BigDecimal value = e >= 0 ? new BigDecimal(n.shiftLeft(e)) : new BigDecimal(n).divide(new BigDecimal(BigInteger.TWO.pow(-e)));
    return value.toPlainString();
  }

  @Test
  void tokensAreReadAsTheNearestDouble() {
    assertEquals(0.1, NumberText.parse("0.1"));
    assertEquals(7.0, NumberText.parse("7e0"));
    assertEquals(7.0, NumberText.parse("70e-1"));
    assertEquals(100.0, NumberText.parse("1E+2"));
    assertEquals("-0.0", Double.toString(NumberText.parse("-0")));
    assertEquals("-0.0", Double.toString(NumberText.parse("-0.000")));
    assertEquals(Double.POSITIVE_INFINITY, NumberText.parse("1e400"));
    assertEquals(Double.NEGATIVE_INFINITY, NumberText.parse("-1e400"));
    assertEquals(Double.POSITIVE_INFINITY, NumberText.parse("1" + "0".repeat(400)));
    assertEquals(Double.POSITIVE_INFINITY, NumberText.parse("1e99999999999999999999"));
    assertEquals(0.0, NumberText.parse("1e-400"));
    assertEquals(0.0, NumberText.parse("1e-99999999999999999999"));
    assertEquals(Double.MAX_VALUE, NumberText.parse("1.7976931348623157e308"));

    // Halfway between the largest double and 2^1024 ties to even, which is out of range; just below, the largest double.
    BigInteger top = BigInteger.TWO.pow(1024).subtract(BigInteger.TWO.pow(970));
    assertEquals(Double.POSITIVE_INFINITY, NumberText.parse(exact(top, 0)));
    assertEquals(Double.MAX_VALUE, NumberText.parse(exact(top.subtract(BigInteger.ONE), 0)));

    // Half the smallest subnormal ties to even, which is zero; a hair more is the smallest subnormal.
    String half = exact(BigInteger.ONE, -1075);
    assertEquals("0.0", Double.toString(NumberText.parse(half)));
    assertEquals("-0.0", Double.toString(NumberText.parse("-" + half)));
    assertEquals(Double.MIN_VALUE, NumberText.parse(half + "000001"));
    // Halfway between the largest subnormal and the smallest normal ties to even: the smallest normal.
    assertEquals(Double.MIN_NORMAL, NumberText.parse(exact(BigInteger.valueOf((1L << 53) - 1), -1075)));

    // 2^53 + 1 is halfway between two doubles and ties to the even one; past 800 digits, a nonzero digit still rounds up.
    assertEquals(9007199254740992.0, NumberText.parse("9007199254740993"));
    assertEquals(9007199254740994.0, NumberText.parse("9007199254740993." + "0".repeat(900) + "1"));
    assertEquals(9007199254740992.0, NumberText.parse("9007199254740993." + "0".repeat(900)));
    assertEquals(9007199254740994.0, NumberText.parse("9007199254740993" + "0".repeat(900) + "1e-901"));
  }

  @Test
  void integerTokensAreTold() {
    assertTrue(NumberText.isIntegerToken("7"));
    assertTrue(NumberText.isIntegerToken("-0"));
    assertFalse(NumberText.isIntegerToken("7.0"));
    assertFalse(NumberText.isIntegerToken("7e0"));
    assertFalse(NumberText.isIntegerToken("7E0"));
  }
}
