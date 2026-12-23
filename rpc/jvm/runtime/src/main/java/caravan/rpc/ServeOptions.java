package caravan.rpc;

import java.util.ArrayList;
import java.util.Collections;
import java.util.List;
import java.util.Objects;
import java.util.Optional;
import java.util.OptionalInt;
import java.util.OptionalLong;

/**
 * Arguments in code for {@link Caravan#serve(ServeOptions)} ({@code wire/startup-v2.md} §4.2, §6).
 * Each wins over the settings for this server only; every listen setting that is set is still
 * validated. Immutable: each {@code with} gives new options.
 */
public final class ServeOptions {
  private static final ServeOptions DEFAULTS = new ServeOptions(List.of(), null, null, null, null, false);

  private final List<Wagon<?, ?, ?>> wagons;
  private final Integer port;
  private final String host;
  private final Long maxBodyBytes;
  private final BeforeReady beforeReady;
  private final boolean hostManagedSignals;

  private ServeOptions(List<Wagon<?, ?, ?>> wagons, Integer port, String host, Long maxBodyBytes, BeforeReady beforeReady, boolean hostManagedSignals) {
    this.wagons = wagons;
    this.port = port;
    this.host = host;
    this.maxBodyBytes = maxBodyBytes;
    this.beforeReady = beforeReady;
    this.hostManagedSignals = hostManagedSignals;
  }

  /** No arguments: the role's interfaces, the listen settings, the default body limit. */
  public static ServeOptions defaults() {
    return DEFAULTS;
  }

  /** These options serving {@code wagons} instead of the role's interfaces. */
  public ServeOptions withWagons(Wagon<?, ?, ?>... wagons) {
    List<Wagon<?, ?, ?>> list = new ArrayList<>();
    for (Wagon<?, ?, ?> wagon : wagons) {
      list.add(Objects.requireNonNull(wagon, "wagon"));
    }
    return new ServeOptions(Collections.unmodifiableList(list), port, host, maxBodyBytes, beforeReady, hostManagedSignals);
  }

  /** These options listening on {@code port}, over {@code PORT} and {@code CARAVAN_RPC_BIND_ADDR}. */
  public ServeOptions withPort(int port) {
    if (port < 0 || port > 65535) {
      throw new IllegalArgumentException("caravan-rpc: a port is 0 to 65535");
    }
    return new ServeOptions(wagons, port, host, maxBodyBytes, beforeReady, hostManagedSignals);
  }

  /** These options listening on {@code host}; the port still follows the settings unless given. */
  public ServeOptions withHost(String host) {
    return new ServeOptions(wagons, port, Objects.requireNonNull(host, "host"), maxBodyBytes, beforeReady, hostManagedSignals);
  }

  /** These options with {@code maxBodyBytes} as the body limit, over {@code CARAVAN_RPC_MAX_BODY_BYTES}. */
  public ServeOptions withMaxBodyBytes(long maxBodyBytes) {
    if (maxBodyBytes < 1) {
      throw new IllegalArgumentException("caravan-rpc: the body limit is at least 1");
    }
    return new ServeOptions(wagons, port, host, maxBodyBytes, beforeReady, hostManagedSignals);
  }

  /** These options with {@code hook} run after the listener binds and before it is ready. */
  public ServeOptions withBeforeReady(BeforeReady hook) {
    return new ServeOptions(wagons, port, host, maxBodyBytes, Objects.requireNonNull(hook, "hook"), hostManagedSignals);
  }

  /**
   * These options leaving the stop signals to the application ({@code wire/startup-v2.md} §9.2,
   * "Signals and threads"): the SDK installs no signal handler, is not refused for want of one, and
   * never exits the process. A refusal is thrown as {@link StartupRefusal} instead of ending the
   * process; the application drains or closes the server through its {@link ServingHandle} and
   * decides the exit itself. It is the one way to serve standalone under {@code java -Xrs}. A
   * process role always owns the signals.
   */
  public ServeOptions withHostManagedSignals() {
    return new ServeOptions(wagons, port, host, maxBodyBytes, beforeReady, true);
  }

  /** The wagons to serve; empty for the role's interfaces. */
  public List<Wagon<?, ?, ?>> wagons() {
    return wagons;
  }

  /** The listen port, if given. */
  public OptionalInt port() {
    return port == null ? OptionalInt.empty() : OptionalInt.of(port);
  }

  /** The listen host, if given. */
  public Optional<String> host() {
    return Optional.ofNullable(host);
  }

  /** The body limit, if given. */
  public OptionalLong maxBodyBytes() {
    return maxBodyBytes == null ? OptionalLong.empty() : OptionalLong.of(maxBodyBytes);
  }

  /** The before-ready hook, if given. */
  public Optional<BeforeReady> beforeReady() {
    return Optional.ofNullable(beforeReady);
  }

  /** Whether the application keeps the stop signals. */
  public boolean hostManagedSignals() {
    return hostManagedSignals;
  }
}
