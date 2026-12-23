/**
 * The SDK's own HTTP/1.1 over a socket, for the caller's side of Wire 2.
 *
 * <ul>
 *   <li>{@link caravan.rpc.internal.http.Transport} is what the call layer uses: it starts one
 *       {@link caravan.rpc.internal.http.Exchange} for one call ({@link
 *       caravan.rpc.internal.http.Request}) and delivers exactly one {@link
 *       caravan.rpc.internal.http.Outcome} to an {@link
 *       caravan.rpc.internal.http.OutcomeListener}; an {@link
 *       caravan.rpc.internal.http.AttemptObserver} counts the attempts to connect.
 *   <li>{@link caravan.rpc.internal.http.HttpTransport} is the transport: one connection per call,
 *       no pool, proxy, redirect or retry, one absolute deadline over the whole exchange.
 *   <li>{@link caravan.rpc.internal.http.HeadReader}, {@link
 *       caravan.rpc.internal.http.BodyReader} and {@link caravan.rpc.internal.http.HttpSyntax}
 *       read heads, frame bodies and check syntax, for the listener as well as the client.
 * </ul>
 *
 * <p>The package is public so that the SDK's other parts can use it. It is not an API for
 * applications and carries no compatibility promise.
 */
package caravan.rpc.internal.http;
