package caravan.rpc;

import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.Callable;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;

/** One case of {@link HeldCallbacksTest} or {@link BurstTest}, named by the argument, in a JVM of its own. */
final class HeldCallbacksMain {
  private HeldCallbacksMain() {}

  public static void main(String[] args) throws Exception {
    Map<String, Object> facts = new LinkedHashMap<>();
    try (HeldCalls held = new HeldCalls()) {
      switch (args[0]) {
        case "combined":
          deadlines(held, facts, 200, true, false, false);
          break;
        case "callbacks":
          deadlines(held, facts, 200, false, true, false);
          break;
        case "mixed":
          deadlines(held, facts, 600, true, true, true);
          break;
        case "state":
          state(held, facts, 64, 4000);
          break;
        case "state-waiting":
          state(held, facts, 300, 500);
          break;
        case "one":
          oneHeld(held, facts, "free", false);
          oneHeld(held, facts, "freeLateWaiter", true);
          held.computeOnEveryCarrier();
          oneHeld(held, facts, "computing", false);
          oneHeld(held, facts, "computingLateWaiter", true);
          facts.put("threads", held.threads());
          break;
        case "many-on-one":
          manyOnOne(held, facts);
          break;
        case "again":
          again(held, facts, false);
          break;
        case "again-combined":
          again(held, facts, true);
          break;
        case "burst-128":
        case "burst-512":
        case "burst-1000":
          together(held, facts, Integer.parseInt(args[0].substring(6)), false);
          break;
        case "stress-5000":
          together(held, facts, 5000, true);
          break;
        default:
          throw new IllegalArgumentException(args[0]);
      }
    }
    HeldCalls.print(facts);
    System.exit(0);
  }

  /** Calls that end together, each with a function on itself and one on {@code allOf} of it, which holds its thread if {@code holds}. */
  private static void together(HeldCalls held, Map<String, Object> facts, int calls, boolean holds) throws Exception {
    long due = HeldCalls.inMs(5000);
    for (int i = 0; i < calls; i++) {
      CompletableFuture<Void> call = held.call(due);
      Runnable onCall = held.counted(() -> {});
      call.whenComplete((r, e) -> onCall.run());
      Runnable onCombined = holds ? held.holding() : held.counted(() -> {});
      CompletableFuture.allOf(call).whenComplete((r, e) -> onCombined.run());
      held.watch("call", call, due);
    }
    facts.put("madeInTime", System.nanoTime() - due < 0);
    held.awaitEnded("call", 15_000);
    if (holds) {
      HeldCalls.await(() -> held.begun.get() - held.ended.get() >= 64, 5000);
    }
    facts.put("heldThen", held.begun.get() - held.ended.get());
    facts.put("threads", held.threads());
    facts.put("latest", held.latest("call"));
    facts.put("earliest", held.earliest("call"));
    facts.put("longestPause", held.longestPauseMs());
    facts.put("timeouts", held.allShowTheTimeout());
    held.release();
    facts.put("functions", held.functions());
    facts.put("eachRanOnce", held.eachRanOnce(20_000));
  }

  /** Calls that end together, each in turn with a function on {@code allOf} of it, one on itself, or none. */
  private static void deadlines(HeldCalls held, Map<String, Object> facts, int calls, boolean combined, boolean callbacks, boolean none)
      throws Exception {
    held.computeOnEveryCarrier();
    int kinds = (combined ? 1 : 0) + (callbacks ? 1 : 0) + (none ? 1 : 0);
    long due = HeldCalls.inMs(4000);
    for (int i = 0; i < calls; i++) {
      CompletableFuture<Void> call = held.call(due);
      int kind = i % kinds + (combined ? 0 : 1);
      if (kind == 0) {
        Runnable function = held.holding();
        CompletableFuture.allOf(call).whenComplete((r, e) -> function.run());
      } else if (kind == 1) {
        Runnable function = held.holding();
        call.whenComplete((r, e) -> function.run());
      }
      held.watch("call", call, due);
      if (i % (calls / 4 + 1) == 0) {
        held.watchWaiter("waiter-join", call::join, due);
        held.watchWaiter("waiter-get", () -> call.get(30, TimeUnit.SECONDS), due);
      }
    }
    facts.put("madeInTime", System.nanoTime() - due < 0);
    held.awaitEnded("call", 6000);
    facts.put("begunByThen", held.begun.get());
    held.awaitEnded("waiter", 6000);
    facts.put("functions", held.functions());
    facts.put("latest", held.latest("call"));
    facts.put("earliest", held.earliest("call"));
    facts.put("latestWaiter", held.latest("waiter"));
    facts.put("timeouts", held.allShowTheTimeout());
    facts.put("longestPause", held.longestPauseMs());
    HeldCalls.await(() -> held.begun.get() >= 64, 5000);
    facts.put("heldAtRelease", held.begun.get() - held.ended.get());
    held.release();
    facts.put("eachRanOnce", held.eachRanOnce(15_000));
    facts.put("threads", held.threads());
  }

  /**
   * All that can be asked of one more call, with {@code fillers} functions of each kind that hold the threads that run them or
   * wait for one. They have {@code beginMs} to begin before the call ends. The call is made before any of them begins, as a new
   * one may be refused by then.
   */
  private static void state(HeldCalls held, Map<String, Object> facts, int fillers, long beginMs) throws Exception {
    held.computeOnEveryCarrier();
    long fillersDue = HeldCalls.inMs(3000);
    for (int i = 0; i < fillers; i++) {
      Runnable onCombined = held.holding();
      CompletableFuture.allOf(held.call(fillersDue)).whenComplete((r, e) -> onCombined.run());
      Runnable onCall = held.holding();
      held.call(fillersDue).whenComplete((r, e) -> onCall.run());
    }
    long due = fillersDue + TimeUnit.MILLISECONDS.toNanos(beginMs);
    CompletableFuture<Void> call = held.call(due);
    held.watch("call", call, due);
    held.watch("before-allOf", CompletableFuture.allOf(call), due);
    held.watch("before-anyOf", CompletableFuture.anyOf(call), due);
    held.watch("before-copy", call.copy(), due);
    held.watch("before-minimal", call.minimalCompletionStage().toCompletableFuture(), due);
    held.watch("before-thenCompose", call.thenCompose(r -> CompletableFuture.completedFuture("reached")), due);
    facts.put("madeInTime", System.nanoTime() - fillersDue < 0);

    HeldCalls.await(call::isDone, 12_000);
    facts.put("waitingFunctions", held.functions() - held.begun.get());
    Map<String, Callable<?>> asks = new LinkedHashMap<>();
    asks.put("get", call::get);
    asks.put("timedGet", () -> call.get(5, TimeUnit.SECONDS));
    asks.put("get0", () -> call.get(0, TimeUnit.SECONDS));
    asks.put("join", call::join);
    asks.put("getNow", () -> call.getNow(null));
    asks.put("allOf", () -> CompletableFuture.allOf(call).getNow(null));
    asks.put("anyOf", () -> CompletableFuture.anyOf(call).getNow(null));
    asks.put("copy", () -> call.copy().getNow(null));
    asks.put("minimal", () -> call.minimalCompletionStage().toCompletableFuture().getNow(null));
    asks.put("thenCompose", () -> call.thenCompose(r -> CompletableFuture.completedFuture("reached")).getNow(null));
    List<String> wrong = new ArrayList<>();
    if (!call.isDone() || !call.isCompletedExceptionally() || call.isCancelled()) {
      wrong.add("is");
    }
    asks.forEach((name, ask) -> {
      try {
        Object got = ask.call();
        wrong.add(name + ":" + got);
      } catch (Exception e) {
        if (!HeldCalls.isTheTimeout(e)) {
          wrong.add(name + ":" + e.getClass().getSimpleName());
        }
      }
    });
    facts.put("askedByMs", TimeUnit.NANOSECONDS.toMillis(System.nanoTime() - due));
    facts.put("asked", asks.size());
    facts.put("wrong", wrong);
    facts.put("latest", held.latest("call"));
    held.awaitEnded("before-", 3000);
    facts.put("before", held.each("before-"));
    held.release();
    held.awaitEnded("before-", 10_000);
    facts.put("beforeAfterRelease", held.each("before-"));
    facts.put("eachRanOnce", held.eachRanOnce(15_000));
  }

  /** One call with 60 functions that hold their threads, each on {@code allOf} of it, and a copy attached before them all, which comes last. */
  private static void manyOnOne(HeldCalls held, Map<String, Object> facts) throws Exception {
    long due = HeldCalls.inMs(2000);
    CompletableFuture<Void> call = held.call(due);
    held.watch("call", call, due);
    held.watch("copy", call.copy(), due);
    for (int i = 0; i < 60; i++) {
      Runnable function = held.holding();
      CompletableFuture.allOf(call).whenComplete((r, e) -> function.run());
    }
    held.awaitEnded("copy", 6000);
    facts.put("begun", held.begun.get());
    facts.put("latest", held.latest("call"));
    facts.put("copy", held.latest("copy"));
    held.release();
    facts.put("eachRanOnce", held.eachRanOnce(15_000));
  }

  /** One call with one function that holds its thread on {@code allOf} of it, attached between others; with {@code lateWaiter} a thread begins to wait after it. */
  private static void oneHeld(HeldCalls held, Map<String, Object> facts, String round, boolean lateWaiter) throws Exception {
    int before = held.begun.get();
    long due = HeldCalls.inMs(1500);
    String name = round + "-";
    CompletableFuture<Void> call = held.call(due);
    held.watch(name + "call", call, due);
    held.watchWaiter(name + "joinBefore", call::join, due);
    held.watchWaiter(name + "getBefore", () -> call.get(30, TimeUnit.SECONDS), due);
    held.watch(name + "copyBefore", call.copy(), due);
    held.watch(name + "handlerBefore", call.whenComplete((r, e) -> {}), due);
    Runnable function = held.holding();
    CompletableFuture.allOf(call).whenComplete((r, e) -> function.run());
    held.watch(name + "copyAfter", call.copy(), due);
    held.watch(name + "handlerAfter", call.whenComplete((r, e) -> {}), due);
    if (lateWaiter) {
      held.watchWaiter(name + "joinAfter", call::join, due);
    }
    held.awaitEnded(name, 3000);
    HeldCalls.await(() -> held.begun.get() > before, 3000);
    facts.put(round + "Held", held.begun.get() - before - held.ended.get());
    facts.put(round, held.each(name));
    facts.put(round + "Latest", held.latest(name));
  }

  /** 100 calls whose function makes another call and waits for it. */
  private static void again(HeldCalls held, Map<String, Object> facts, boolean combined) throws Exception {
    held.computeOnEveryCarrier();
    AtomicInteger timedOut = new AtomicInteger();
    AtomicInteger refused = new AtomicInteger();
    long due = HeldCalls.inMs(3000);
    for (int i = 0; i < 100; i++) {
      Runnable function = held.counted(() -> {
        try {
          held.call(HeldCalls.inMs(300)).join();
        } catch (RuntimeException e) {
          (HeldCalls.isTheTimeout(e) ? timedOut : refused).incrementAndGet();
        }
      });
      CompletableFuture<Void> call = held.call(due);
      (combined ? CompletableFuture.allOf(call) : call).whenComplete((r, e) -> function.run());
    }
    facts.put("eachRanOnce", held.eachRanOnce(15_000));
    facts.put("ended", held.ended.get());
    facts.put("timedOut", timedOut.get());
    facts.put("refused", refused.get());
    facts.put("threads", held.threads());
  }
}
