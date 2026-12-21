package caravan.rpc.internal.http;

import java.net.InetAddress;
import java.net.UnknownHostException;

/**
 * Turns a peer's host into the one address an exchange connects to. The transport's own is
 * {@link #JDK}; another is for tests that need a lookup to fail or to be slow on purpose.
 */
@FunctionalInterface
public interface NameResolver {
  /**
   * The JDK's resolver: {@link InetAddress#getByName}, so the first address the system gives
   * (IPv4 first unless {@code java.net.preferIPv6Addresses} says otherwise), and an address
   * literal read without a lookup.
   */
  NameResolver JDK = InetAddress::getByName;

  /**
   * Looks {@code host} up. A lookup cannot be interrupted: the exchange's deadline may pass while
   * it runs, and then the exchange ends on time and connects nothing when it returns.
   *
   * @param host a name or an address literal (an IPv6 one without brackets)
   * @return the address to connect to
   * @throws UnknownHostException when the name has no address
   */
  InetAddress resolve(String host) throws UnknownHostException;
}
