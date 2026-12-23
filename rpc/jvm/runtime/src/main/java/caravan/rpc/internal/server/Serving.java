package caravan.rpc.internal.server;

import java.util.concurrent.CompletableFuture;

/**
 * The handle a server gives ({@code wire/startup-v2.md} §9.1, §10): whether it serves calls,
 * whether it drains, a drain that can be awaited, and an end.
 */
public interface Serving {
  /**
   * Whether calls are served now: health answers {@code 200}.
   *
   * @return true when ready and not draining
   */
  boolean ready();

  /**
   * Whether a drain has begun: health and new calls answer {@code 503}, a call after
   * authentication.
   *
   * @return true while draining, and once closed
   */
  boolean draining();

  /**
   * Begins the drain; while it drains, asking again changes nothing but gives another future.
   *
   * @return a future that completes when the requests admitted before are answered and, for a server
   *     that owns its connections, those are closed; it never fails
   */
  CompletableFuture<Void> drain();

  /** Ends at once, without waiting for calls in flight. Calling it again changes nothing. */
  void close();
}
