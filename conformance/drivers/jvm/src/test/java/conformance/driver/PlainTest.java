package conformance.driver;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertThrows;

import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;

class PlainTest {
  enum Mode {
    FAST("fast");

    private final String wire;

    Mode(String wire) {
      this.wire = wire;
    }

    public String wire() {
      return wire;
    }
  }

  record Inner(byte[] payload, String note) {}

  record Outer(long n, double f, boolean flag, Mode mode, List<String> items, Map<String, Long> counts, Inner inner) {}

  @Test
  void typedValuesBecomeTheJsonAVectorHolds() {
    Map<String, Long> counts = new LinkedHashMap<>();
    counts.put("a", 1L);
    Outer outer = new Outer(7, 1.5, true, Mode.FAST, List.of("x"), counts, new Inner(new byte[] {1, 2, 3}, null));
    assertEquals(
        "{\"n\":7,\"f\":1.5,\"flag\":true,\"mode\":\"fast\",\"items\":[\"x\"],\"counts\":{\"a\":1},\"inner\":{\"payload\":\"AQID\",\"note\":null}}",
        Json.write(Plain.of(outer)));
  }

  @Test
  void aNumberJsonCannotHoldFailsTheDriver() {
    assertThrows(IllegalArgumentException.class, () -> Plain.of(Double.NaN));
    assertThrows(IllegalArgumentException.class, () -> Plain.of(new Object()));
  }
}
