/**
 * The start-up contract's settings, resolved purely ({@code wire/startup-v2.md}): {@link
 * caravan.rpc.internal.settings.Resolver} turns the settings, the known wagons and the arguments
 * given in code into a {@link caravan.rpc.internal.settings.Snapshot} (where each callee is, what is
 * served and how) or a refusal with its code and the names it gives; {@link
 * caravan.rpc.internal.settings.PeerTable} and {@link caravan.rpc.internal.settings.Addresses} read
 * the peer table and the addresses. Nothing here reads the environment or opens a socket.
 *
 * <p>The package is public so that the SDK's other parts can use it. It is not an API for
 * applications and carries no compatibility promise.
 */
package caravan.rpc.internal.settings;
