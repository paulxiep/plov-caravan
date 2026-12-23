package caravan.rpc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

import caravan.rpc.internal.client.Answers;
import caravan.rpc.internal.client.RemoteCall;
import caravan.rpc.internal.http.Exchange;
import caravan.rpc.internal.http.HttpTransport;
import caravan.rpc.internal.http.Outcome;
import caravan.rpc.internal.http.OutcomeListener;
import caravan.rpc.internal.http.Request;
import caravan.rpc.internal.http.Stage;
import caravan.rpc.internal.http.Transport;
import fixtures.conformance.Conformance;
import java.lang.reflect.Method;
import java.lang.reflect.Modifier;
import java.net.URI;
import java.time.Duration;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeSet;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.function.Consumer;
import java.util.stream.Collectors;
import org.junit.jupiter.api.Test;

/**
 * Every way {@code CompletableFuture} offers to complete the author's future from outside aborts
 * the call's exchange before the future completes. The JDK's methods are listed by reflection: one
 * that completes the future and has no case here, or one this test does not know at all, fails it,
 * so a JDK that adds a way is caught where it runs (the build runs on Java 17 and on the newest).
 * Each way is then shown on a transport double, against a stalled peer over a socket, and on a call
 * still waiting for a slot under a bound of one.
 */
class EndingTheFutureTest {
  /** Never shut down: {@link #WAYS} hands it to other test classes too. Its threads are daemons and end when idle. */
  private static final ExecutorService EXECUTOR = Executors.newCachedThreadPool(runnable -> {
    Thread thread = new Thread(runnable, "ending-test");
    thread.setDaemon(true);
    return thread;
  });

  /** Each method that can complete the future from outside, by its signature, and a way to call it. */
  static final Map<String, Consumer<CompletableFuture<Void>>> WAYS = new LinkedHashMap<>();

  static {
    WAYS.put("cancel(boolean)", f -> f.cancel(true));
    WAYS.put("complete(Object)", f -> f.complete(null));
    WAYS.put("completeExceptionally(Throwable)", f -> f.completeExceptionally(new IllegalStateException("by hand")));
    WAYS.put("obtrudeValue(Object)", f -> f.obtrudeValue(null));
    WAYS.put("obtrudeException(Throwable)", f -> f.obtrudeException(new IllegalStateException("by hand")));
    WAYS.put("completeAsync(Supplier)", f -> f.completeAsync(() -> null));
    WAYS.put("completeAsync(Supplier,Executor)", f -> f.completeAsync(() -> null, EXECUTOR));
    WAYS.put("orTimeout(long,TimeUnit)", f -> f.orTimeout(50, TimeUnit.MILLISECONDS));
    WAYS.put("completeOnTimeout(Object,long,TimeUnit)", f -> f.completeOnTimeout(null, 50, TimeUnit.MILLISECONDS));
  }

  /**
   * The JDK's other instance methods, which complete nothing: they read the future, make a
   * dependent stage, or return this same future ({@code toCompletableFuture}).
   */
  static final Set<String> COMPLETE_NOTHING = Set.of("get", "join", "getNow", "resultNow", "exceptionNow", "state", "isDone", "isCancelled",
      "isCompletedExceptionally", "getNumberOfDependents", "toString", "toCompletableFuture", "newIncompleteFuture", "defaultExecutor", "copy",
      "minimalCompletionStage", "thenApply", "thenApplyAsync", "thenAccept", "thenAcceptAsync", "thenRun", "thenRunAsync", "thenCombine",
      "thenCombineAsync", "thenAcceptBoth", "thenAcceptBothAsync", "runAfterBoth", "runAfterBothAsync", "applyToEither", "applyToEitherAsync",
      "acceptEither", "acceptEitherAsync", "runAfterEither", "runAfterEitherAsync", "thenCompose", "thenComposeAsync", "whenComplete",
      "whenCompleteAsync", "handle", "handleAsync", "exceptionally", "exceptionallyAsync", "exceptionallyCompose", "exceptionallyComposeAsync");

  private static String signature(Method method) {
    return method.getName() + "(" + Arrays.stream(method.getParameterTypes()).map(Class::getSimpleName).collect(Collectors.joining(",")) + ")";
  }

  @Test
  void everyMethodOfTheJdkThatCanCompleteTheFutureHasACase() {
    Set<Method> methods = new java.util.HashSet<>(Arrays.asList(CompletableFuture.class.getMethods()));
    for (Method declared : CompletableFuture.class.getDeclaredMethods()) {
      if (Modifier.isProtected(declared.getModifiers())) {
        methods.add(declared);
      }
    }
    Set<String> unknown = new TreeSet<>();
    Set<String> found = new TreeSet<>();
    for (Method method : methods) {
      if (Modifier.isStatic(method.getModifiers()) || method.isSynthetic() || method.isBridge() || method.getDeclaringClass() == Object.class) {
        continue;
      }
      String signature = signature(method);
      if (WAYS.containsKey(signature)) {
        found.add(signature);
      } else if (!COMPLETE_NOTHING.contains(method.getName())) {
        unknown.add(signature + " of " + method.getDeclaringClass().getName());
      }
    }
    System.out.println("CompletableFuture on Java " + Runtime.version().feature() + ": " + found.size() + " completing methods, each with a case: " + found);
    assertEquals(Set.of(), unknown, "methods of CompletableFuture this test does not know: give each a case or say why it completes nothing");
    assertEquals(new TreeSet<>(WAYS.keySet()), found, "a case for a method the JDK does not have");
  }

  /** A transport whose exchanges never end by themselves; an abort is decided on the aborting thread, as the seam says. */
  static final class Held implements Transport {
    final AtomicInteger aborts = new AtomicInteger();

    @Override
    public Exchange start(Request request, OutcomeListener listener) {
      return new Exchange() {
        private final java.util.concurrent.atomic.AtomicBoolean ended = new java.util.concurrent.atomic.AtomicBoolean();

        @Override
        public boolean abort() {
          if (!ended.compareAndSet(false, true)) {
            return false;
          }
          aborts.incrementAndGet();
          listener.onOutcome(new Outcome.Aborted(Stage.HEAD));
          return true;
        }
      };
    }
  }

  @Test
  void eachWayAbortsTheExchangeBeforeTheFutureCompletes() throws Exception {
    List<String> seen = new ArrayList<>();
    for (Map.Entry<String, Consumer<CompletableFuture<Void>>> way : WAYS.entrySet()) {
      Held transport = new Held();
      Answers.Call call = new Answers.Call("Conformance.ping", "http://peer.test", Conformance.WAGON.codec, Conformance.WAGON.codec.method("ping"));
      RemoteCall.Target target = new RemoteCall.Target(URI.create("http://peer.test/"), "http://peer.test", "t", 60_000, null);
      CompletableFuture<Void> future = RemoteCall.start(transport, call, "Conformance@1.2.0", target, CallContext.background(), new byte[0], System.nanoTime());
      AtomicInteger abortsSeenByDependent = new AtomicInteger(-1);
      future.whenComplete((r, e) -> abortsSeenByDependent.set(transport.aborts.get()));
      way.getValue().accept(future);
      long until = System.nanoTime() + TimeUnit.SECONDS.toNanos(5);
      // Until the dependent has run: the future is done a moment before that, on whichever thread completes it.
      while (abortsSeenByDependent.get() < 0 && System.nanoTime() < until) {
        Thread.sleep(2);
      }
      seen.add(way.getKey() + " done=" + future.isDone() + " aborts=" + transport.aborts.get() + " abortsSeenByDependent=" + abortsSeenByDependent.get());
    }
    List<String> expected = new ArrayList<>();
    for (String way : WAYS.keySet()) {
      expected.add(way + " done=true aborts=1 abortsSeenByDependent=1");
    }
    assertEquals(expected, seen);
  }

  private static Conformance client(Caravan rpc, String url, long timeoutMs) {
    return rpc.client(Conformance.WAGON, ClientOptions.defaults().withUrl(url).withToken("chk-token").withTimeout(Duration.ofMillis(timeoutMs)));
  }

  @Test
  void eachWayClosesTheConnectionToAStalledPeerAtOnce() throws Exception {
    Map<String, Consumer<CompletableFuture<Void>>> ways = new LinkedHashMap<>(WAYS);
    ways.put("toCompletableFuture().complete(Object)", f -> f.toCompletableFuture().complete(null));
    List<String> late = new ArrayList<>();
    for (Map.Entry<String, Consumer<CompletableFuture<Void>>> way : ways.entrySet()) {
      try (RawPeer peer = new RawPeer(RawPeer.stall())) {
        CompletableFuture<Void> future = client(Caravan.inProcess(), peer.url(), 4000).ping(CallContext.background(), Conformance.PingArgs.of());
        assertTrue(peer.gotRequest.await(5, TimeUnit.SECONDS));
        long t0 = System.nanoTime();
        way.getValue().accept(future);
        long until = t0 + TimeUnit.SECONDS.toNanos(6);
        // Until both have come: the connection is closed first, and the future completes a moment after that.
        while ((peer.eofAt.get() == 0 || !future.isDone()) && System.nanoTime() < until) {
          Thread.sleep(2);
        }
        long endedAfterMs = peer.eofAt.get() == 0 ? -1 : TimeUnit.NANOSECONDS.toMillis(peer.eofAt.get() - t0);
        // The two timeouts are 50 ms; the others end it now. The client's own timeout is 4000 ms.
        System.out.println("ENDING stalled peer: " + way.getKey() + " closed after " + endedAfterMs + " ms");
        if (endedAfterMs < 0 || endedAfterMs > 1000 || !future.isDone()) {
          late.add(way.getKey() + ": closed after " + endedAfterMs + " ms, done=" + future.isDone());
        }
      }
    }
    assertEquals(List.of(), late);
  }

  @Test
  void eachWayEndsACallWaitingForASlotAndItsRequestIsNeverWritten() throws Exception {
    Map<String, Consumer<CompletableFuture<Void>>> ways = new LinkedHashMap<>(WAYS);
    ways.put("toCompletableFuture().complete(Object)", f -> f.toCompletableFuture().complete(null));
    List<String> wrong = new ArrayList<>();
    for (Map.Entry<String, Consumer<CompletableFuture<Void>>> way : ways.entrySet()) {
      HttpTransport transport = new HttpTransport(HttpTransport.Settings.defaults().withThreads(HttpTransport.Threads.PLATFORM).withMaxInFlight(1));
      Caravan rpc = Caravan.create(Map.of(), transport);
      try (RawPeer peer = new RawPeer(RawPeer.stall())) {
        CompletableFuture<Void> first = client(rpc, peer.url(), 700).ping(CallContext.background(), Conformance.PingArgs.of());
        assertTrue(peer.gotRequest.await(5, TimeUnit.SECONDS));
        CompletableFuture<Void> queued = client(rpc, peer.url(), 5000).ping(CallContext.background(), Conformance.PingArgs.of());
        Thread.sleep(50);
        int waitingBefore = transport.waiting();
        way.getValue().accept(queued);
        Thread.sleep(150);
        String atOnce = "done=" + queued.isDone() + " waiting=" + transport.waiting();
        first.handle((r, e) -> null).get(5, TimeUnit.SECONDS);
        Thread.sleep(400);
        String line = way.getKey() + ": waiting before=" + waitingBefore + "; just after " + atOnce + "; after the first call ended connections="
            + peer.accepted.get() + " requestLines=" + peer.requestLines.get() + " waiting=" + transport.waiting();
        System.out.println("ENDING bound of one: " + line);
        if (waitingBefore != 1 || !atOnce.equals("done=true waiting=0") || peer.accepted.get() != 1 || peer.requestLines.get() != 1
            || transport.waiting() != 0) {
          wrong.add(line);
        }
      }
    }
    assertEquals(List.of(), wrong);
  }

  @Test
  void aBlockingCallInterruptedSaysWhetherItsRequestWasWritten() throws Exception {
    // Waiting for a slot: nothing was written.
    HttpTransport transport = new HttpTransport(HttpTransport.Settings.defaults().withThreads(HttpTransport.Threads.PLATFORM).withMaxInFlight(1));
    Caravan rpc = Caravan.create(Map.of(), transport);
    try (RawPeer peer = new RawPeer(RawPeer.stall())) {
      CompletableFuture<Void> first = client(rpc, peer.url(), 1500).ping(CallContext.background(), Conformance.PingArgs.of());
      assertTrue(peer.gotRequest.await(5, TimeUnit.SECONDS));
      Conformance.Blocking blocking = rpc.blocking(Conformance.WAGON, ClientOptions.defaults().withUrl(peer.url()).withToken("chk-token"));
      RpcInterruptedError queued = interrupted(() -> blocking.ping(CallContext.background(), Conformance.PingArgs.of()));
      assertFalse(queued.requestWritten(), queued.getMessage());
      assertTrue(queued.getMessage().endsWith("nothing was sent"), queued.getMessage());
      // Waiting for the answer: the request may have arrived.
      first.handle((r, e) -> null).get(5, TimeUnit.SECONDS);
    }
    try (RawPeer peer = new RawPeer(RawPeer.stall())) {
      Conformance.Blocking blocking = Caravan.inProcess().blocking(Conformance.WAGON, ClientOptions.defaults().withUrl(peer.url()).withToken("chk-token"));
      RpcInterruptedError written = interrupted(() -> {
        blocking.ping(CallContext.background(), Conformance.PingArgs.of());
      }, peer);
      assertTrue(written.requestWritten(), written.getMessage());
    }
    // A provider in this process ran on the caller's thread: its request arrived.
    Caravan local = Caravan.inProcess();
    local.provide(Conformance.WAGON, new ConformanceProvider(null));
    Conformance.Blocking blocking = local.blocking(Conformance.WAGON);
    RpcInterruptedError here = interrupted(() -> blocking.asyncEcho(CallContext.background(), Conformance.AsyncEchoArgs.of("x").withDelayMs(5000)));
    assertTrue(here.requestWritten(), here.getMessage());
  }

  private static RpcInterruptedError interrupted(Runnable blockingCall) throws Exception {
    return interrupted(blockingCall, null);
  }

  /** Runs {@code blockingCall} on a thread of its own, interrupts it once it waits (and {@code peer} has the request, when given), and returns what it threw. */
  private static RpcInterruptedError interrupted(Runnable blockingCall, RawPeer peer) throws Exception {
    java.util.concurrent.atomic.AtomicReference<Throwable> thrown = new java.util.concurrent.atomic.AtomicReference<>();
    Thread waiter = new Thread(() -> {
      try {
        blockingCall.run();
      } catch (Throwable t) {
        thrown.set(t);
      }
    }, "blocking-caller");
    waiter.start();
    if (peer != null) {
      assertTrue(peer.gotRequest.await(5, TimeUnit.SECONDS));
    }
    long until = System.nanoTime() + TimeUnit.SECONDS.toNanos(5);
    while (waiter.getState() != Thread.State.WAITING && waiter.getState() != Thread.State.TIMED_WAITING && System.nanoTime() < until) {
      Thread.sleep(2);
    }
    Thread.sleep(50);
    waiter.interrupt();
    waiter.join(5000);
    assertTrue(thrown.get() instanceof RpcInterruptedError, String.valueOf(thrown.get()));
    return (RpcInterruptedError) thrown.get();
  }
}
