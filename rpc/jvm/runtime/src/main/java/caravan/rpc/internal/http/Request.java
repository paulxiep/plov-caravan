package caravan.rpc.internal.http;

import java.net.URI;
import java.util.List;
import java.util.Objects;

/**
 * One request to send: a {@code POST} of {@code body} to {@code path} on {@code peer}.
 *
 * <p>The transport writes {@code Host}, {@code Content-Length} and {@code Connection: close}
 * itself, then {@code headers} in the order given, between them. The body array is written as it
 * is when the exchange writes it, and must not be changed after {@link Transport#start}.
 *
 * @param peer the peer's base address: {@code http} or {@code https}, a host (a name, an IPv4
 *     address, or an IPv6 address in brackets), an optional port, and no path but {@code /}, no
 *     query, fragment or user information (the start-up contract's peer address)
 * @param path the request target, beginning with {@code /} (for example {@code
 *     /_caravan/rpc/Billing/charge})
 * @param headers the header fields to send, in order
 * @param body the request body
 * @param deadlineNanos the absolute deadline, a value of {@link System#nanoTime()}
 * @param observer told just before the connection opens, or null for none
 */
public record Request(
    URI peer, String path, List<HttpField> headers, byte[] body, long deadlineNanos, AttemptObserver observer) {
  /** Checks for nulls and copies the header list. */
  public Request {
    Objects.requireNonNull(peer, "peer");
    Objects.requireNonNull(path, "path");
    headers = List.copyOf(headers);
    Objects.requireNonNull(body, "body");
  }

  @Override
  public String toString() {
    return "Request[POST " + peer + " " + path + ", " + headers.size() + " fields, " + body.length + " body bytes]";
  }
}
