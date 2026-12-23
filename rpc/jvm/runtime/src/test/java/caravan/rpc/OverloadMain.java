package caravan.rpc;

import fixtures.conformance.Conformance;
import java.time.Instant;
import java.util.LinkedHashMap;
import java.util.Map;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.TimeoutException;
import java.util.concurrent.atomic.AtomicInteger;

/** One case of {@link OverloadTest}, named by the argument, in a JVM of its own. */
final class OverloadMain {
  private OverloadMain() {}

  public static void main(String[] args) throws Exception {
    Map<String, Object> facts = new LinkedHashMap<>();
    try (HeldCalls held = new HeldCalls()) {
      switch (args[0]) {
        case "combined":
          combined(held, facts);
          break;
        case "callbacks":
          callbacks(held, facts);
          break;
        case "none-waiting":
          noneWaiting(held, facts);
          break;
        default:
          throw new IllegalArgumentException(args[0]);
      }
    }
    HeldCalls.print(facts);
    System.exit(0);
  }

  /** 200 functions on combined futures: they hold every thread there is for them, and more wait. */
  private static void combined(HeldCalls held, Map<String, Object> facts) throws Exception {
    held.computeOnEveryCarrier();
    long due = HeldCalls.inMs(3000);
    for (int i = 0; i < 200; i++) {
      Runnable function = held.holding();
      CompletableFuture.allOf(held.call(due)).whenComplete((r, e) -> function.run());
    }
    HeldCalls.await(() -> held.begun.get() >= 64, 10_000);
    Thread.sleep(300);
    refusedThenTaken(held, facts);
  }

  /** 11,000 functions on the calls themselves: more than 10,000 of them wait for over a second. */
  private static void callbacks(HeldCalls held, Map<String, Object> facts) throws Exception {
    held.computeOnEveryCarrier();
    long due = HeldCalls.inMs(8000);
    for (int i = 0; i < 11_000; i++) {
      Runnable function = held.holding();
      CompletableFuture<Void> call = held.call(due);
      call.whenComplete((r, e) -> function.run());
      held.watch("call", call, due);
    }
    facts.put("madeInTime", System.nanoTime() - due < 0);
    held.awaitEnded("call", 10_000);
    facts.put("latest", held.latest("call"));
    facts.put("longestPause", held.longestPauseMs());
    Thread.sleep(1200);
    refusedThenTaken(held, facts);
  }

  private static void refusedThenTaken(HeldCalls held, Map<String, Object> facts) throws Exception {
    facts.put("begun", held.begun.get());
    facts.put("waiting", held.functions() - held.begun.get());
    AtomicInteger attempts = new AtomicInteger();
    int connections = held.answering.accepted.get();
    facts.put("same", refusal(held.rpc, held, CallContext.background(), attempts));
    Caravan other = Caravan.inProcess();
    ConformanceProvider provider = new ConformanceProvider(null);
    other.provide(Conformance.WAGON, provider);
    facts.put("past", refusal(other, held, CallContext.background().withDeadline(Instant.EPOCH), attempts));
    facts.put("other", refusal(other, held, CallContext.background(), attempts));
    Thread.sleep(500); // time for an attempt, or for a second one
    facts.put("attempts", attempts.get());
    facts.put("connections", held.answering.accepted.get() - connections);
    facts.put("providerRuns", provider.invocations.get());
    held.release();
    facts.put("eachRanOnce", held.eachRanOnce(20_000));
    facts.put("afterwards", outcome(call(other, held, CallContext.background(), attempts)));
    facts.put("attemptsAfterwards", attempts.get());
  }

  /** 64 functions hold a thread each and none waits. */
  private static void noneWaiting(HeldCalls held, Map<String, Object> facts) throws Exception {
    held.computeOnEveryCarrier();
    long due = HeldCalls.inMs(2000);
    for (int i = 0; i < 64; i++) {
      Runnable function = held.holding();
      CompletableFuture.allOf(held.call(due)).whenComplete((r, e) -> function.run());
    }
    HeldCalls.await(() -> held.begun.get() == 64, 10_000);
    Thread.sleep(300);
    facts.put("begun", held.begun.get());
    facts.put("threads", held.threads());
    held.freeTheCarriers(); // the next call's own thread needs one
    AtomicInteger attempts = new AtomicInteger();
    facts.put("next", outcome(call(Caravan.inProcess(), held, CallContext.background(), attempts)));
    facts.put("attempts", attempts.get());
    facts.put("stillHeld", held.begun.get() - held.ended.get());
    held.release();
    facts.put("eachRanOnce", held.eachRanOnce(15_000));
  }

  private static CompletableFuture<Void> call(Caravan rpc, HeldCalls held, CallContext ctx, AtomicInteger attempts) {
    return rpc.client(Conformance.WAGON, HeldCalls.options(held.answering).withAttemptObserver(a -> attempts.incrementAndGet()))
        .ping(ctx, Conformance.PingArgs.of());
  }

  /** What a call made now has become when it is returned. */
  private static String refusal(Caravan rpc, HeldCalls held, CallContext ctx, AtomicInteger attempts) throws InterruptedException {
    CompletableFuture<Void> call = call(rpc, held, ctx, attempts);
    boolean atOnce = call.isDone();
    String outcome = atOnce ? outcome(call) : "not-ended";
    call.cancel(true);
    return outcome;
  }

  private static String outcome(CompletableFuture<Void> call) throws InterruptedException {
    try {
      call.get(10, TimeUnit.SECONDS);
      return "answered";
    } catch (TimeoutException e) {
      return "not-ended";
    } catch (ExecutionException e) {
      Throwable failure = RpcError.unwrap(e);
      if (failure.getClass() != RpcTransportError.class) {
        return failure.getClass().getSimpleName();
      }
      RpcTransportError error = (RpcTransportError) failure;
      return "overloaded:" + error.overloaded() + ",prefix:" + error.getMessage().startsWith("overloaded: ") + ",status:" + error.status() + ",code:"
          + error.code() + ",written:" + error.requestWritten() + ",timedOut:" + error.timedOut();
    }
  }
}
