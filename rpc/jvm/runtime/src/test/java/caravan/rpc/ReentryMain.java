package caravan.rpc;

import static caravan.rpc.LifecycleMain.emit;

import fixtures.conformance.Conformance;
import java.io.IOException;
import java.net.InetSocketAddress;
import java.net.ServerSocket;
import java.util.List;
import java.util.Map;
import java.util.concurrent.Callable;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CountDownLatch;

/**
 * The process {@link ReentryProcessTest} starts: an application that begins a second run, or a server,
 * from inside a run that serves or while the process stops. It writes one line per event. {@code PORT}
 * is the run's own; every start inside takes a free port of its own.
 *
 * <pre>
 * main PORT          main begins the runs inside, then: return, throw or wait, as it is told on standard input
 * main-hook PORT     the before-ready hook does, beside a main that then ends the same way
 * serve-hook PORT    the before-ready hook under serve: does
 * stopping PORT      stop callbacks, a callback registered after the stop began and a shutdown hook begin
 *                    runs and servers
 * settings PORT      main begins a run whose settings are refused, and a stop callback and a shutdown hook start a
 *                    server whose settings are
 * </pre>
 */
public final class ReentryMain {
  private static final List<String> ROLES = List.of("serve:", "main+serve:");

  private ReentryMain() {}

  private static Caravan runtime(Map<String, String> settings) {
    Caravan rpc = Caravan.create(settings);
    rpc.provide(Conformance.WAGON, new ConformanceProvider(null));
    return rpc;
  }

  private static Caravan role(String role, int port) {
    return runtime(ChildServer.serving(role, port));
  }

  private static boolean free(int port) {
    try (ServerSocket socket = new ServerSocket()) {
      socket.bind(new InetSocketAddress(port));
      return true;
    } catch (IOException e) {
      return false;
    }
  }

  /** Begins a run under each role that serves, and what stays allowed: a run with no role, a server in code and a mount. */
  private static void inside() throws Exception {
    for (String role : ROLES) {
      int port = ChildServer.freePort();
      try {
        role(role, port).run(context -> {
          emit("inner main ran");
          return null;
        });
        emit(role + " returned");
      } catch (IllegalStateException refused) {
        emit(role + " refused port-free=" + free(port) + " " + refused.getMessage());
      }
    }
    emit("no role " + runtime(Map.of("CARAVAN_RPC_AUTH", "none")).run(context -> "returned"));
    ServingHandle inCode = runtime(Map.of("CARAVAN_RPC_TOKEN_CONFORMANCE", ChildServer.TOKEN))
        .serve(ServeOptions.defaults().withWagons(Conformance.WAGON).withHost("127.0.0.1").withPort(0));
    emit("in code " + ChildServer.health(inCode.port()));
    runtime(Map.of("CARAVAN_RPC_AUTH", "none")).mount(Conformance.WAGON).close();
    emit("mounted");
  }

  /** What {@code main} does after that: it waits to be told how to end, and has a clean-up. */
  private static Object goesOn(MainContext context) throws Exception {
    context.waitForMain();
    try {
      emit("main goes on");
      if (LifecycleMain.first("return", "throw").equals("throw")) {
        throw new IllegalStateException("main failed as it was told");
      }
      return null;
    } finally {
      emit("cleaned up stopping=" + context.stopping());
    }
  }

  private static void stopping(int port) throws Exception {
    Runtime.getRuntime().addShutdownHook(new Thread(() -> {
      try {
        start("serve");
      } catch (Exception | Error refused) {
        emit("shutdown hook threw " + refused.getMessage());
      }
    }));
    CountDownLatch called = new CountDownLatch(1);
    role("main+serve:", port).run(context -> {
      context.waitForMain();
      for (String way : List.of("serve:", "main+serve:", "serve")) {
        context.onStop(() -> start(way));
      }
      context.onStop(() -> {
        emit("last callback");
        called.countDown();
      });
      emit("main goes on");
      try {
        new CountDownLatch(1).await();
      } catch (InterruptedException e) {
        called.await();
        for (String way : List.of("serve:", "main+serve:", "serve")) {
          context.onStop(() -> start(way));
        }
        emit("late callbacks over");
      }
      return null;
    });
  }

  /** Does {@code start}, whose settings are refused: that would end the process with 2. */
  private static void refused(String where, Callable<?> start) {
    try {
      start.call();
      emit(where + " started");
    } catch (Exception refused) {
      emit(where + " threw " + refused.getMessage());
    }
  }

  private static void settings(int port) throws Exception {
    // Its interface has no token.
    Callable<?> serve = () -> runtime(Map.of()).serve(ServeOptions.defaults().withWagons(Conformance.WAGON).withPort(0));
    Runtime.getRuntime().addShutdownHook(new Thread(() -> refused("shutdown hook", serve)));
    role("main+serve:", port).run(context -> {
      context.waitForMain();
      context.onStop(() -> refused("callback", serve));
      refused("main", () -> runtime(Map.of("CARAVAN_RPC_ROLE", "main+serve:Conformance", "CARAVAN_RPC_PEERS", "no table")).run(inner -> null));
      return goesOn(context);
    });
  }

  /** Starts a server in one of the ways that take the stop signals, with nothing caught. */
  private static void start(String way) {
    try {
      int port = ChildServer.freePort();
      if (way.equals("serve")) {
        role("serve:", port).serve();
      } else {
        role(way, port).run(context -> null);
      }
      emit(way + " started");
    } catch (RuntimeException refused) {
      throw refused;
    } catch (Exception e) {
      throw new AssertionError(e);
    }
  }

  public static void main(String[] argv) throws Exception {
    LifecycleMain.readControls();
    int port = Integer.parseInt(argv[1]);
    switch (argv[0]) {
      case "main":
        role("main+serve:", port).run(context -> {
          inside();
          return goesOn(context);
        });
        return;
      case "main-hook": {
        CompletableFuture<Void> tried = new CompletableFuture<>();
        role("main+serve:", port).run(context -> {
          tried.join();
          return goesOn(context);
        }, RunOptions.defaults().withBeforeReady(server -> {
          inside();
          tried.complete(null);
        }));
        return;
      }
      case "serve-hook":
        role("serve:", port).run(context -> null, RunOptions.defaults().withBeforeReady(server -> {
          inside();
          emit("hook goes on");
        }));
        return;
      case "settings":
        settings(port);
        return;
      case "stopping":
        stopping(port);
        return;
      default:
        throw new IllegalArgumentException(argv[0]);
    }
  }
}
