package caravan.rpc.internal.process;

import java.util.LinkedHashSet;
import java.util.List;
import java.util.Objects;
import java.util.Set;
import java.util.concurrent.CompletableFuture;
import java.util.function.Consumer;
import java.util.function.Supplier;
import java.util.stream.Collectors;

/**
 * How a process that serves standalone stops ({@code wire/startup-v2.md} §9.1, §9.2): the one owner
 * of the stop signals in this JVM while a standalone server ({@link ServerHold}) or a run of {@code
 * main} beside one ({@link MainRun}) holds them. What belongs to one run is that run's; what belongs
 * to one listener is its server's.
 *
 * <p><b>One decision.</b> This object's lock decides which comes first: a <b>stop</b> (a delivered
 * signal, {@code main} ending, the end from code of a server that is all its process does) or a
 * server's <b>failed start-up</b>. Deciding a stop reserves the exit status, and everything after it
 * is the {@link StopSequence}'s, on a thread of its own; whatever comes later changes nothing, except
 * that a {@code main} that is waited for and fails makes the status {@code 1}. A server whose start-up
 * failed first is out of every later stop, and so is the {@code main} beside it. Once a stop is decided
 * no server joins any more. No code of the application, no method of its exceptions included, and no
 * drain runs under the lock.
 *
 * <p><b>Signals.</b> The <b>second</b> delivered stop signal, at any time, the application's shutdown
 * hooks running included, halts at once with {@code 128 + n}, {@code n} being its number. Signals are
 * counted apart from the stop: one that comes during a stop {@code main}'s end began is the first.
 *
 * <p><b>The stop's thread.</b> It is there, waiting, from before the first server binds until nothing holds
 * the signals any more or the process ends, and it is no daemon. So a stop that is decided always begins,
 * also when no thread can be started by then, and the JVM does not end by itself between the end of
 * the last other thread and the stop.
 *
 * <p><b>Handlers.</b> The SDK registers no shutdown hook. The handlers are installed for the first
 * holder, before its listener binds and before any thread is started for it, and put back when
 * nothing holds them any more and no stop has begun. A signal already on its way to a handler then is
 * raised again, for the handler put back.
 */
public final class ProcessStop {
  /** How the process ends: another in tests. */
  interface End {
    /** Ends the process with its shutdown hooks run. */
    void exit(int status);

    /** Ends the process at once. */
    void halt(int status);
  }

  private static final End JVM = new End() {
    @Override
    public void exit(int status) {
      System.exit(status);
    }

    @Override
    public void halt(int status) {
      Runtime.getRuntime().halt(status);
    }
  };

  /** No start-up to wait for. */
  private static final CompletableFuture<Void> OVER = CompletableFuture.completedFuture(null);

  /** Guarded by the class. */
  private static ProcessStop current;

  private final End end;
  // Guarded by this.
  private StopSignals signals;
  private final Set<ServerHold> servers = new LinkedHashSet<>();
  private final Set<MainRun> runs = new LinkedHashSet<>();
  /** Nothing holds the signals any more, with no stop begun: the handlers go back, and a signal is no longer this object's. */
  private boolean retired;
  private int delivered;
  /** What the stop's thread waits for: the stop that is decided, or null when there will be none. */
  private final CompletableFuture<StopSequence> next = new CompletableFuture<>();
  /** The stop, once one is decided; {@link #servers} and {@link #runs} lose none from then on. */
  private StopSequence stop;

  ProcessStop(End end) {
    this.end = end;
  }

  /**
   * Holds the stop signals for one more standalone server: installs the handlers when nothing holds
   * them yet.
   *
   * @throws StopSignals.Unavailable when the handlers cannot be installed; nothing is installed then
   * @throws OutOfMemoryError when no thread can be started for a stop; nothing stays installed then, nor when anything else fails here
   * @throws IllegalStateException when the process is stopping
   */
  public static ServerHold hold() throws StopSignals.Unavailable {
    return hold(Thread::start);
  }

  /** {@link #hold()}, with {@code starter} to start the stop's thread: another in tests, which make it fail. */
  static ServerHold hold(Consumer<Thread> starter) throws StopSignals.Unavailable {
    ProcessStop made;
    ServerHold hold;
    synchronized (ProcessStop.class) {
      if (current != null) {
        ServerHold joined = current.join();
        if (joined != null) {
          return joined;
        }
        current.putBack();
      }
      made = new ProcessStop(JVM);
      hold = made.join();
      synchronized (made) {
        // Under the lock, so that a signal delivered at once finds this object whole.
        made.signals = StopSignals.install(made::signal);
      }
      current = made;
      if (made.standBy(starter)) {
        return hold;
      }
    }
    // This thread is as good for the stop; without the class's lock, which the application's shutdown hooks may ask for.
    made.awaitStop();
    return hold;
  }

  /**
   * Makes the thread a stop will run on and starts it, by {@code starter}. Whatever fails in that, making the
   * thread included, nothing is held any more and the failure is thrown, unless a signal came first.
   *
   * @return whether the thread is there; when not, a stop has been decided and the caller is to {@linkplain
   *     #awaitStop() run} it
   */
  boolean standBy(Consumer<Thread> starter) {
    try {
      // It inherits no thread-local values, whose making would be code of the application's; the stop callbacks have the class loader of whoever began to serve.
      Thread thread = new Thread(null, this::awaitStop, "caravan-rpc-stop", 0, false);
      thread.setContextClassLoader(Thread.currentThread().getContextClassLoader());
      thread.setDaemon(false);
      starter.accept(thread);
      return true;
    } catch (Throwable noThread) {
      // Any: the caller's own thread class has a say here, and can throw what it does not declare.
      synchronized (this) {
        if (stop != null) {
          return false;
        }
        servers.clear();
        retired = true;
      }
      putBack();
      throw noThread;
    }
  }

  /** Runs the stop once it is decided, on this thread; returns at once when there will be none. */
  void awaitStop() {
    StopSequence begun = next.join();
    if (begun != null) {
      begun.run();
    }
  }

  private synchronized boolean stopping() {
    return stop != null;
  }

  /**
   * For what would end the process, or serve in it, on its own account: once a stop is decided that alone
   * ends the process.
   *
   * @throws IllegalStateException when the process is stopping
   */
  public static synchronized void requireRunning() {
    if (current != null && current.stopping()) {
      throw isStopping();
    }
  }

  private static IllegalStateException isStopping() {
    return new IllegalStateException("caravan-rpc: the process is stopping, and starts no server any more");
  }

  /**
   * One more server, or null when this is retired. The stop's decision is under the same lock: a server
   * is here before it, and drained by it, or refused after it.
   *
   * @throws IllegalStateException when a stop has been decided
   */
  synchronized ServerHold join() {
    if (retired) {
      return null;
    }
    if (stop != null) {
      throw isStopping();
    }
    ServerHold hold = new ServerHold(this);
    servers.add(hold);
    return hold;
  }

  /** {@link ServerHold#besideMain}. */
  synchronized MainRun besideMain(ServerHold server) {
    MainRun run = new MainRun(this);
    server.run = run;
    runs.add(run);
    if (stop != null) {
      run.stopDecided(stop);
    }
    return run;
  }

  // ----- the decision -----

  /** A stop signal was delivered. */
  void signal(String name, int number) {
    StopSequence begun = null;
    boolean second = false;
    boolean late;
    synchronized (this) {
      late = retired;
      if (!late) {
        delivered++;
        second = delivered > 1;
        if (stop == null) {
          begun = decide(0, OVER);
        }
      }
    }
    if (second) {
      end.halt(128 + number);
    } else if (late) {
      putBack();
      signals().raise(name);
    } else {
      begin(begun);
    }
  }

  /** {@link MainRun#ended}. */
  boolean mainEnded(MainRun run, Throwable thrown) {
    run.leave();
    StopSequence begun = null;
    boolean ending;
    synchronized (this) {
      ending = runs.contains(run);
      if (ending && stop == null) {
        // That main threw is all that counts here: what it threw is the application's, and may take its time to say more.
        begun = decide(thrown == null ? 0 : 1, OVER);
      }
    }
    try {
      if (ending && begun == null && thrown != null) {
        run.examined(thrown);
      } else {
        // A main that decided the stop by throwing has failed, whatever it threw; that is queued before the stop can end the process.
        run.settled(ending ? thrown : null);
      }
    } finally {
      // A stop that was decided begins, whatever became of the record: main may have ended because there was no memory.
      begin(begun);
    }
    return ending;
  }

  /** {@link ServerHold#endProcess}. */
  void endProcess(ServerHold server) {
    StopSequence begun = null;
    synchronized (this) {
      if (servers.contains(server) && stop == null) {
        // The end may come from the server's own hook, which can still fail: that is logged first.
        begun = decide(0, server.startUp);
      }
    }
    begin(begun);
  }

  /** {@link ServerHold#end}. */
  synchronized void end(ServerHold server) {
    if (servers.contains(server)) {
      server.endAsked = true;
    }
  }

  /** {@link ServerHold#abandon}. */
  synchronized boolean abandon(ServerHold server) {
    boolean stopped = stop != null && (servers.contains(server) || runs.contains(server.run));
    if (stopped || server.endAsked) {
      return false;
    }
    if (server.run != null) {
      server.run.abandoned();
      runs.remove(server.run);
    }
    giveUp(server);
    return true;
  }

  /**
   * Decides the stop, which has not been decided: under the lock.
   *
   * @param startUp the start-up that may still have a failure to log before the exit
   */
  private StopSequence decide(int status, CompletableFuture<Void> startUp) {
    List<Supplier<CompletableFuture<Void>>> drains = servers.stream().map(server -> server.drain).filter(Objects::nonNull).collect(Collectors.toList());
    stop = new StopSequence(new StopSequence.Plan(status, drains, List.copyOf(runs), startUp), end::exit);
    runs.forEach(run -> run.stopDecided(stop));
    return stop;
  }

  /** Hands {@code begun} to the stop's thread, when this caller decided the stop: with no lock held. */
  private void begin(StopSequence begun) {
    if (begun != null) {
      next.complete(begun);
    }
  }

  // ----- the servers -----

  /** {@link ServerHold#serving}. */
  void serving(ServerHold server, Supplier<CompletableFuture<Void>> drain) {
    Objects.requireNonNull(drain, "drain");
    synchronized (this) {
      if (stop == null) {
        server.drain = drain;
        return;
      }
    }
    drain.get();
  }

  /** {@link ServerHold#release}. */
  void release(ServerHold server) {
    synchronized (this) {
      if (stop != null) {
        return;
      }
      giveUp(server);
      if (!retired) {
        return;
      }
    }
    putBack();
  }

  /** Under the lock. */
  private void giveUp(ServerHold server) {
    servers.remove(server);
    retired = stop == null && servers.isEmpty() && runs.isEmpty();
  }

  /** Puts back the handlers that were there before; when this returns they are back, whoever did it. */
  private void putBack() {
    synchronized (ProcessStop.class) {
      signals().restore();
      next.complete(null);
      if (current == this) {
        current = null;
      }
    }
  }

  private synchronized StopSignals signals() {
    return signals;
  }
}
