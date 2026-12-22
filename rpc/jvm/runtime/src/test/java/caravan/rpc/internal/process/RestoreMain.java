package caravan.rpc.internal.process;

import caravan.rpc.Caravan;
import caravan.rpc.ServeOptions;
import caravan.rpc.ServingHandle;
import fixtures.sequence.billing.Billing;
import java.lang.reflect.Method;
import java.lang.reflect.Proxy;
import java.net.InetSocketAddress;
import java.net.ServerSocket;
import java.util.AbstractList;
import java.util.Map;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;

/**
 * Started in a JVM of its own, since it changes the stop signals' handlers: the application's own
 * handlers for {@code TERM} and {@code INT} are put back after a failed set-up and after serving in
 * code is closed, a signal delivered while they are put back is handed on to them, and nothing is
 * installed when the signals are left to the application. Prints
 * {@code PASS …} or {@code FAIL …} per check, then {@code DONE failed=N}.
 */
public final class RestoreMain {
  /** How often a case that several threads take part in is repeated. */
  private static final int TIMES = 200;
  private static int failed;
  private static final Class<?> signalClass = named("sun.misc.Signal");
  private static final Method handle = method(signalClass, "handle", signalClass, named("sun.misc.SignalHandler"));
  /** The application has handled TERM. */
  private static final CountDownLatch termSeen = new CountDownLatch(1);

  private static Class<?> named(String name) {
    try {
      return Class.forName(name);
    } catch (ClassNotFoundException e) {
      throw new LinkageError(name, e);
    }
  }

  private static Method method(Class<?> of, String name, Class<?>... parameters) {
    try {
      return of.getMethod(name, parameters);
    } catch (NoSuchMethodException e) {
      throw new LinkageError(name, e);
    }
  }

  private static void check(boolean ok, String what) {
    if (!ok) {
      failed++;
    }
    System.out.println((ok ? "PASS " : "FAIL ") + what);
  }

  /** The handler installed now for {@code name}: read by installing it again over itself. */
  static Object current(String name) throws Exception {
    Object signal = signalClass.getConstructor(String.class).newInstance(name);
    Object probe = Proxy.newProxyInstance(RestoreMain.class.getClassLoader(), new Class<?>[] {Class.forName("sun.misc.SignalHandler")}, (p, m, a) -> null);
    Object now = handle.invoke(null, signal, probe);
    handle.invoke(null, signal, now);
    return now;
  }

  static Object install(String name, String label, CountDownLatch seen) throws Exception {
    Object signal = signalClass.getConstructor(String.class).newInstance(name);
    Object own = Proxy.newProxyInstance(RestoreMain.class.getClassLoader(), new Class<?>[] {Class.forName("sun.misc.SignalHandler")}, (p, m, a) -> {
      if (m.getName().equals("toString")) {
        return label;
      }
      if (m.getName().equals("hashCode")) {
        return System.identityHashCode(p);
      }
      if (m.getName().equals("equals")) {
        return p == a[0];
      }
      if (m.getName().equals("handle")) {
        seen.countDown();
      }
      return null;
    });
    handle.invoke(null, signal, own);
    return own;
  }

  /** Hands the signal {@code name} to its handler of now, on this thread, as the JVM does on one of its own. */
  static void deliver(String name) throws Exception {
    deliver(current(name), name);
  }

  private static void deliver(Object handler, String name) throws Exception {
    method(named("sun.misc.SignalHandler"), "handle", signalClass).invoke(handler, signalClass.getConstructor(String.class).newInstance(name));
  }

  private static Caravan runtime() {
    Caravan rpc = Caravan.create(Map.of("CARAVAN_RPC_AUTH", "none"));
    rpc.provide(Billing.WAGON, (ctx, args) -> CompletableFuture.completedFuture("ran"));
    return rpc;
  }

  public static void main(String[] argv) throws Exception {
    Object term = install("TERM", "application TERM", termSeen);
    Object intr = install("INT", "application INT", new CountDownLatch(1));

    // A set-up that fails after the handlers were installed: the address is taken.
    try (ServerSocket taken = new ServerSocket()) {
      taken.bind(new InetSocketAddress("0.0.0.0", 0));
      String seen;
      try {
        runtime().serve(ServeOptions.defaults().withWagons(Billing.WAGON).withPort(taken.getLocalPort())).close();
        seen = "served";
      } catch (java.io.UncheckedIOException e) {
        seen = "bind failed";
      }
      check(seen.equals("bind failed"), "the taken address fails the set-up: " + seen);
    }
    check(current("TERM") == term, "after the failed set-up TERM has the application's handler: " + current("TERM"));
    check(current("INT") == intr, "after the failed set-up INT has the application's handler: " + current("INT"));

    // Serving in code owns the signals while it serves, and gives them back when closed.
    ServingHandle served = runtime().serve(ServeOptions.defaults().withWagons(Billing.WAGON).withPort(0));
    check(current("TERM") != term && current("TERM").toString().startsWith("caravan-rpc stop handler"), "while serving TERM has the SDK's handler: " + current("TERM"));
    served.close();
    served.closed().get(10, TimeUnit.SECONDS);
    check(current("TERM") == term, "after close TERM has the application's handler: " + current("TERM"));
    check(current("INT") == intr, "after close INT has the application's handler: " + current("INT"));

    // At once, every time: what the application does to the handlers next stays.
    int early = 0;
    for (int i = 0; i < TIMES; i++) {
      ServingHandle one = runtime().serve(ServeOptions.defaults().withWagons(Billing.WAGON).withPort(0));
      if (i % 2 == 0) {
        one.close();
        one.closed().join();
      } else {
        one.drain().join();
      }
      early += current("TERM") == term && current("INT") == intr ? 0 : 1;
    }
    check(early == 0, "the application's handlers are back when closed() and drain() are done: not yet " + early + " of " + TIMES + " times");
    early = 0;
    for (int i = 0; i < TIMES; i++) {
      try {
        runtime().serve(ServeOptions.defaults().withWagons(Billing.WAGON).withPort(0).withBeforeReady(server -> {
          throw new IllegalStateException("not up yet");
        }));
      } catch (IllegalStateException expected) {
        early += current("TERM") == term && current("INT") == intr ? 0 : 1;
      }
    }
    check(early == 0, "the application's handlers are back when a failed start is thrown: not yet " + early + " of " + TIMES + " times");
    ServingHandle last = runtime().serve(ServeOptions.defaults().withWagons(Billing.WAGON).withPort(0));
    last.close();
    last.closed().join();
    CountDownLatch own = new CountDownLatch(1);
    Object after = install("INT", "installed after closed()", own);
    signalClass.getMethod("raise", signalClass).invoke(null, signalClass.getConstructor(String.class).newInstance("INT"));
    check(own.await(10, TimeUnit.SECONDS) && current("INT") == after, "a handler installed after closed() stays and has the signal: " + current("INT"));
    intr = after;

    // A signal on its way to the SDK's handler when the handlers are put back: the handler put back has it.
    var hold = ProcessStop.hold();
    Object sdk = current("TERM");
    hold.release();
    check(current("TERM") == term, "after the last hold is given back TERM has the application's handler: " + current("TERM"));
    deliver(sdk, "TERM");
    check(termSeen.await(10, TimeUnit.SECONDS), "a signal delivered late is raised again for the application's handler");

    // No thread can be started for a stop: nothing stays held, and the next one that can holds them again.
    String without;
    try {
      ProcessStop.hold(thread -> {
        throw new InternalError("no thread");
      });
      without = "held";
    } catch (InternalError e) {
      without = e.getMessage();
    }
    check(without.equals("no thread") && current("TERM") == term && current("INT") == intr, "without a thread for the stop nothing is held: " + without);
    var next = ProcessStop.hold();
    check(current("TERM") != term, "the next hold has the signals: " + current("TERM"));
    next.release();
    check(current("TERM") == term, "and gives them back: " + current("TERM"));

    // Signals left to the application: nothing is installed.
    ServingHandle hosted = runtime().serve(ServeOptions.defaults().withWagons(Billing.WAGON).withPort(0).withHostManagedSignals());
    check(current("TERM") == term && current("INT") == intr, "serving with the signals left to the application installs nothing: " + current("TERM"));
    hosted.close();

    // A handler that cannot be installed part way: the one installed already is put back.
    String seen;
    try {
      StopSignals.install((name, number) -> {}, java.util.List.of("TERM", "NO-SUCH-SIGNAL")).restore();
      seen = "installed";
    } catch (StopSignals.Unavailable e) {
      seen = "unavailable";
    }
    check(seen.equals("unavailable"), "the second signal cannot be installed: " + seen);
    check(current("TERM") == term, "after the partial set-up TERM has the application's handler: " + current("TERM"));

    // The same when it is not an exception that comes between the two, but an error of the JVM.
    try {
      StopSignals.install((name, number) -> {}, new AbstractList<>() {
        @Override
        public String get(int index) {
          if (index > 0) {
            throw new OutOfMemoryError("between the two");
          }
          return "TERM";
        }

        @Override
        public int size() {
          return 2;
        }
      }).restore();
      seen = "installed";
    } catch (OutOfMemoryError e) {
      seen = e.getMessage();
    }
    check(seen.equals("between the two") && current("TERM") == term, "after an error part way TERM has the application's handler: " + seen + ", " + current("TERM"));

    System.out.println("DONE failed=" + failed);
    System.out.flush();
    System.exit(failed == 0 ? 0 : 1);
  }
}
