package caravan.rpc.internal.process;

import caravan.rpc.Caravan;
import caravan.rpc.ServeOptions;
import caravan.rpc.ServingHandle;
import fixtures.sequence.billing.Billing;
import java.io.IOException;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.Callable;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CountDownLatch;

/**
 * The process {@code LifecycleProcessTest} starts for what becomes of the stop signals when the thread
 * a stop runs on cannot be made. It writes one line per event.
 *
 * <pre>
 * unchecked PORT   a thread of the application's, whose class loader getter throws, starts a server in every way there
 *                  is and each fails; then an ordinary thread serves on PORT, and a stop signal is to end the process
 * checked PORT     the same with a checked exception, undeclared, as a class written in Kotlin or Scala can throw it
 * signal-first     a stop signal comes before the thread fails to start, and a shutdown hook of the application's
 *                  starts a server
 * </pre>
 */
public final class StandbyMain {
  private static final long FAILS_WITHIN_MS = 20_000;

  private StandbyMain() {}

  private static synchronized void emit(String line) {
    System.out.println(line);
    System.out.flush();
  }

  private static Caravan runtime(String... settings) {
    Map<String, String> all = new LinkedHashMap<>(Map.of("CARAVAN_RPC_AUTH", "none"));
    for (int i = 0; i < settings.length; i += 2) {
      all.put(settings[i], settings[i + 1]);
    }
    Caravan rpc = Caravan.create(all);
    rpc.provide(Billing.WAGON, (ctx, args) -> CompletableFuture.completedFuture("ran"));
    return rpc;
  }

  private static ServingHandle serve(int port) {
    return runtime().serve(ServeOptions.defaults().withWagons(Billing.WAGON).withHost("127.0.0.1").withPort(port));
  }

  /** A thread of the application's that keeps its class loader to itself. */
  private static final class Restricted extends Thread {
    private final Throwable refusal;

    Restricted(Throwable refusal, Runnable work) {
      super(work, "restricted");
      this.refusal = refusal;
      setDaemon(true);
    }

    @Override
    public ClassLoader getContextClassLoader() {
      throw Restricted.<RuntimeException>undeclared(refusal);
    }

    @SuppressWarnings("unchecked")
    private static <E extends Throwable> E undeclared(Throwable thrown) throws E {
      throw (E) thrown;
    }
  }

  /** Does {@code start} on such a thread, and says how it ended and what is left of it. */
  private static void fails(String way, Throwable refusal, Object term, Object intr, Callable<?> start) throws Exception {
    CompletableFuture<String> ended = new CompletableFuture<>();
    Thread thread = new Restricted(refusal, () -> {
      try {
        start.call();
        ended.complete("returned");
      } catch (Throwable thrown) {
        ended.complete(thrown == refusal ? "threw it" : "threw " + thrown);
      }
    });
    thread.start();
    thread.join(FAILS_WITHIN_MS);
    boolean back = RestoreMain.current("TERM") == term && RestoreMain.current("INT") == intr;
    emit(way + ": " + ended.getNow("still running") + ", the application's handlers are back: " + back + ", stop threads: " + standing());
  }

  private static long standing() {
    return Thread.getAllStackTraces().keySet().stream().filter(thread -> thread.getName().equals("caravan-rpc-stop")).count();
  }

  private static void restricted(Throwable refusal, int port) throws Exception {
    Object term = RestoreMain.install("TERM", "application TERM", new CountDownLatch(1));
    Object intr = RestoreMain.install("INT", "application INT", new CountDownLatch(1));
    fails("serve", refusal, term, intr, () -> serve(port));
    for (List<String> role : List.of(List.of("serve:", "PORT", Integer.toString(port)), List.of("main+serve:", "CARAVAN_RPC_BIND_ADDR", "127.0.0.1:" + port))) {
      Caravan rpc = runtime("CARAVAN_RPC_ROLE", role.get(0) + "Billing", role.get(1), role.get(2));
      fails(role.get(0), refusal, term, intr, () -> rpc.run(context -> null));
    }
    serve(port);
    emit("serving, stop threads: " + standing());
  }

  private static void signalFirst() throws Exception {
    Runtime.getRuntime().addShutdownHook(new Thread(() -> {
      try {
        serve(0);
        emit("shutdown hook serves");
      } catch (IllegalStateException refused) {
        emit("shutdown hook threw " + refused.getMessage());
      }
    }));
    ProcessStop.hold(thread -> {
      try {
        RestoreMain.deliver("TERM");
      } catch (Exception e) {
        throw new AssertionError(e);
      }
      emit("signalled");
      throw new InternalError("no thread");
    });
    emit("held");
  }

  public static void main(String[] argv) throws Exception {
    switch (argv[0]) {
      case "unchecked":
        restricted(new SecurityException("the class loader is the application's"), Integer.parseInt(argv[1]));
        return;
      case "checked":
        restricted(new IOException("the class loader is the application's"), Integer.parseInt(argv[1]));
        return;
      case "signal-first":
        signalFirst();
        return;
      default:
        throw new IllegalArgumentException(argv[0]);
    }
  }
}
