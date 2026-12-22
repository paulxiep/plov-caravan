package caravan.rpc;

import caravan.rpc.generated.Invoker;
import caravan.rpc.generated.LocalCall;
import caravan.rpc.internal.client.Answers;
import caravan.rpc.internal.client.RemoteCall;
import caravan.rpc.internal.codec.CodecFault;
import caravan.rpc.internal.codec.MethodCodec;
import caravan.rpc.internal.codec.WagonCodec;
import caravan.rpc.internal.dispatch.Dispatcher;
import caravan.rpc.internal.dispatch.Routes;
import caravan.rpc.internal.http.HttpTransport;
import caravan.rpc.internal.http.Transport;
import caravan.rpc.internal.settings.Addresses;
import caravan.rpc.internal.settings.Resolver;
import caravan.rpc.internal.settings.Snapshot;
import java.net.URI;
import java.util.ArrayList;
import java.util.Collections;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.TreeMap;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.ConcurrentHashMap;
import java.util.function.Supplier;

/**
 * A runtime: the settings read once, the providers registered in this process, and the clients
 * that call them, here or over Wire 2.
 *
 * <pre>{@code
 * Caravan rpc = Caravan.create();
 * rpc.provide(Billing.WAGON, new LedgerBilling());
 * Billing billing = rpc.client(Billing.WAGON);
 * Receipt receipt = billing.charge(CallContext.background(), Billing.ChargeArgs.of("c1", 250)).join();
 * }</pre>
 *
 * <p><b>Where a call goes</b> ({@code wire/startup-v2.md} §4, §5). A client decides its callee
 * when it is built, so that a refusal of the settings ({@link StartupRefusal}) is thrown at once,
 * and decides it again at a call when the set of interfaces this process serves has changed since:
 * a method reference saved earlier follows what the process serves now. A callee in this process
 * is the provider registered when the call is made; none gives {@link RpcContractError} {@code
 * no-provider}. A callee at a function address is refused with {@code function-unsupported} before
 * any I/O: its requests must be signed by the platform, which this SDK does not do. A call whose
 * arguments do not fit the description fails with {@code bad-argument} and status {@code 0} before
 * anything is sent.
 *
 * <p><b>A remote call</b> is one request over one new connection, never sent again, under one
 * deadline: the client's timeout, or the context's deadline when that is earlier. The future it
 * returns is the SDK's own: ending it ({@code cancel}, {@code complete}, …) closes the connection
 * before any dependent action runs, which stops nothing the peer has already received.
 */
public final class Caravan {
  static {
    // The SDK's servers reach a runtime's routes through the internal entry.
    Routes.install(Caravan::route);
  }

  private final Supplier<Map<String, String>> settingsSource;
  private final Supplier<Transport> transportSource;
  private volatile Map<String, String> settings;
  private volatile Transport transport;
  private int maxCallsInFlight = HttpTransport.DEFAULT_BOUND; // the thread model's default until set

  private final Map<Wagon<?, ?, ?>, Object> providers = new ConcurrentHashMap<>();
  // Every handle provided or asked for a client, in that order: the wagons the resolver knows.
  private final Map<Caller<?, ?>, Boolean> known = Collections.synchronizedMap(new LinkedHashMap<>());

  // The active serving set: owners by interface, absent until serving begins (wire/startup-v2.md §8),
  // which a start that fails never does: until then the role says what is local.
  // Guarded by itself, never by this object, which is the application's to lock: a server gives its
  // interfaces back on a thread of its own while the application may be waiting for that.
  private final Map<String, Integer> owners = new TreeMap<>();
  private boolean servingBegan;
  private volatile long servingChanges;

  private Caravan(Supplier<Map<String, String>> settingsSource, Supplier<Transport> transportSource) {
    this.settingsSource = settingsSource;
    this.transportSource = transportSource;
  }

  /**
   * A runtime whose settings are the process's environment, read when the first client is built or
   * serving begins.
   */
  public static Caravan create() {
    return new Caravan(System::getenv, null);
  }

  /** A runtime whose settings are {@code settings} instead of the environment; they are copied now. */
  public static Caravan create(Map<String, String> settings) {
    Map<String, String> copy = Map.copyOf(settings);
    return new Caravan(() -> copy, null);
  }

  /**
   * A runtime that reads no settings: its clients call providers in this process, unless a client
   * is given an address in code ({@link ClientOptions#withUrl}).
   */
  public static Caravan inProcess() {
    return new Caravan(Map::of, null);
  }

  /** A runtime whose settings come from {@code source}, asked once, as {@link #create()} asks the environment: for tests of the SDK. */
  static Caravan over(Supplier<Map<String, String>> source) {
    return new Caravan(Objects.requireNonNull(source, "source"), null);
  }

  /** A runtime over {@code transport}, for tests of the SDK. */
  static Caravan create(Map<String, String> settings, Transport transport) {
    Map<String, String> copy = Map.copyOf(settings);
    Objects.requireNonNull(transport, "transport");
    return new Caravan(() -> copy, () -> transport);
  }

  /**
   * Bounds the remote calls whose I/O runs at once, on platform and on virtual threads alike: a
   * call over the bound waits for a slot with its deadline running, and one that has not started
   * by its deadline fails as a deadline with nothing written and no attempt made. Unless it is set,
   * the bound is 512 where the I/O runs on platform threads (before Java 21) and there is none where
   * it runs on virtual threads (Java 21 and later). Set it before the first remote call.
   *
   * @return this runtime
   * @throws IllegalArgumentException when {@code bound} is below 1
   * @throws IllegalStateException when this runtime has already made a remote call
   */
  public synchronized Caravan maxCallsInFlight(int bound) {
    if (bound < 1) {
      throw new IllegalArgumentException("caravan-rpc: the bound on calls in flight is at least 1");
    }
    if (transport != null) {
      throw new IllegalStateException("caravan-rpc: the bound on calls in flight is set before the first remote call");
    }
    maxCallsInFlight = bound;
    return this;
  }

  Map<String, String> settings() {
    Map<String, String> read = settings;
    if (read == null) {
      synchronized (this) {
        read = settings;
        if (read == null) {
          Map<String, String> source = settingsSource.get();
          read = Collections.unmodifiableMap(new LinkedHashMap<>(source == null ? Map.of() : source));
          settings = read;
        }
      }
    }
    return read;
  }

  private Transport transport() {
    Transport found = transport;
    if (found == null) {
      synchronized (this) {
        found = transport;
        if (found == null) {
          HttpTransport.Settings given = HttpTransport.Settings.defaults();
          if (maxCallsInFlight != HttpTransport.DEFAULT_BOUND) {
            given = given.withMaxInFlight(maxCallsInFlight);
          }
          found = transportSource != null ? transportSource.get() : new HttpTransport(given);
          transport = found;
        }
      }
    }
    return found;
  }

  /**
   * Registers {@code provider} for {@code wagon}, replacing any earlier one; calls made from now on
   * reach it. Only a provider binding's handle takes a provider: the handle of a caller binding is
   * a {@link Caller}, which this method does not accept.
   *
   * @throws IllegalArgumentException when {@code provider} does not implement the generated provider interface
   */
  public <C, P, B> void provide(Wagon<C, P, B> wagon, P provider) {
    Objects.requireNonNull(wagon, "wagon");
    Objects.requireNonNull(provider, "provider");
    if (!wagon.providerType().isInstance(provider)) {
      throw new IllegalArgumentException(
          "caravan-rpc: the provider of " + wagon.name() + " is a " + provider.getClass().getName() + ", which does not implement "
              + wagon.providerType().getName());
    }
    known.put(wagon, Boolean.TRUE);
    providers.put(wagon, provider);
  }

  /**
   * The generated caller view of {@code wagon}, calling it where the settings and this process say.
   *
   * @throws StartupRefusal when the settings refuse the client ({@code wire/startup-v2.md} §4.3)
   */
  public <C, B> C client(Caller<C, B> wagon) {
    return client(wagon, ClientOptions.defaults());
  }

  /**
   * The generated caller view of {@code wagon}, with arguments in code that win over the settings.
   *
   * @throws StartupRefusal when the settings refuse the client ({@code wire/startup-v2.md} §4.3)
   */
  public <C, B> C client(Caller<C, B> wagon, ClientOptions options) {
    Objects.requireNonNull(wagon, "wagon");
    Objects.requireNonNull(options, "options");
    known.putIfAbsent(wagon, Boolean.TRUE);
    Resolver.ClientArguments args = new Resolver.ClientArguments(options.url().orElse(null), options.token().orElse(null),
        options.timeout().map(t -> Math.max(1, saturatedMillis(t))).orElse(null));
    Decider decider = new Decider(wagon, args, options.attemptObserver().orElse(null));
    decider.decide();
    return Objects.requireNonNull(wagon.callerView.apply(new Client(wagon, decider)), "caller view");
  }

  private static long saturatedMillis(java.time.Duration duration) {
    try {
      return duration.toMillis();
    } catch (ArithmeticException e) {
      return Long.MAX_VALUE;
    }
  }

  /** The generated blocking view of {@code wagon}: each method waits for the call and throws its error. */
  public <C, B> B blocking(Caller<C, B> wagon) {
    return blocking(wagon, ClientOptions.defaults());
  }

  /** The generated blocking view of {@code wagon}, with arguments in code; see {@link #client(Caller, ClientOptions)}. */
  public <C, B> B blocking(Caller<C, B> wagon, ClientOptions options) {
    return Objects.requireNonNull(wagon.blockingView.apply(client(wagon, options)), "blocking view");
  }

  // ----- the resolver's inputs -----

  /**
   * One registration for each known wagon, as Go and TypeScript pass them: two distinct generated
   * wagons of one interface (two files, in two packages or two class loaders) are two
   * registrations of one name, which the resolver refuses with {@code setting-collision}
   * ({@code wire/startup-v2.md} §2).
   */
  List<Resolver.Registration> registrations() {
    List<Caller<?, ?>> handles;
    synchronized (known) {
      handles = new ArrayList<>(known.keySet());
    }
    List<Resolver.Registration> out = new ArrayList<>();
    for (Caller<?, ?> handle : handles) {
      boolean provided = handle instanceof Wagon && providers.containsKey(handle);
      out.add(new Resolver.Registration(handle.name(), provided, handle.version()));
    }
    return out;
  }

  private List<String> serving() {
    synchronized (owners) {
      return servingBegan ? new ArrayList<>(owners.keySet()) : null;
    }
  }

  /**
   * Counts {@code interfaces} as served until the returned action runs: what a listener or a mount
   * does while it serves. Owners are counted, so two servers of one interface keep it served until
   * both stop. Every client decides its callee again at its next call. Serving has begun for good with
   * the first call of this, so a server makes it only when its start can no longer fail.
   */
  Runnable own(List<String> interfaces) {
    synchronized (owners) {
      servingBegan = true;
      servingChanges++;
      for (String name : interfaces) {
        owners.merge(name, 1, Integer::sum);
      }
    }
    boolean[] released = {false};
    return () -> {
      synchronized (owners) {
        if (released[0]) {
          return;
        }
        released[0] = true;
        servingChanges++;
        for (String name : interfaces) {
          owners.computeIfPresent(name, (k, n) -> n == 1 ? null : n - 1);
        }
      }
    };
  }

  /** One client's callee, as last decided, and how often the serving set had changed then. */
  private record Decision(long servingChanges, Snapshot.Callee callee, String token) {}

  /** The decision of one client, made again when the serving set has changed. */
  private final class Decider {
    private final Caller<?, ?> wagon;
    private final Resolver.ClientArguments args;
    private final caravan.rpc.internal.http.AttemptObserver observer;
    private final List<Resolver.Registration> registrations;
    private volatile Decision decision;

    Decider(Caller<?, ?> wagon, Resolver.ClientArguments args, AttemptObserver observer) {
      this.wagon = wagon;
      this.args = args;
      this.observer = observer == null ? null : observer::beforeConnect;
      this.registrations = registrations();
    }

    Decision decide() {
      Decision current = decision;
      long changes = servingChanges;
      if (current != null && current.servingChanges() == changes) {
        return current;
      }
      Map<String, String> read = settings();
      Resolver.Input input = new Resolver.Input(read, Resolver.Runtime.PROCESS, Resolver.Phase.CLIENT, registrations, Map.of(wagon.name(), args), null, null,
          serving());
      Resolver.Resolution resolution = Resolver.resolve(input);
      if (resolution instanceof Resolver.Refused) {
        Resolver.Refusal refusal = ((Resolver.Refused) resolution).refusal();
        throw new StartupRefusal(refusal.code(), refusal.names());
      }
      Snapshot.Callee callee = ((Resolver.Resolved) resolution).snapshot().clients().get(wagon.name());
      String token = null;
      if (callee instanceof Snapshot.Callee.Http) {
        // Once in the JVM, before the first remote call: so a cold JVM's first call does not spend
        // its deadline loading what the call uses.
        RemoteCall.prepare();
        Snapshot.TokenSource source = ((Snapshot.Callee.Http) callee).token();
        if (source instanceof Snapshot.TokenSource.Explicit) {
          token = args.token();
        } else if (source instanceof Snapshot.TokenSource.Setting) {
          token = read.get(((Snapshot.TokenSource.Setting) source).name());
        }
      }
      current = new Decision(changes, callee, token);
      decision = current;
      return current;
    }
  }

  // ----- calls -----

  private static <R> CompletableFuture<R> refused(String code, String message) {
    return CompletableFuture.failedFuture(new RpcContractError(0, code, message));
  }

  /** The calls of one client: each goes where its decider says when it is made. */
  private final class Client implements Invoker {
    private final Caller<?, ?> wagon;
    private final Decider decider;

    Client(Caller<?, ?> wagon, Decider decider) {
      this.wagon = wagon;
      this.decider = decider;
    }

    @Override
    public <P, A, R> CompletableFuture<R> call(String method, CallContext ctx, A args, LocalCall<P, A, R> local) {
      long started = System.nanoTime(); // the client's timeout runs from here
      String what = wagon.name() + "." + method;
      if (ctx == null) {
        return refused("bad-argument", what + ": the call context is null; pass CallContext.background()");
      }
      if (args == null) {
        return refused("bad-argument", what + ": the arguments are null");
      }
      Decision decision;
      try {
        decision = decider.decide();
      } catch (StartupRefusal refusal) {
        return CompletableFuture.failedFuture(refusal);
      }
      Snapshot.Callee callee = decision.callee();
      if (callee instanceof Snapshot.Callee.Function) {
        return refused("function-unsupported", what + ": " + wagon.name() + " is reached at a function address, whose requests the platform must sign;"
            + " this SDK cannot sign them");
      }
      if (callee instanceof Snapshot.Callee.Http) {
        return remote(what, method, ctx, args, (Snapshot.Callee.Http) callee, decision.token(), started);
      }
      Object provider = wagon instanceof Wagon ? providers.get(wagon) : null;
      if (provider == null || local == null) {
        return refused("no-provider", what + ": " + wagon.name() + " has no provider in this process; provide one, or set "
            + Resolver.peerSetting(wagon.name()) + " to call it over the wire");
      }
      // The provider was checked against the handle's provider interface when it was registered.
      @SuppressWarnings("unchecked")
      P typed = (P) provider;
      return LocalCalls.invoke(what, typed, ctx, args, local);
    }

    private <A, R> CompletableFuture<R> remote(
        String what, String method, CallContext ctx, A args, Snapshot.Callee.Http callee, String token, long started) {
      WagonCodec codec = wagon.codec;
      MethodCodec target = codec.method(method);
      if (target == null) {
        throw new IllegalStateException("caravan-rpc: " + what + " is not in the description the file embeds; generate the file again");
      }
      byte[] body;
      try {
        body = target.encodeRequest(args);
      } catch (CodecFault fault) {
        return refused("bad-argument", what + ": " + fault.getMessage());
      }
      Transport through = transport();
      Addresses.BaseAddress address = Addresses.parseBaseAddress(callee.url());
      // An IPv6 host keeps its brackets.
      URI peer = URI.create(address.scheme() + "://" + address.host() + (address.port() < 0 ? "" : ":" + address.port()) + "/");
      Answers.Call call = new Answers.Call(what, callee.url(), codec, target);
      RemoteCall.Target where = new RemoteCall.Target(peer, callee.url(), token, callee.timeoutMs(), decider.observer);
      try {
        return RemoteCall.start(through, call, wagon.identity(), where, ctx, body, started);
      } catch (IllegalArgumentException refused) {
        // The transport refuses a request it cannot write (a header value, the peer address) before
        // any I/O: the call's own inputs are at fault, and nothing was sent.
        return refused("bad-argument", what + ": the request to " + callee.url() + " cannot be written: " + refused.getMessage());
      }
    }
  }

  // ----- serving -----

  private final Lifecycle lifecycle = new Lifecycle(this);

  /**
   * Runs the application as its role says ({@code wire/startup-v2.md} §5, §9). With no role it runs
   * {@code main} on this thread and returns what it returns, or throws what it throws; nothing is
   * served and no signal handler is installed. Under {@code serve:} it serves the role's interfaces
   * and never runs {@code main}; under {@code main+serve:} it serves them and runs {@code main} on
   * this thread beside the server. A serving role owns the stop signals: the first {@code SIGTERM}
   * or {@code SIGINT} drains and ends the process with {@code 0} (with {@code 1} when {@code main}
   * raised and so began the drain, or is waited for and fails after the signal), the second ends it at
   * once with {@code 128 + n}; then {@code run} does not return. A refusal ({@code wire/startup-v2.md}
   * §9.3) writes one line to standard error and ends the process with {@code 2}, before any socket
   * opens.
   *
   * <p>Under {@code main+serve:} two things end the process: a stop signal and the end of {@code
   * main}, with {@code 0} when it returned and {@code 1} when it threw. Draining or closing the server
   * from code ends the server alone ({@link ServingHandle}), and the JVM goes on until {@code main} has
   * ended, also when {@code run} was called on a daemon or a virtual thread. Under {@code serve:} that
   * ends the process with {@code 0}.
   *
   * <p>A start-up that fails, because the address cannot be bound or the before-ready hook throws, is
   * what {@code run} throws, once the port is free again, the signal handlers are back where nothing
   * else needs the SDK's, and {@code main}, which is interrupted, has ended. The exit is then the
   * application's, which may also call {@code run} again: nothing of the failed run is left. When the
   * address could not be bound, clients of this runtime go on calling where they called before.
   *
   * <p>A run that serves keeps its thread until the process ends. Inside one, on the thread of its
   * {@code main} or of its before-ready hook, a second run that serves is refused: start it on a thread
   * of its own. {@link #serve(ServeOptions)}, {@link #mount(Wagon[])} and a run with no role are not. Once
   * a stop is decided, no run that serves begins on any thread, a stop callback's and a shutdown hook's
   * included.
   *
   * @throws IllegalStateException when a run that serves is begun inside another, or while the process is
   *     stopping: nothing is bound then, and what runs goes on
   */
  public <T> T run(Main<T> main) throws Exception {
    return run(main, RunOptions.defaults());
  }

  /** {@link #run(Main)}, with arguments in code. */
  public <T> T run(Main<T> main, RunOptions options) throws Exception {
    Objects.requireNonNull(main, "main");
    Objects.requireNonNull(options, "options");
    return lifecycle.run(main, options);
  }

  /**
   * Serves the role's interfaces standalone, as {@link #serve(ServeOptions)} does with no arguments.
   */
  public ServingHandle serve() {
    return serve(ServeOptions.defaults());
  }

  /**
   * Serves interfaces standalone, on the SDK's own listener, started in code ({@code
   * wire/startup-v2.md} §5, §6, §9.1): the wagons given, or the role's when none is given (none and
   * no role is {@code role-invalid}). It returns once the listener is ready, the before-ready hook
   * having returned. Serving in code owns the stop signals as a role does: the first stop signal
   * drains every standalone server of the process and ends it with {@code 0}, the second ends it at
   * once with {@code 128 + n}; a refusal writes its line and ends the process with {@code 2}; and the
   * signals cannot be owned under {@code java -Xrs}, in a run-time image without {@code
   * jdk.unsupported} or where the launcher had {@code SIGTERM} ignored, which is the refusal {@code
   * signals-unavailable}. When the server is closed or
   * drained from code, the signal handlers that were there before are put back, unless another server or
   * a running {@code main} beside one still needs the SDK's, before {@link ServingHandle#closed()} completes.
   * {@link ServeOptions#withHostManagedSignals()} leaves the signals to the application instead.
   *
   * @throws StartupRefusal when the checks refuse and the application keeps the signals
   * @throws java.io.UncheckedIOException when the address cannot be bound
   * @throws RuntimeException what the before-ready hook threw, a checked exception wrapped: the server
   *     is closed by then, its port free and its hold on the signals given back
   * @throws IllegalStateException when the process is stopping, unless the application keeps the signals:
   *     nothing is bound then
   */
  public ServingHandle serve(ServeOptions options) {
    Objects.requireNonNull(options, "options");
    return lifecycle.serve(options);
  }

  /**
   * Mounts the wire's routes for {@code wagons} (none: the role's interfaces) in an HTTP server the
   * application owns ({@code wire/startup-v2.md} §10). No signal handler is installed and no listen
   * setting is read; the refusal is thrown, never turned into an exit.
   *
   * @throws StartupRefusal when the serving checks refuse
   */
  public Mounted mount(Wagon<?, ?, ?>... wagons) {
    List<Wagon<?, ?, ?>> list = new ArrayList<>();
    for (Wagon<?, ?, ?> wagon : wagons) {
      list.add(Objects.requireNonNull(wagon, "wagon"));
    }
    return lifecycle.mount(list);
  }

  /** Makes {@code wagon} known to the checks, as a client or a provider does. */
  void know(Caller<?, ?> wagon) {
    known.putIfAbsent(wagon, Boolean.TRUE);
  }

  /** The provided wagon named {@code name}, or null. */
  Wagon<?, ?, ?> providedWagon(String name) {
    for (Map.Entry<Wagon<?, ?, ?>, Object> entry : providers.entrySet()) {
      if (entry.getKey().name().equals(name)) {
        return entry.getKey();
      }
    }
    return null;
  }

  /**
   * The route of {@code wagon} for a dispatcher: its codec, whether it has a provider now, and a
   * call to the provider registered when each call is made, through the generated file's own local
   * path (defaults applied, the provider's stage followed and never asked for {@code
   * toCompletableFuture()}).
   */
  Dispatcher.Route route(Wagon<?, ?, ?> wagon) {
    known.putIfAbsent(wagon, Boolean.TRUE);
    Object view = wagon.callerView.apply(new Invoker() {
      @Override
      public <P, A, R> CompletableFuture<R> call(String method, CallContext ctx, A args, LocalCall<P, A, R> local) {
        Object provider = providers.get(wagon);
        if (provider == null || local == null) {
          return refused("no-provider", wagon.name() + "." + method + ": " + wagon.name() + " has no provider in this process");
        }
        @SuppressWarnings("unchecked")
        P typed = (P) provider;
        return LocalCalls.invoke(wagon.name() + "." + method, typed, ctx, args, local);
      }
    });
    return new Dispatcher.Route() {
      @Override
      public WagonCodec codec() {
        return wagon.codec;
      }

      @Override
      public boolean provided() {
        return providers.containsKey(wagon);
      }

      @Override
      public CompletableFuture<Object> call(MethodCodec method, CallContext ctx, Object args) {
        return method.call(view, ctx, args);
      }
    };
  }
}
