package caravan.rpc;

import java.util.Objects;
import java.util.Optional;

/**
 * Arguments in code for one client, which win over the process's settings. Immutable; each {@code
 * with…} gives a new value.
 */
public final class ClientOptions {
  private static final ClientOptions DEFAULTS = new ClientOptions(null);

  private final String url;

  private ClientOptions(String url) {
    this.url = url;
  }

  /** No option given. */
  public static ClientOptions defaults() {
    return DEFAULTS;
  }

  /**
   * The callee's base address. A client for a remote peer is not built in this version of the SDK:
   * {@link Caravan#client(Caller, ClientOptions)} refuses an address.
   */
  public ClientOptions withUrl(String url) {
    return new ClientOptions(Objects.requireNonNull(url, "url"));
  }

  /** The callee's base address, if one is given. */
  public Optional<String> url() {
    return Optional.ofNullable(url);
  }
}
