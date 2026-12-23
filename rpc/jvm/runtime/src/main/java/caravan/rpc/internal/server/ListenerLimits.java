package caravan.rpc.internal.server;

import java.time.Duration;
import java.util.Objects;

/**
 * The bounds of one listener, set in code: no setting and no system property is read. Every time
 * is an absolute deadline for its phase of a connection, not a wait between bytes (except {@code
 * bodyStall}, which bounds a wait between bytes inside the body's total); the time a provider's
 * own code takes is bounded by none of them.
 *
 * <p>The body total and the write total are 60 s each, as the head: a body at the default limit of
 * 4 MiB then needs a caller that sends at least about 70 KB/s, and an answer is taken at the same
 * rate; a slower caller is cut. The stall stays shorter (30 s), so a caller that stops is cut
 * before one that is merely slow.
 *
 * @param head a request's head, from the connection's accept or from the end of the previous
 *     answer on it, to the head's last byte (60 s, as Go and TypeScript)
 * @param bodyStall a request body without a byte (30 s, as TypeScript)
 * @param bodyTotal a whole request body, from the moment it is asked for (60 s)
 * @param writeTotal one answer, and one {@code 100 Continue}, from its first byte to its last (60
 *     s)
 * @param discard dropping what a caller still sends after an answer that left its body unread (2
 *     s, as Go and TypeScript)
 * @param discardBytes the most bytes dropped so (16 MiB, as Go and TypeScript)
 * @param closeWait how long a connection with a request in progress has when the drain closes the
 *     listener (1 s, as Go and TypeScript)
 * @param maxHeadBytes the most bytes of one request head, line endings included (64 KiB)
 * @param workers the most requests served at once, each from its admission to its answer written
 *     (256). A request is admitted when a worker is given to it; one whose head is whole while every
 *     worker is busy waits, first come first served, with its head deadline still running, and is
 *     refused at once if a drain begins as it waits. Neither a refusal, nor reading a head, nor
 *     sitting idle between requests takes a worker.
 * @param maxConnections the most connections open at once, each with a thread of its own that reads
 *     its heads ({@value #MAX_CONNECTIONS_VIRTUAL} where the JVM has virtual threads, {@value
 *     #MAX_CONNECTIONS_PLATFORM} on platform threads). At the cap, the next connection accepted
 *     makes room: the oldest open connection that has sent nothing, since its accept or since its
 *     last answer, is closed. When every open connection has a request in progress, the new
 *     connection is closed at once, unanswered. Callers that send nothing therefore cost a
 *     connection each, never a worker, and the newest of them keep their place.
 */
public record ListenerLimits(
    Duration head,
    Duration bodyStall,
    Duration bodyTotal,
    Duration writeTotal,
    Duration discard,
    long discardBytes,
    Duration closeWait,
    int maxHeadBytes,
    int workers,
    int maxConnections) {
  /** The default head deadline. */
  public static final Duration HEAD = Duration.ofSeconds(60);
  /** The default body stall. */
  public static final Duration BODY_STALL = Duration.ofSeconds(30);
  /** The default body total. */
  public static final Duration BODY_TOTAL = Duration.ofSeconds(60);
  /** The default write total. */
  public static final Duration WRITE_TOTAL = Duration.ofSeconds(60);
  /** The default discard time. */
  public static final Duration DISCARD = Duration.ofSeconds(2);
  /** The default discard bytes. */
  public static final long DISCARD_BYTES = 16L * 1024 * 1024;
  /** The default bound on a request in progress at the drain's close. */
  public static final Duration CLOSE_WAIT = Duration.ofSeconds(1);
  /** The default bound on a request head. */
  public static final int MAX_HEAD_BYTES = 64 * 1024;
  /** The default number of workers. */
  public static final int WORKERS = 256;
  /** The default bound on open connections where the JVM has virtual threads. */
  public static final int MAX_CONNECTIONS_VIRTUAL = 4096;
  /** The default bound on open connections on platform threads. */
  public static final int MAX_CONNECTIONS_PLATFORM = 512;

  /** Checks every bound. */
  public ListenerLimits {
    positive(head, "head");
    positive(bodyStall, "bodyStall");
    positive(bodyTotal, "bodyTotal");
    positive(writeTotal, "writeTotal");
    positive(discard, "discard");
    Objects.requireNonNull(closeWait, "closeWait");
    if (closeWait.isNegative()) {
      throw new IllegalArgumentException("closeWait is not negative");
    }
    if (discardBytes < 0) {
      throw new IllegalArgumentException("discardBytes is not negative");
    }
    if (maxHeadBytes < 64) {
      throw new IllegalArgumentException("maxHeadBytes is at least 64");
    }
    if (workers < 1) {
      throw new IllegalArgumentException("workers is at least 1");
    }
    if (maxConnections < 1) {
      throw new IllegalArgumentException("maxConnections is at least 1");
    }
  }

  private static void positive(Duration d, String name) {
    Objects.requireNonNull(d, name);
    if (d.isNegative() || d.isZero() || d.compareTo(Duration.ofDays(1)) > 0) {
      throw new IllegalArgumentException(name + " is positive and at most a day");
    }
  }

  /**
   * The defaults, documented on each component.
   *
   * @return the default limits
   */
  public static ListenerLimits defaults() {
    int connections = ServerThreads.virtualConnections() ? MAX_CONNECTIONS_VIRTUAL : MAX_CONNECTIONS_PLATFORM;
    return new ListenerLimits(HEAD, BODY_STALL, BODY_TOTAL, WRITE_TOTAL, DISCARD, DISCARD_BYTES, CLOSE_WAIT, MAX_HEAD_BYTES, WORKERS, connections);
  }

  /**
   * These limits with another head deadline.
   *
   * @param value the deadline
   * @return new limits
   */
  public ListenerLimits withHead(Duration value) {
    return new ListenerLimits(value, bodyStall, bodyTotal, writeTotal, discard, discardBytes, closeWait, maxHeadBytes, workers, maxConnections);
  }

  /**
   * These limits with another body stall.
   *
   * @param value the stall
   * @return new limits
   */
  public ListenerLimits withBodyStall(Duration value) {
    return new ListenerLimits(head, value, bodyTotal, writeTotal, discard, discardBytes, closeWait, maxHeadBytes, workers, maxConnections);
  }

  /**
   * These limits with another body total.
   *
   * @param value the total
   * @return new limits
   */
  public ListenerLimits withBodyTotal(Duration value) {
    return new ListenerLimits(head, bodyStall, value, writeTotal, discard, discardBytes, closeWait, maxHeadBytes, workers, maxConnections);
  }

  /**
   * These limits with another write total.
   *
   * @param value the total
   * @return new limits
   */
  public ListenerLimits withWriteTotal(Duration value) {
    return new ListenerLimits(head, bodyStall, bodyTotal, value, discard, discardBytes, closeWait, maxHeadBytes, workers, maxConnections);
  }

  /**
   * These limits with another discard.
   *
   * @param time how long
   * @param bytes how many bytes at most
   * @return new limits
   */
  public ListenerLimits withDiscard(Duration time, long bytes) {
    return new ListenerLimits(head, bodyStall, bodyTotal, writeTotal, time, bytes, closeWait, maxHeadBytes, workers, maxConnections);
  }

  /**
   * These limits with another bound on a request in progress at the drain's close.
   *
   * @param value the bound
   * @return new limits
   */
  public ListenerLimits withCloseWait(Duration value) {
    return new ListenerLimits(head, bodyStall, bodyTotal, writeTotal, discard, discardBytes, value, maxHeadBytes, workers, maxConnections);
  }

  /**
   * These limits with another bound on a request head.
   *
   * @param value the bound in bytes
   * @return new limits
   */
  public ListenerLimits withMaxHeadBytes(int value) {
    return new ListenerLimits(head, bodyStall, bodyTotal, writeTotal, discard, discardBytes, closeWait, value, workers, maxConnections);
  }

  /**
   * These limits with another number of workers.
   *
   * @param value the number
   * @return new limits
   */
  public ListenerLimits withWorkers(int value) {
    return new ListenerLimits(head, bodyStall, bodyTotal, writeTotal, discard, discardBytes, closeWait, maxHeadBytes, value, maxConnections);
  }

  /**
   * These limits with another bound on open connections.
   *
   * @param value the bound
   * @return new limits
   */
  public ListenerLimits withMaxConnections(int value) {
    return new ListenerLimits(head, bodyStall, bodyTotal, writeTotal, discard, discardBytes, closeWait, maxHeadBytes, workers, value);
  }
}
