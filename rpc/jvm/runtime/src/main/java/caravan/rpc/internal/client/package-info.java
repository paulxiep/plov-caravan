/**
 * The caller's side of a call over the wire, above the transport: {@link
 * caravan.rpc.internal.client.RemoteCall} starts one exchange and gives the author a future of its
 * own, which aborts the exchange when ended from outside; {@link
 * caravan.rpc.internal.client.Answers} maps the exchange's one outcome to the result or to the
 * error the wire's rules give it.
 *
 * <p>The package is public so that the SDK's other parts can use it. It is not an API for
 * applications and carries no compatibility promise.
 */
package caravan.rpc.internal.client;
