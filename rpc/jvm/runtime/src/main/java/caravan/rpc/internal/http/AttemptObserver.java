package caravan.rpc.internal.http;

import java.net.InetSocketAddress;

/**
 * Counts attempts: what an application counts with, since it cannot supply an HTTP client.
 *
 * <p>It is called at most once for an exchange: after the name lookup, immediately before the
 * connection is opened, and only if the exchange is still live then. A lookup that fails, or that
 * returns after the deadline or an abort, calls nothing and connects nothing. It counts attempts
 * to connect, not requests delivered: a refused connection is one attempt and no request.
 */
@FunctionalInterface
public interface AttemptObserver {
  /**
   * Called on the exchange's I/O thread just before it connects. It should return promptly; the
   * deadline runs meanwhile. If it throws, the exchange opens no connection and ends {@link
   * Outcome.NotSent} at {@link Stage#CONNECT}.
   *
   * @param address the one address the exchange is about to connect to
   */
  void beforeConnect(InetSocketAddress address);
}
