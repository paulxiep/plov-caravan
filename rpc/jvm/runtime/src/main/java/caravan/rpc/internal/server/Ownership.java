package caravan.rpc.internal.server;

/**
 * Makes the served interfaces this process's own while a server serves them ({@code
 * wire/startup-v2.md} §8, §10). Owners are counted by whoever supplies this, so two servers of one
 * interface keep it this process's own until the last of them stops.
 */
@FunctionalInterface
public interface Ownership {
  /**
   * Begins owning. A server calls this once, when nothing in its start can fail any more and before it
   * answers anything: where this has been called, serving has begun.
   *
   * @return the action that ends this ownership; the server runs it at most once
   */
  Runnable own();

  /**
   * An ownership of nothing.
   *
   * @return an ownership whose beginning and end do nothing
   */
  static Ownership none() {
    return () -> () -> {};
  }
}
