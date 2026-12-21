package caravan.rpc;

import caravan.rpc.internal.settings.Addresses;
import java.time.Duration;
import java.util.Objects;
import java.util.Optional;

/**
 * Arguments in code for one client, which win over the process's settings ({@code
 * wire/startup-v2.md} §4.2). Immutable; each {@code with…} gives a new value.
 */
public final class ClientOptions {
  private static final ClientOptions DEFAULTS = new ClientOptions(null, null, null, null);

  private final String url;
  private final String token;
  private final Duration timeout;
  private final AttemptObserver observer;

  private ClientOptions(String url, String token, Duration timeout, AttemptObserver observer) {
    this.url = url;
    this.token = token;
    this.timeout = timeout;
    this.observer = observer;
  }

  /** No option given. */
  public static ClientOptions defaults() {
    return DEFAULTS;
  }

  /**
   * The callee's base address: {@code http} or {@code https}, a host, an optional port and an
   * optional trailing {@code /}. It wins over every setting, and over this process providing the
   * interface.
   *
   * @throws IllegalArgumentException when {@code url} is not a base address
   */
  public ClientOptions withUrl(String url) {
    Objects.requireNonNull(url, "url");
    if (Addresses.parseBaseAddress(url) == null) {
      throw new IllegalArgumentException("caravan-rpc: the url is a base address: http or https, a host, an optional port and an optional trailing /");
    }
    return new ClientOptions(url, token, timeout, observer);
  }

  /** The bearer credential to send to a remote callee; an empty one sends no {@code Authorization}. */
  public ClientOptions withToken(String token) {
    return new ClientOptions(url, Objects.requireNonNull(token, "token"), timeout, observer);
  }

  /**
   * The longest each call may take, from before its request to the last byte of its answer; 30
   * seconds unless a setting says otherwise. A call's context may set an earlier deadline.
   *
   * @throws IllegalArgumentException when {@code timeout} is not positive
   */
  public ClientOptions withTimeout(Duration timeout) {
    Objects.requireNonNull(timeout, "timeout");
    if (timeout.isNegative() || timeout.isZero()) {
      throw new IllegalArgumentException("caravan-rpc: the timeout is positive");
    }
    return new ClientOptions(url, token, timeout, observer);
  }

  /** The observer told of each attempt a remote call makes to connect. */
  public ClientOptions withAttemptObserver(AttemptObserver observer) {
    return new ClientOptions(url, token, timeout, Objects.requireNonNull(observer, "observer"));
  }

  /** The callee's base address, if one is given. */
  public Optional<String> url() {
    return Optional.ofNullable(url);
  }

  /** The bearer credential, if one is given. */
  public Optional<String> token() {
    return Optional.ofNullable(token);
  }

  /** The timeout of each call, if one is given. */
  public Optional<Duration> timeout() {
    return Optional.ofNullable(timeout);
  }

  /** The attempt observer, if one is given. */
  public Optional<AttemptObserver> attemptObserver() {
    return Optional.ofNullable(observer);
  }

  @Override
  public String toString() {
    // The credential is never shown.
    return "ClientOptions[url=" + url + ", token=" + (token == null ? "none" : "given") + ", timeout=" + timeout + ", observer=" + (observer != null) + "]";
  }
}
