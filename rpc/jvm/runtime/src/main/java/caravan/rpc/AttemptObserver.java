package caravan.rpc;

import java.net.InetSocketAddress;

/**
 * Told of each attempt a remote call makes to connect: what an application counts with, since it
 * cannot supply an HTTP client of its own.
 *
 * <p>It is called at most once for a call: after the peer's name has been looked up, just before
 * the connection opens, and only if the call is still live then. A lookup that fails, or that
 * returns after the call's deadline or after its future was ended, calls nothing and connects
 * nothing. It counts attempts to connect, not requests delivered: a refused connection is one
 * attempt and no request. A call to a provider in this process, and a call refused before any I/O,
 * make no attempt.
 */
@FunctionalInterface
public interface AttemptObserver {
  /**
   * Called on the call's own I/O thread just before it connects. It should return at once: the
   * call's deadline runs meanwhile. If it throws, the call opens no connection and fails with an
   * {@link RpcTransportError} whose request was not written.
   *
   * @param address the address the call is about to connect to
   */
  void beforeConnect(InetSocketAddress address);
}
