package caravan.rpc;

import static caravan.rpc.LifecycleMain.await;
import static caravan.rpc.LifecycleMain.emit;

import fixtures.conformance.Conformance;
import java.lang.reflect.Method;
import java.lang.reflect.Proxy;
import java.util.concurrent.CompletableFuture;

/**
 * The process {@link StopFromCodeProcessTest} starts: an application under a role that ends the
 * role's server itself, by {@code close} or {@code drain}, and waits for its end. It writes one line
 * per event.
 *
 * <pre>
 * main HOW THEN   main ends the server once it is ready, then: wait (until interrupted, then returns),
 *                 asks (the same, asked to be waited for, and returns on main-return), return, throw
 * daemon HOW THEN, virtual HOW THEN
 *                 the case main, with run on a daemon or a virtual thread and nothing else to keep the
 *                 JVM; main waits for go-on once the server has ended
 * hook HOW THEN   the before-ready hook ends the server and throws; main, if the role has one, waits
 *                 until the hook's thread has gone, then: return, throw
 * </pre>
 */
public final class StopFromCodeMain {
  private static final CompletableFuture<ServingHandle> SERVER = new CompletableFuture<>();

  private StopFromCodeMain() {}

  private static void end(ServingHandle server, String how) {
    if (how.equals("close")) {
      server.close();
      server.closed().join();
    } else {
      server.drain().join();
    }
  }

  private static ServingHandle ready() throws Exception {
    ServingHandle server = SERVER.get();
    while (!server.ready()) {
      Thread.sleep(1);
    }
    return server;
  }

  /** Whether {@code TERM} has the SDK's handler now: read by installing it again over itself. */
  static boolean sdkHandlesTerm() throws Exception {
    Class<?> signalClass = Class.forName("sun.misc.Signal");
    Class<?> handlerClass = Class.forName("sun.misc.SignalHandler");
    Method handle = signalClass.getMethod("handle", signalClass, handlerClass);
    Object term = signalClass.getConstructor(String.class).newInstance("TERM");
    Object now = handle.invoke(null, term, Proxy.newProxyInstance(StopFromCodeMain.class.getClassLoader(), new Class<?>[] {handlerClass}, (p, m, a) -> null));
    handle.invoke(null, term, now);
    return now.toString().startsWith("caravan-rpc stop handler");
  }

  /** Ends the server, then ends as {@code then} says. */
  private static Object endsItsServer(MainContext context, String how, String then) throws Exception {
    context.onStop(() -> emit("callback stopping=" + context.stopping()));
    if (then.equals("asks")) {
      context.waitForMain();
    }
    end(ready(), how);
    if (Thread.currentThread().isDaemon()) {
      emit("server-ended");
      await("go-on");
    }
    if (then.equals("throw")) {
      throw new IllegalStateException("clean-up failed");
    }
    if (then.equals("return")) {
      return null;
    }
    emit("server-ended stopping=" + context.stopping() + " sdk-handles-term=" + sdkHandlesTerm());
    try {
      await("never");
    } catch (InterruptedException e) {
      emit("interrupted stopping=" + context.stopping());
      if (then.equals("asks")) {
        await("main-return");
        emit("main-finished");
      }
    }
    return null;
  }

  /** Goes on after the hook has failed, then ends as {@code then} says. */
  private static Object outlivesItsServer(MainContext context, String then) throws Exception {
    emit("main-entered");
    for (Thread each : Thread.getAllStackTraces().keySet()) {
      if (each.getName().equals("caravan-rpc-before-ready")) {
        each.join();
      }
    }
    emit("main-goes-on stopping=" + context.stopping());
    if (then.equals("throw")) {
      throw new IllegalStateException("clean-up failed");
    }
    return null;
  }

  public static void main(String[] argv) throws Exception {
    LifecycleMain.readControls();
    String how = argv[1];
    String then = argv[2];
    Caravan rpc = Caravan.create();
    rpc.provide(Conformance.WAGON, new ConformanceProvider(null));
    if (!argv[0].equals("hook")) {
      Runnable application = () -> {
        try {
          rpc.run(context -> endsItsServer(context, how, then), RunOptions.defaults().withBeforeReady(SERVER::complete));
        } catch (Exception e) {
          throw new IllegalStateException(e);
        }
      };
      switch (argv[0]) {
        case "daemon":
          Thread daemon = new Thread(application, "application");
          daemon.setDaemon(true);
          daemon.start();
          break;
        case "virtual":
          Thread.class.getMethod("startVirtualThread", Runnable.class).invoke(null, application);
          break;
        default:
          application.run();
      }
      SERVER.join(); // a daemon has bound its server, which keeps the JVM from here on
    } else {
      rpc.run(context -> outlivesItsServer(context, then), RunOptions.defaults().withBeforeReady(server -> {
        end(server, how);
        throw new IllegalStateException("the hook failed");
      }));
    }
  }
}
