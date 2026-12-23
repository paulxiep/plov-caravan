package caravan.rpc.internal.http;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.io.ByteArrayInputStream;
import java.io.EOFException;
import java.io.InputStream;
import java.io.SequenceInputStream;
import java.lang.management.ManagementFactory;
import java.nio.charset.StandardCharsets;
import java.util.List;
import java.util.Random;
import org.junit.jupiter.api.Test;

/**
 * The transport's limits: the bound on exchanges in flight on each thread model, and what a body
 * costs in memory. A peer that announces a body near the 64 MiB bound and sends a few bytes costs
 * what it sent, measured by the JVM's count of bytes this thread allocated.
 */
class TransportLimitsTest {
  private static final long MIB = 1024 * 1024;

  @Test
  void theBoundIsTheThreadModelsUnlessSetAndThenHoldsOnBoth() {
    HttpTransport.Settings defaults = HttpTransport.Settings.defaults();
    assertEquals(HttpTransport.DEFAULT_BOUND, defaults.maxInFlight());
    assertEquals(512, defaults.bound(false));
    assertEquals(Integer.MAX_VALUE, defaults.bound(true));
    HttpTransport.Settings one = defaults.withMaxInFlight(1);
    assertEquals(1, one.bound(false));
    assertEquals(1, one.bound(true));
    assertThrows(IllegalArgumentException.class, () -> defaults.withMaxInFlight(0));
  }

  /**
   * HotSpot's per-thread allocation counter (its management extension, which the verification images
   * have). The measurement must be supported; a JVM without it fails the test rather than passing it
   * with no evidence.
   */
  private static com.sun.management.ThreadMXBean allocationBean() {
    if (!(ManagementFactory.getThreadMXBean() instanceof com.sun.management.ThreadMXBean)) {
      throw new AssertionError("allocation measurement unavailable: this JVM has no com.sun.management.ThreadMXBean");
    }
    com.sun.management.ThreadMXBean bean = (com.sun.management.ThreadMXBean) ManagementFactory.getThreadMXBean();
    if (!bean.isThreadAllocatedMemorySupported()) {
      throw new AssertionError("allocation measurement unavailable: not supported by this JVM");
    }
    return bean;
  }

  /** The bytes this thread has allocated so far; the counter is on, and a reading below zero fails. */
  private static long allocated(com.sun.management.ThreadMXBean bean) {
    long bytes = bean.getCurrentThreadAllocatedBytes();
    if (bytes < 0) {
      throw new AssertionError("allocation measurement unavailable: the reading is " + bytes);
    }
    return bytes;
  }

  private static InputStream ascii(String text) {
    return new ByteArrayInputStream(text.getBytes(StandardCharsets.ISO_8859_1));
  }

  @Test
  void aBodyAnnouncedLargeAndCutShortCostsWhatArrived() throws Exception {
    // The counter is turned on for the measurement if it is off, and left as it was found.
    com.sun.management.ThreadMXBean bean = allocationBean();
    boolean wasEnabled = bean.isThreadAllocatedMemoryEnabled();
    try {
      if (!wasEnabled) {
        bean.setThreadAllocatedMemoryEnabled(true);
      }
      measure(bean);
    } finally {
      if (!wasEnabled) {
        bean.setThreadAllocatedMemoryEnabled(false);
      }
    }
    assertEquals(wasEnabled, bean.isThreadAllocatedMemoryEnabled(), "the counter is left as it was found");
  }

  private static void measure(com.sun.management.ThreadMXBean bean) throws Exception {
    long announced = 60 * MIB;
    long bound = HttpTransport.DEFAULT_MAX_BODY_BYTES;
    // Warm the paths, so class loading is not counted.
    assertThrows(EOFException.class, () -> BodyReader.readFixed(ascii("0123456789"), 20, bound));
    assertThrows(EOFException.class, () -> BodyReader.readChunked(ascii("14\r\n0123456789"), bound));
    long before = allocated(bean);
    EOFException fixed = assertThrows(EOFException.class, () -> BodyReader.readFixed(ascii("0123456789"), announced, bound));
    long fixedCost = allocated(bean) - before;
    before = allocated(bean);
    assertThrows(EOFException.class, () -> BodyReader.readChunked(ascii(Long.toHexString(announced) + "\r\n0123456789"), bound));
    long chunkedCost = allocated(bean) - before;
    System.out.println("LIMITS body announced " + announced + " bytes, 10 sent: allocated " + fixedCost + " bytes (Content-Length), " + chunkedCost
        + " bytes (chunked)");
    assertEquals("end of stream after 10 of " + announced + " body bytes", fixed.getMessage());
    // Each read allocates its first piece at least, so a reading of nothing is no measurement.
    assertTrue(fixedCost > 0 && chunkedCost > 0, "no allocation measured: " + fixedCost + ", " + chunkedCost);
    assertTrue(fixedCost < MIB, "Content-Length: " + fixedCost + " bytes allocated");
    assertTrue(chunkedCost < MIB, "chunked: " + chunkedCost + " bytes allocated");
  }

  @Test
  void aWholeBodyIsReadExactlyAsItGrows() throws Exception {
    byte[] body = new byte[3 * 1024 * 1024 + 17];
    new Random(7).nextBytes(body);
    assertArrayEquals(body, BodyReader.readFixed(new ByteArrayInputStream(body), body.length, HttpTransport.DEFAULT_MAX_BODY_BYTES));
    String head = Integer.toHexString(body.length) + "\r\n";
    InputStream chunked = new SequenceInputStream(java.util.Collections.enumeration(List.of(ascii(head), new ByteArrayInputStream(body), ascii("\r\n0\r\n\r\n"))));
    assertArrayEquals(body, BodyReader.readChunked(chunked, HttpTransport.DEFAULT_MAX_BODY_BYTES));
    assertArrayEquals(new byte[0], BodyReader.readFixed(ascii(""), 0, 10));
  }
}
