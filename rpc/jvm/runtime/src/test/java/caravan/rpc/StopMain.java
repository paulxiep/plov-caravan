package caravan.rpc;

import static caravan.rpc.LifecycleMain.await;
import static caravan.rpc.LifecycleMain.emit;
import static caravan.rpc.LifecycleMain.first;

import fixtures.conformance.Conformance;
import java.util.Arrays;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CompletionStage;
import java.util.concurrent.TimeUnit;

/**
 * The process {@link StopOrderProcessTest} starts: a role's server, and an application whose every
 * step waits for a word on standard input, so that a case decides what happens before what. It
 * writes one line per event. The arguments are words:
 *
 * <pre>
 * callback          main registers a stop callback that waits for release-callback
 * asks              main asks to be waited for before anything else
 * interrupted=WHAT  what an interrupted main does: return, rethrow, wrap, rpc, fail, suppressed (leaves
 *                   by a try-with-resources whose own clean-up fails), cleanup (waits for
 *                   main-return first), fail-after-stop and suppressed-after-stop (wait for main-fail
 *                   first), late-ask (registers a stop callback that asks to be waited for, once the
 *                   stop has decided)
 * hook=WHAT         the before-ready hook: held (waits for release-ready), fails (waits for hook-fail),
 *                   fails-draining (waits for the server's own drain)
 * slow-interrupt    interrupting the thread of run returns 400 ms after it is done
 * held-interrupt    interrupting the thread of run waits for release-interrupt first
 * catch=N           the application catches what run throws, waits for app-exit and exits N
 * beside=PORT       a second server, served in code, without a role of its own
 * in-code=PORT      no run: only the server in code, with the hook above
 * </pre>
 *
 * <p>Uninterrupted, {@code main} ends on {@code main-return} or {@code main-raise}. A call of {@code
 * ping} writes {@code executed}; {@code async_echo} is held until {@code release-held}.
 */
public final class StopMain {
  private static final Map<String, String> OPTIONS = new HashMap<>();

  private StopMain() {}

  /** Counts executions by writing them, and holds {@code async_echo}. */
  private static final class Provider extends ConformanceProvider {
    Provider() {
      super(null);
    }

    @Override
    public CompletionStage<Void> ping(CallContext ctx, Conformance.PingInput args) {
      emit("executed");
      return super.ping(ctx, args);
    }

    @Override
    public CompletionStage<String> asyncEcho(CallContext ctx, Conformance.AsyncEchoInput args) {
      emit("admitted");
      return CompletableFuture.supplyAsync(() -> {
        awaitWord("release-held");
        return args.text();
      });
    }
  }

  /** The thread of {@code run}, whose {@code interrupt()} an application has made slow. */
  private static final class SlowThread extends Thread {
    SlowThread(Runnable work) {
      super(work, "application");
    }

    @Override
    public void interrupt() {
      if (OPTIONS.containsKey("held-interrupt")) {
        emit("interrupt-asked");
        awaitWord("release-interrupt");
      }
      super.interrupt();
      if (OPTIONS.containsKey("slow-interrupt")) {
        try {
          Thread.sleep(400);
        } catch (InterruptedException e) {
          throw new AssertionError(e);
        }
      }
    }
  }

  private static void awaitWord(String word) {
    try {
      await(word);
    } catch (InterruptedException e) {
      throw new AssertionError(word, e);
    }
  }

  private static void hook(ServingHandle handle) throws Exception {
    emit("bound");
    switch (OPTIONS.getOrDefault("hook", "none")) {
      case "held":
        await("release-ready");
        return;
      case "fails":
        await("hook-fail");
        throw new IllegalStateException("the application's start-up failed");
      case "fails-draining":
        while (!handle.draining()) {
          Thread.sleep(5);
        }
        throw new IllegalStateException("the application's start-up failed");
      default:
    }
  }

  private static Object main(MainContext context) throws Exception {
    if (OPTIONS.containsKey("asks")) {
      context.waitForMain();
    }
    if (OPTIONS.containsKey("callback")) {
      context.onStop(() -> {
        emit("callback stopping=" + context.stopping());
        awaitWord("release-callback");
        emit("callback-done");
      });
    }
    emit("main-ready");
    try {
      if (first("main-return", "main-raise").equals("main-raise")) {
        throw new IllegalStateException("main raised");
      }
      emit("main-returning");
      return null;
    } catch (InterruptedException e) {
      emit("interrupted stopping=" + context.stopping());
      return interrupted(context, e);
    }
  }

  private static Object interrupted(MainContext context, InterruptedException e) throws Exception {
    switch (OPTIONS.getOrDefault("interrupted", "return")) {
      case "rethrow":
        throw e;
      case "wrap":
        throw new IllegalStateException("main stopped", new RuntimeException(e));
      case "rpc":
        throw new RpcInterruptedError("a call was interrupted", e, false);
      case "fail":
        throw new IllegalStateException("clean-up failed");
      case "suppressed-after-stop":
        await("main-fail");
        return leavesByFailingCleanUp(e);
      case "suppressed":
        return leavesByFailingCleanUp(e);
      case "fail-after-stop":
        await("main-fail");
        throw new IllegalStateException("clean-up failed");
      case "cleanup":
        await("main-return");
        return null;
      case "late-ask":
        await("ask");
        awaitDecision();
        Thread caller = Thread.currentThread();
        context.onStop(() -> {
          context.waitForMain();
          emit("late-callback inline=" + (Thread.currentThread() == caller));
        });
        emit("asked");
        await("main-return");
        return null;
      default:
        return null;
    }
  }

  /** The interruption passes through a clean-up that fails: Java attaches that failure to it as suppressed. */
  private static Object leavesByFailingCleanUp(InterruptedException e) throws Exception {
    AutoCloseable ledger = () -> {
      throw new java.io.IOException("the ledger was not written");
    };
    try (ledger) {
      throw e;
    }
  }

  /** Waits until the stop, its callbacks done, waits for the held call: its decision about {@code main} is made. */
  private static void awaitDecision() throws InterruptedException {
    long until = System.nanoTime() + TimeUnit.SECONDS.toNanos(10);
    while (System.nanoTime() < until) {
      for (Thread thread : Thread.getAllStackTraces().keySet()) {
        if (thread.getName().equals("caravan-rpc-stop") && thread.getState() == Thread.State.WAITING
            && Arrays.stream(thread.getStackTrace()).anyMatch(frame -> frame.getClassName().endsWith(".StopSequence"))) {
          return;
        }
      }
      Thread.sleep(5);
    }
    throw new AssertionError("the stop did not come to its drains");
  }

  /** A server in code on {@code port}, of a runtime with no role. */
  private static ServingHandle inCode(String port, BeforeReady hook) {
    Caravan rpc = Caravan.create(Map.of("CARAVAN_RPC_TOKEN_CONFORMANCE", ChildServer.TOKEN));
    rpc.provide(Conformance.WAGON, new Provider());
    return rpc.serve(ServeOptions.defaults().withWagons(Conformance.WAGON).withHost("127.0.0.1").withPort(Integer.parseInt(port)).withBeforeReady(hook));
  }

  private static void application() {
    try {
      if (OPTIONS.containsKey("in-code")) {
        ServingHandle handle = inCode(OPTIONS.get("in-code"), StopMain::hook);
        emit("served draining=" + handle.draining());
        return;
      }
      if (OPTIONS.containsKey("beside")) {
        inCode(OPTIONS.get("beside"), handle -> {});
      }
      Caravan rpc = Caravan.create();
      rpc.provide(Conformance.WAGON, new Provider());
      rpc.run(StopMain::main, RunOptions.defaults().withBeforeReady(StopMain::hook));
    } catch (Exception failure) {
      if (!OPTIONS.containsKey("catch")) {
        throw failure instanceof RuntimeException ? (RuntimeException) failure : new IllegalStateException(failure);
      }
      emit("threw " + failure.getMessage() + " suppressed=" + List.of(failure.getSuppressed()));
      try {
        await("app-exit");
      } catch (InterruptedException e) {
        emit("caller-interrupted");
        System.exit(9);
      }
      System.exit(Integer.parseInt(OPTIONS.get("catch")));
    }
  }

  public static void main(String[] argv) throws Exception {
    for (String word : argv) {
      int at = word.indexOf('=');
      OPTIONS.put(at < 0 ? word : word.substring(0, at), at < 0 ? "" : word.substring(at + 1));
    }
    LifecycleMain.readControls();
    if (OPTIONS.containsKey("slow-interrupt") || OPTIONS.containsKey("held-interrupt")) {
      new SlowThread(StopMain::application).start();
    } else {
      application();
    }
  }
}
