/**
 * Serving Wire 2 over HTTP/1.1: the SDK's own standalone listener and a mount in a server the
 * application owns, both over the one dispatcher of {@link caravan.rpc.internal.dispatch}.
 *
 * <ul>
 *   <li>{@link caravan.rpc.internal.server.Listener} binds and serves on connections of its own,
 *       every phase of a connection under an absolute deadline ({@link
 *       caravan.rpc.internal.server.ListenerLimits}), with admission and drain under one lock.
 *   <li>{@link caravan.rpc.internal.server.Mount} is a {@code com.sun.net.httpserver.HttpHandler}
 *       for the application's own server: the host owns the port and its limits.
 *   <li>Both give a {@link caravan.rpc.internal.server.Serving} handle (ready, draining, drain,
 *       close) and own the served interfaces through an {@link
 *       caravan.rpc.internal.server.Ownership} while they serve.
 * </ul>
 *
 * <p>Nothing here reads a setting, a system property or a signal: the process lifecycle does that
 * and gives the servers what they need in code.
 *
 * <p>The package is public so that the SDK's other parts can use it. It is not an API for
 * applications and carries no compatibility promise.
 */
package caravan.rpc.internal.server;
