/**
 * The serving side of Wire 2, apart from any HTTP library: {@link
 * caravan.rpc.internal.dispatch.Dispatcher} takes a request's head and a lazy, bounded body, runs
 * health and the eight checks in their order, and gives the status, headers and bytes to answer
 * with, and whether the body was left unread. A listener, a mount and the tests all call it.
 *
 * <p>The package is public so that the SDK's other parts can use it. It is not an API for
 * applications and carries no compatibility promise.
 */
package caravan.rpc.internal.dispatch;
