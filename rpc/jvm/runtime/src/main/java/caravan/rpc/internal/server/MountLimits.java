package caravan.rpc.internal.server;

import java.time.Duration;
import java.util.Objects;

/**
 * The bounds of a mount. Every other bound of the connection (its head, its body, its writes, its
 * {@code 100 Continue}) is the host server's.
 *
 * @param discard how long the mount drops what a caller still sends after an answer that left its
 *     body unread, before it closes the exchange (2 s, as Go and TypeScript); checked between reads of
 *     the host's stream
 * @param discardBytes the most bytes dropped so (16 MiB, as Go and TypeScript)
 */
public record MountLimits(Duration discard, long discardBytes) {
  /** Checks the bounds. */
  public MountLimits {
    Objects.requireNonNull(discard, "discard");
    if (discard.isNegative() || discard.isZero() || discard.compareTo(Duration.ofDays(1)) > 0) {
      throw new IllegalArgumentException("discard is positive and at most a day");
    }
    if (discardBytes < 0) {
      throw new IllegalArgumentException("discardBytes is not negative");
    }
  }

  /**
   * 2 s and 16 MiB.
   *
   * @return the default limits
   */
  public static MountLimits defaults() {
    return new MountLimits(ListenerLimits.DISCARD, ListenerLimits.DISCARD_BYTES);
  }
}
