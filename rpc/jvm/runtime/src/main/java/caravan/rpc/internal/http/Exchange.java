package caravan.rpc.internal.http;

/** One exchange in progress, as {@link Transport#start} returns it. */
public interface Exchange {
  /**
   * Ends the exchange now, unless its outcome has already been decided. When this call decides,
   * the exchange's socket is closed, its deadline is cancelled, {@link Outcome.Aborted} is
   * delivered to the listener on this thread, and then this method returns {@code true}. When the
   * transfer or the deadline decided first, that outcome stands, the socket is closed if it still is
   * open, and this method returns {@code false}. It never waits for the exchange's I/O thread.
   * Closing the connection stops nothing the peer has already received.
   *
   * @return whether this call ended the exchange
   */
  boolean abort();
}
