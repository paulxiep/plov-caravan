package caravan.rpc;

import com.sun.net.httpserver.HttpServer;
import fixtures.conformance.Conformance;
import java.io.BufferedReader;
import java.io.InputStreamReader;
import java.net.InetSocketAddress;
import java.nio.charset.StandardCharsets;
import java.util.HashMap;
import java.util.Map;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CompletionStage;
import java.util.concurrent.CountDownLatch;

/**
 * The process the lifecycle's process tests start, under the real launcher ({@code java}, started
 * directly): it speaks the events and controls of {@code conformance/startup-driver.md} (JSON event
 * lines on standard output, one word per line on standard input) over the runtime's own test binding
 * of {@code Conformance}, with the held call {@code async_echo("held")}.
 *
 * <pre>
 * LifecycleMain run [--no-hook] [--hook-sleep] [--raise]   run(main); the role setting decides
 * LifecycleMain serve [--no-hook]                serve() in code, then this main returns
 * LifecycleMain host                             serve() in code with the signals left to the application
 * LifecycleMain mount                            the routes mounted in a JDK HTTP server on port 0
 * </pre>
 *
 * <p>{@code --raise} makes {@code main} raise once it has made its call. {@code --no-hook} leaves out the before-ready hook's wait (for a process started with no
 * standard input). {@code --hook-sleep} adds an application shutdown hook that writes {@code hook}
 * and sleeps 3 s. Beside the protocol's controls, {@code main} takes {@code main-exit1} (the
 * application's own {@code System.exit(1)}) and {@code main-wait} (it asks to be waited for, then
 * waits for {@code main-return}); a {@code main} interrupted by the stop writes {@code
 * main-interrupted} and returns. Under {@code host}, {@code drain} drains through the handle and
 * writes {@code drained}, and {@code exit} ends the process with {@code 7}, the application's own
 * status.
 *
 * <p>For the stop and start-up decisions: {@code --hook-fail} (the hook throws after writing {@code
 * listening}); {@code --catch-exit N} (the application catches what {@code run} throws, writes {@code
 * run-threw} and exits {@code N}); {@code --on-stop-wait} ({@code main} registers a stop callback that
 * works 50 ms and then asks to be waited for; interrupted, {@code main} works 1.5 s and writes {@code
 * main-finished}); {@code --late-wait} (interrupted, {@code main} works 500 ms, then asks to be waited
 * for, too late); {@code --drain-from-code} (the hook drains through its handle 300 ms later); {@code
 * --slow-err} (standard error takes 300 ms per write). {@code async_echo("report")} fails with an
 * undeclared exception, which is reported.
 */
public final class LifecycleMain {
  private static final Map<String, CountDownLatch> CONTROLS = new HashMap<>();
  private static final ThreadLocal<Boolean> IN_MAIN = ThreadLocal.withInitial(() -> false);
  private static volatile boolean ranInMain;
  private static volatile boolean raise;
  private static volatile boolean hookFail;
  private static volatile boolean drainFromCode;
  private static volatile boolean onStopWait;
  private static volatile boolean lateWait;
  private static volatile Integer catchExit;

  private static synchronized CountDownLatch slot(String name) {
    return CONTROLS.computeIfAbsent(name, k -> new CountDownLatch(1));
  }

  static synchronized void emit(String json) {
    System.out.println(json);
    System.out.flush();
  }

  static void await(String control) throws InterruptedException {
    slot(control).await();
  }

  /** Waits for the first of {@code names} to have arrived, and returns it. */
  static String first(String... names) throws InterruptedException {
    while (true) {
      for (String name : names) {
        if (slot(name).getCount() == 0) {
          return name;
        }
      }
      Thread.sleep(5);
    }
  }

  static void readControls() {
    Thread reader = new Thread(() -> {
      try (BufferedReader in = new BufferedReader(new InputStreamReader(System.in, StandardCharsets.UTF_8))) {
        for (String line = in.readLine(); line != null; line = in.readLine()) {
          if (!line.trim().isEmpty()) {
            slot(line.trim()).countDown();
          }
        }
      } catch (java.io.IOException e) {
        // Standard input closed with the case.
      }
    }, "controls");
    reader.setDaemon(true);
    reader.start();
  }

  /** The reference provider, holding {@code async_echo("held")} until {@code release-held}. */
  static final class Held extends ConformanceProvider {
    Held() {
      super(null);
    }

    @Override
    public CompletionStage<String> asyncEcho(CallContext ctx, Conformance.AsyncEchoInput args) {
      if (args.text().equals("report")) {
        // An undeclared failure: answered as a logical error and reported.
        return CompletableFuture.failedFuture(new IllegalStateException("report me"));
      }
      if (!args.text().equals("held")) {
        return super.asyncEcho(ctx, args);
      }
      emit("{\"event\":\"call-entered\",\"method\":\"async_echo\"}");
      return CompletableFuture.supplyAsync(() -> {
        try {
          await("release-held");
        } catch (InterruptedException e) {
          Thread.currentThread().interrupt();
        }
        return "held";
      });
    }

    @Override
    public CompletionStage<byte[]> echoBytes(CallContext ctx, Conformance.EchoBytesInput args) {
      if (IN_MAIN.get()) {
        ranInMain = true;
      }
      return super.echoBytes(ctx, args);
    }
  }

  private static BeforeReady hook(boolean wait) {
    return handle -> {
      emit("{\"event\":\"listening\",\"address\":\"" + handle.address() + "\",\"port\":" + handle.port() + "}");
      if (hookFail) {
        throw new IllegalStateException("the application's start-up failed");
      }
      if (drainFromCode) {
        new Thread(() -> {
          try {
            Thread.sleep(300);
          } catch (InterruptedException e) {
            return;
          }
          emit("{\"event\":\"draining-from-code\"}");
          handle.drain();
        }).start();
      }
      if (wait) {
        await("release-ready");
      }
    };
  }

  private static Object main(Caravan rpc, MainContext context) throws Exception {
    emit("{\"event\":\"main-entered\"}");
    if (onStopWait) {
      context.onStop(() -> {
        work(50);
        context.waitForMain();
        emit("{\"event\":\"on-stop-ran\"}");
      });
    }
    byte[] result;
    IN_MAIN.set(true);
    try {
      result = rpc.client(Conformance.WAGON).echoBytes(CallContext.background(), Conformance.EchoBytesArgs.of("pong".getBytes(StandardCharsets.UTF_8))).get();
    } finally {
      IN_MAIN.set(false);
    }
    emit("{\"event\":\"main-called\",\"mode\":\"" + (ranInMain ? "local" : "wire") + "\",\"result\":\"" + new String(result, StandardCharsets.UTF_8) + "\"}");
    try {
      switch (raise ? "main-raise" : first("main-return", "main-raise", "main-exit1", "main-wait")) {
        case "main-raise":
          throw new IllegalStateException("main raised as the driver asked");
        case "main-exit1":
          System.exit(1);
          return null;
        case "main-wait":
          context.waitForMain();
          emit("{\"event\":\"main-waited-for\"}");
          await("main-return");
          return null;
        default:
          return null;
      }
    } catch (InterruptedException e) {
      emit("{\"event\":\"main-interrupted\",\"stopping\":" + context.stopping() + "}");
      if (onStopWait) {
        work(1500);
        emit("{\"event\":\"main-finished\"}");
        return null;
      }
      if (lateWait) {
        // Asks to be waited for well after the stop's decision: too late, by the documented rule.
        work(500);
        context.waitForMain();
        emit("{\"event\":\"main-asked\"}");
        work(1500);
        emit("{\"event\":\"main-finished\"}");
        return null;
      }
      if (slot("main-wait").getCount() == 0) {
        // It asked to be waited for: it finishes its own work first.
        await("main-return");
      }
      return null;
    }
  }

  /** Keeps this thread busy for {@code ms}, as an application's own clean-up does. */
  private static void work(long ms) {
    long until = System.nanoTime() + ms * 1_000_000L;
    while (System.nanoTime() < until) {
      Thread.onSpinWait();
    }
  }

  public static void main(String[] argv) throws Exception {
    readControls();
    String mode = argv[0];
    boolean wait = true;
    for (int i = 1; i < argv.length; i++) {
      if (argv[i].equals("--hook-fail")) {
        hookFail = true;
      } else if (argv[i].equals("--drain-from-code")) {
        drainFromCode = true;
      } else if (argv[i].equals("--on-stop-wait")) {
        onStopWait = true;
      } else if (argv[i].equals("--late-wait")) {
        lateWait = true;
      } else if (argv[i].equals("--catch-exit")) {
        catchExit = Integer.valueOf(argv[++i]);
      } else if (argv[i].equals("--slow-err")) {
        // Standard error that takes 300 ms per write, so a report is still being written when the stop exits.
        java.io.PrintStream original = System.err;
        System.setErr(new java.io.PrintStream(new java.io.OutputStream() {
          @Override
          public void write(int b) {
            original.write(b);
          }

          @Override
          public void write(byte[] bytes, int off, int len) {
            try {
              Thread.sleep(300);
            } catch (InterruptedException e) {
              Thread.currentThread().interrupt();
            }
            original.write(bytes, off, len);
            original.flush();
          }
        }, true, java.nio.charset.StandardCharsets.UTF_8));
      } else if (argv[i].equals("--raise")) {
        raise = true;
      } else if (argv[i].equals("--no-hook")) {
        wait = false;
      } else if (argv[i].equals("--hook-sleep")) {
        Runtime.getRuntime().addShutdownHook(new Thread(() -> {
          emit("{\"event\":\"hook\"}");
          try {
            Thread.sleep(3000);
          } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
          }
        }));
      }
    }
    Caravan rpc = Caravan.create();
    rpc.provide(Conformance.WAGON, new Held());
    switch (mode) {
      case "run":
        if (catchExit == null) {
          rpc.run(context -> main(rpc, context), RunOptions.defaults().withBeforeReady(hook(wait)));
          return;
        }
        try {
          rpc.run(context -> main(rpc, context), RunOptions.defaults().withBeforeReady(hook(wait)));
        } catch (Exception e) {
          emit("{\"event\":\"run-threw\",\"message\":\"" + e.getMessage() + "\"}");
          System.exit(catchExit);
        }
        return;
      case "serve":
        rpc.serve(ServeOptions.defaults().withWagons(Conformance.WAGON).withBeforeReady(hook(wait)));
        return;
      case "host": {
        ServingHandle handle = rpc.serve(ServeOptions.defaults().withWagons(Conformance.WAGON).withHostManagedSignals().withBeforeReady(hook(false)));
        await("drain");
        handle.drain().join();
        emit("{\"event\":\"drained\",\"closed\":" + handle.closed().isDone() + "}");
        await("exit");
        System.exit(7);
        return;
      }
      case "mount": {
        HttpServer server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        server.createContext(Mounted.CONTEXT, rpc.mount(Conformance.WAGON));
        server.start();
        emit("{\"event\":\"listening\",\"address\":\"127.0.0.1:" + server.getAddress().getPort() + "\",\"port\":" + server.getAddress().getPort() + "}");
        return;
      }
      default:
        throw new IllegalArgumentException("unknown mode " + mode);
    }
  }
}
