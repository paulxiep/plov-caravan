package caravan.rpc;

import caravan.rpc.internal.dispatch.Dispatcher;
import caravan.rpc.internal.process.Failures;
import caravan.rpc.internal.process.MainRun;
import caravan.rpc.internal.process.ProcessStop;
import caravan.rpc.internal.process.RunThread;
import caravan.rpc.internal.process.ServerHold;
import caravan.rpc.internal.process.StopSignals;
import caravan.rpc.internal.server.Listener;
import caravan.rpc.internal.server.ListenerLimits;
import caravan.rpc.internal.server.Mount;
import caravan.rpc.internal.server.MountLimits;
import caravan.rpc.internal.settings.Resolver;
import caravan.rpc.internal.settings.Snapshot;
import java.io.IOException;
import java.io.UncheckedIOException;
import java.net.Inet6Address;
import java.net.InetSocketAddress;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CountDownLatch;
import java.util.function.Consumer;

/**
 * How a runtime serves and how its process starts and stops ({@code wire/startup-v2.md} §5, §6,
 * §9, §10): the serving checks, the dispatcher's options from the snapshot, the standalone listener
 * with its stop signals, and the mount. The order of a standalone start is fixed: the settings and
 * the serving checks; then, when the SDK owns the stop signals, their handlers (or the refusal
 * {@code signals-unavailable}), before anything binds and before any thread is started for serving;
 * then the threads it needs, the bind, the ownership of what it serves, the before-ready hook, and
 * ready.
 */
final class Lifecycle {
  private final Caravan rpc;
  /** Starts a thread: another in tests, which make it fail. */
  private final Consumer<Thread> starter;

  Lifecycle(Caravan rpc) {
    this(rpc, Thread::start);
  }

  Lifecycle(Caravan rpc, Consumer<Thread> starter) {
    this.rpc = rpc;
    this.starter = starter;
  }

  /** What the serving checks gave: the snapshot, the interfaces served, and the dispatcher's options. */
  record Prepared(Snapshot snapshot, List<String> served, Dispatcher.Options options) {}

  /**
   * Runs the serving checks for a listener ({@code serve}) or a mount ({@code mount}), both null for
   * the role's listener, and builds what a server needs from their snapshot.
   *
   * @throws StartupRefusal when a check refuses
   */
  Prepared prepare(Resolver.ServeArguments serve, Resolver.MountArguments mount) {
    Map<String, String> settings = rpc.settings();
    Resolver.Input input = new Resolver.Input(settings, Resolver.Runtime.PROCESS, Resolver.Phase.SERVE, rpc.registrations(), Map.of(), serve, mount, null);
    Resolver.Resolution resolution = Resolver.resolve(input);
    if (resolution instanceof Resolver.Refused) {
      Resolver.Refusal refusal = ((Resolver.Refused) resolution).refusal();
      throw new StartupRefusal(refusal.code(), refusal.names());
    }
    Snapshot snapshot = ((Resolver.Resolved) resolution).snapshot();
    Snapshot.Auth auth = snapshot.auth();
    String sharedToken = null;
    List<Dispatcher.Served> served = new ArrayList<>();
    for (String name : snapshot.served()) {
      Wagon<?, ?, ?> wagon = rpc.providedWagon(name);
      if (wagon == null) {
        // The checks passed, so every served interface has a provider (check 11).
        throw new IllegalStateException("caravan-rpc: " + name + " is served but has no provider");
      }
      String token = null;
      String from = auth.served().get(name);
      if (from != null) {
        String value = settings.get(from);
        if (Resolver.SHARED_SECRET.equals(from)) {
          sharedToken = value;
        } else {
          token = value;
        }
      }
      served.add(new Dispatcher.Served(rpc.route(wagon), token));
    }
    // A report only joins standard error's one queue where it arises: its text is made and written there.
    Dispatcher.Options options = new Dispatcher.Options(served, auth.mode(), sharedToken, snapshot.maxBodyBytes().value(), () -> true, Failures::report, Runnable::run);
    return new Prepared(snapshot, snapshot.served(), options);
  }

  /**
   * Writes the refusal line and ends the process with status 2 (§9.3), unless a stop has been decided, which alone
   * ends the process then.
   *
   * @throws IllegalStateException when the process is stopping
   */
  static void exitRefused(StartupRefusal refusal) {
    ProcessStop.requireRunning();
    System.err.println(refusal.line());
    System.err.flush();
    System.exit(2);
  }

  /** Holds the stop signals for a standalone server, or ends the process refused with {@code signals-unavailable}. */
  static ServerHold holdSignals(List<String> served) {
    try {
      return ProcessStop.hold();
    } catch (StopSignals.Unavailable unavailable) {
      // The line is fixed text; the reason is the JVM's (java -Xrs, an image without jdk.unsupported).
      exitRefused(new StartupRefusal("signals-unavailable", served));
      throw new IllegalStateException("unreachable", unavailable);
    }
  }

  // ----- run -----

  /** {@link Caravan#run(Main, RunOptions)}. */
  <T> T run(Main<T> main, RunOptions options) throws Exception {
    Map<String, String> settings = rpc.settings();
    String asked = settings.get(Resolver.ROLE);
    if (asked != null && !asked.isEmpty()) {
      // Before any check, whose refusal would end the process and so the run this is inside of.
      RunThread.requireOutside();
    }
    // Then the caller checks: they parse the role and apply with no role as well.
    Resolver.Resolution first = Resolver.resolve(
        new Resolver.Input(settings, Resolver.Runtime.PROCESS, Resolver.Phase.CLIENT, rpc.registrations(), Map.of(), null, null, null));
    if (first instanceof Resolver.Refused) {
      Resolver.Refusal refusal = ((Resolver.Refused) first).refusal();
      exitRefused(new StartupRefusal(refusal.code(), refusal.names()));
    }
    String role = ((Resolver.Resolved) first).snapshot().role().kind();
    if (role.equals("none")) {
      return main.main(new MainContext(null));
    }
    Prepared prepared;
    try {
      prepared = prepare(null, null);
    } catch (StartupRefusal refusal) {
      exitRefused(refusal);
      throw refusal;
    }
    BeforeReady hook = options.beforeReady().<BeforeReady>map(given -> server -> RunThread.inside(() -> given.beforeReady(server))).orElse(null);
    ServerHold hold = holdSignals(prepared.served());
    // Beside main the server's end from code is its own only; without main it is the process's.
    if (role.equals("main+serve")) {
      runBeside(prepared, hook, hold, main);
    } else {
      Handle handle;
      try {
        handle = bind(prepared, hold, null, hold::endProcess);
      } catch (Throwable failure) {
        throw notBound(hold, failure);
      }
      becomeReady(handle, hook, hold);
    }
    throw waitForExit();
  }

  /** The role's server is not bound: gives its hold back and throws {@code failure}, or, when a stop began first, logs it and waits for the exit. */
  private static RuntimeException notBound(ServerHold hold, Throwable failure) {
    if (hold.abandon()) {
      hold.release();
      throw unchecked(failure);
    }
    Failures.log("the server could not start after the stop began", failure);
    throw waitForExit();
  }

  /**
   * Throws {@code failure} as it is. A checked exception is among them where the application's code threw it
   * undeclared, as a class written in Kotlin or Scala can.
   */
  @SuppressWarnings("unchecked")
  private static <E extends Throwable> RuntimeException unchecked(Throwable failure) throws E {
    throw (E) failure;
  }

  /**
   * Binds the role's server and runs {@code main} on this thread beside it. {@code main} may begin
   * before the server is ready, so the hook has a thread of its own, there before the bind. Returns
   * when the process is ending, whatever the hook does meanwhile; throws the failed start-up when that
   * came first, once the server is closed and {@code main}, which is then interrupted, has ended.
   */
  private void runBeside(Prepared prepared, BeforeReady hook, ServerHold hold, Main<?> main) {
    MainRun run = hold.besideMain();
    CompletableFuture<Throwable> startUpFailure = new CompletableFuture<>();
    CompletableFuture<Handle> bound = new CompletableFuture<>();
    try {
      starter.accept(ahead("caravan-rpc-before-ready", bound, handle -> {
        try {
          becomeReady(handle, hook, hold);
        } catch (RuntimeException | Error failure) {
          startUpFailure.complete(failure);
          run.interrupt();
        }
      }));
      bound.complete(bind(prepared, hold, run, hold::end));
    } catch (Throwable failure) {
      bound.complete(null);
      throw notBound(hold, failure);
    }
    Throwable thrown = null;
    if (run.enter()) {
      try {
        RunThread.inside(() -> main.main(new MainContext(run)));
      } catch (Throwable failure) {
        thrown = failure;
      }
    }
    if (run.ended(thrown)) {
      return;
    }
    Throwable failure = startUpFailure.join();
    if (thrown != null && thrown != failure) {
      failure.addSuppressed(thrown);
    }
    throw unchecked(failure);
  }

  /**
   * A thread, not started, for {@code work} on a server that is still to be bound: so everything a
   * start needs is there before the bind, and a start that lacks it has bound and owned nothing. It
   * waits for {@code server}, and ends with nothing done when that is null.
   */
  private static <T> Thread ahead(String name, CompletableFuture<T> server, Consumer<T> work) {
    return new Thread(() -> {
      T given = server.join();
      if (given != null) {
        work.accept(given);
      }
    }, name);
  }

  /** The thread that started the process waits for the stop, which ends the process: this never returns. */
  private static IllegalStateException waitForExit() {
    CountDownLatch never = new CountDownLatch(1);
    while (true) {
      try {
        never.await();
      } catch (InterruptedException e) {
        // Only the stop ends this; an interrupt from main's own code changes nothing.
      }
    }
  }

  // ----- serve -----

  /** {@link Caravan#serve(ServeOptions)}. */
  ServingHandle serve(ServeOptions options) {
    List<String> names = new ArrayList<>();
    for (Wagon<?, ?, ?> wagon : options.wagons()) {
      rpc.know(wagon);
      names.add(wagon.name());
    }
    Resolver.ServeArguments args = new Resolver.ServeArguments(names, options.port().isPresent() ? options.port().getAsInt() : null,
        options.host().orElse(null), options.maxBodyBytes().isPresent() ? options.maxBodyBytes().getAsLong() : null);
    // Signals left to the application only when it says so and no process role is set: a launch
    // with a role stays strict.
    String role = rpc.settings().get(Resolver.ROLE);
    boolean hostManaged = options.hostManagedSignals() && (role == null || role.isEmpty());
    Prepared prepared;
    try {
      prepared = prepare(args, null);
    } catch (StartupRefusal refusal) {
      if (hostManaged) {
        throw refusal;
      }
      exitRefused(refusal);
      throw refusal;
    }
    ServerHold hold = hostManaged ? null : holdSignals(prepared.served());
    Handle handle;
    try {
      // The application's server: its end from code decides nothing.
      handle = bind(prepared, hold, null, () -> {});
    } catch (Throwable failure) {
      if (hold != null) {
        hold.release();
      }
      throw failure;
    }
    becomeReady(handle, options.beforeReady().orElse(null), hold);
    return handle;
  }

  // ----- the standalone listener -----

  /**
   * Binds the listener, which answers as starting until {@link #becomeReady}, and makes it part of the
   * process's stop when there is a {@code hold}. The listener owns the interfaces last, once nothing
   * here can fail, its own threads and the one that {@linkplain #keepJvm keeps the JVM} included; so
   * a start that fails leaves what this process serves as it was. It gives back what it holds, the
   * interfaces and then its hold on the signals, before its end is announced; so whoever waits for
   * {@link ServingHandle#closed()} finds all of it done.
   *
   * @param run the run of {@code main} beside this server, or null
   * @param ending what the end of this server decides when it comes from code: run before the drain
   *     or the close begins
   * @throws UncheckedIOException when the address cannot be bound; whatever is thrown, nothing is left
   *     open then
   */
  private Handle bind(Prepared prepared, ServerHold hold, MainRun run, Runnable ending) {
    Snapshot.Bind bind = prepared.snapshot().bind();
    String host = bind.host().startsWith("[") ? bind.host().substring(1, bind.host().length() - 1) : bind.host();
    InetSocketAddress address = new InetSocketAddress(host, bind.port());
    List<String> served = prepared.served();
    CompletableFuture<Listener> bound = new CompletableFuture<>();
    Thread keeper = keepJvm(bound, run);
    Listener listener = null;
    try {
      listener = Listener.start(address, prepared.options(), ListenerLimits.defaults(), () -> {
        Runnable disown = rpc.own(served);
        return () -> {
          disown.run();
          if (hold != null) {
            hold.release();
          }
        };
      });
      keeper.setName(keeper.getName() + "-" + listener.address().getPort());
    } catch (IOException e) {
      throw new UncheckedIOException("caravan-rpc: cannot listen on " + bind.host() + ":" + bind.port() + ": " + e.getMessage(), e);
    } finally {
      bound.complete(listener);
    }
    if (hold != null) {
      hold.serving(listener::drain);
    }
    return new Handle(listener, ending);
  }

  /**
   * Starts what keeps the JVM alive until the listener is closed, as the JDK's own HTTP server does (its
   * threads are daemons), so that an application whose own threads have ended goes on serving; and,
   * beside {@code main}, until the run is over, whichever kind of thread {@code main} runs on and
   * however early the server ended.
   *
   * @param bound the listener once it is bound, or null when it is not
   */
  private Thread keepJvm(CompletableFuture<Listener> bound, MainRun run) {
    Thread keeper = ahead("caravan-rpc-serving", bound, listener -> {
      listener.awaitClosed();
      if (run != null) {
        run.awaitOver();
      }
    });
    keeper.setDaemon(false);
    starter.accept(keeper);
    return keeper;
  }

  /** Closes a listener that has admitted no call yet, so there is no provider this could wait for: its port is free when this returns. */
  private static void closeAndWait(Listener listener) {
    listener.close();
    listener.awaitClosed();
  }

  /**
   * Runs the hook, if there is one, and makes the server ready; throws the {@linkplain #startUpFailed
   * failed start-up}, an exception that is not a {@code RuntimeException} wrapped.
   */
  private static void becomeReady(Handle handle, BeforeReady hook, ServerHold hold) {
    try {
      if (hook != null) {
        hook.beforeReady(handle);
      }
      handle.listener.serve();
    } catch (Throwable failure) {
      if (!startUpFailed(handle, hold, failure)) {
        return;
      }
      if (failure instanceof RuntimeException || failure instanceof Error) {
        throw unchecked(failure);
      }
      // The cause says what it is; asking it here would be asking on the path of the start.
      throw new IllegalStateException("caravan-rpc: the before-ready hook failed", failure);
    } finally {
      if (hold != null) {
        hold.startUpOver();
      }
    }
  }

  /**
   * The server is bound and could not be made ready. That is a failed start-up, unless a stop began
   * first or the server beside {@code main} was already ended from code: the server is closed and, when
   * this returns, its port is free and its hold given back. Otherwise the failure is logged and changes
   * nothing.
   *
   * @return whether it is a failed start-up, which the caller reports
   */
  private static boolean startUpFailed(Handle handle, ServerHold hold, Throwable failure) {
    if (hold != null && !hold.abandon()) {
      Failures.log("the before-ready hook failed after its server had begun to stop", failure);
      return false;
    }
    closeAndWait(handle.listener);
    return true;
  }

  /** The public handle over the listener: an end asked for here runs {@code ending} first. */
  private static final class Handle implements ServingHandle {
    private final Listener listener;
    private final Runnable ending;

    Handle(Listener listener, Runnable ending) {
      this.listener = listener;
      this.ending = ending;
    }

    @Override
    public String address() {
      InetSocketAddress bound = listener.address();
      String host = bound.getAddress().getHostAddress();
      return (bound.getAddress() instanceof Inet6Address ? "[" + host + "]" : host) + ":" + bound.getPort();
    }

    @Override
    public int port() {
      return listener.address().getPort();
    }

    @Override
    public boolean ready() {
      return listener.ready();
    }

    @Override
    public boolean draining() {
      return listener.draining();
    }

    @Override
    public CompletableFuture<Void> drain() {
      ending.run();
      return listener.drain();
    }

    @Override
    public CompletableFuture<Void> closed() {
      return listener.closed();
    }

    @Override
    public void close() {
      ending.run();
      listener.close();
    }
  }

  // ----- the mount -----

  /** {@link Caravan#mount(Wagon[])}. */
  Mounted mount(List<Wagon<?, ?, ?>> wagons) {
    List<String> names = new ArrayList<>();
    for (Wagon<?, ?, ?> wagon : wagons) {
      rpc.know(wagon);
      names.add(wagon.name());
    }
    Prepared prepared = prepare(null, new Resolver.MountArguments(names));
    List<String> served = prepared.served();
    return new Mounted(Mount.open(prepared.options(), MountLimits.defaults(), () -> rpc.own(served)));
  }
}
