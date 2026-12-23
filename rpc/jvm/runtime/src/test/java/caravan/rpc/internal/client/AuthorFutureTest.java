package caravan.rpc.internal.client;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertTrue;

import caravan.rpc.CallContext;
import caravan.rpc.Caller;
import caravan.rpc.internal.codec.WagonCodec;
import caravan.rpc.internal.http.Ender;
import caravan.rpc.internal.http.Exchange;
import caravan.rpc.internal.http.HttpField;
import caravan.rpc.internal.http.Outcome;
import caravan.rpc.internal.http.OutcomeListener;
import caravan.rpc.internal.http.Request;
import caravan.rpc.internal.http.ResponseHead;
import caravan.rpc.internal.http.Stage;
import caravan.rpc.internal.http.Transport;
import fixtures.conformance.Conformance;
import java.lang.reflect.Field;
import java.lang.reflect.Method;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.TreeSet;
import java.util.concurrent.Callable;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CompletionException;
import java.util.concurrent.CompletionStage;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.CyclicBarrier;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.concurrent.atomic.AtomicReference;
import java.util.concurrent.locks.LockSupport;
import java.util.function.BiFunction;
import java.util.function.BooleanSupplier;
import java.util.function.Consumer;
import org.junit.jupiter.api.AfterAll;
import org.junit.jupiter.api.Test;

/**
 * The future an author receives, over a transport that only keeps its listener, ended by hand. When
 * the thread that ends a call hands the application's functions on, the future has its result and none
 * of them has run: this holds because the JDK runs first what was attached last, and it fails on a
 * JDK that does not. To its author the future is a plain {@link CompletableFuture}: the methods that
 * wait and the methods that attach are compared with one, for every way to end it.
 */
class AuthorFutureTest {
  private static final ExecutorService POOL = Executors.newCachedThreadPool(work -> {
    Thread thread = new Thread(work, "author-future-test");
    thread.setDaemon(true);
    return thread;
  });

  @AfterAll
  static void stop() {
    POOL.shutdownNow();
  }

  // ----- a call that is ended by hand -----

  /** A thread that must stay free: other threads run everything, and it waits until nothing is left that it would run. */
  private static final Ender FREE = new Ender() {
    @Override
    public boolean mayRun() {
      return false;
    }

    @Override
    public void handOn(Functions combined, Functions callbacks) {
      if (callbacks.any()) {
        POOL.execute(callbacks::run);
      }
      if (combined.any()) {
        POOL.execute(combined::run);
        for (int none = 0; none < 2; none = combined.any() ? 0 : none + 1) { // asked twice: one may be on its way between two futures
          LockSupport.parkNanos(1_000_000);
        }
      }
    }
  };

  private static final WagonCodec CODEC = codec();

  private static WagonCodec codec() {
    try {
      Field field = Caller.class.getDeclaredField("codec");
      field.setAccessible(true);
      return (WagonCodec) field.get(Conformance.WAGON);
    } catch (ReflectiveOperationException e) {
      throw new AssertionError(e);
    }
  }

  /** One call of {@code async_echo}, whose exchange ends when the test says. */
  private static final class Call implements Transport, Exchange {
    final CompletableFuture<String> future;
    private OutcomeListener listener;
    private final Outcome atOnce;
    private final AtomicInteger ended = new AtomicInteger();

    Call() {
      this(null);
    }

    /** One that is told {@code atOnce}, unless null, before {@link #start} returns, and not by which thread. */
    Call(Outcome atOnce) {
      this.atOnce = atOnce;
      RemoteCall.Target target = new RemoteCall.Target(URI.create("http://peer.test/"), "http://peer.test", "t", 60_000, null);
      Answers.Call call = new Answers.Call("Conformance.async_echo", "http://peer.test", CODEC, CODEC.method("async_echo"));
      future = RemoteCall.start(this, call, "Conformance@1.2.0", target, CallContext.background(), new byte[0], System.nanoTime());
    }

    @Override
    public Exchange start(Request request, OutcomeListener told) {
      listener = told;
      if (atOnce != null) {
        ended.set(1);
        told.onOutcome(atOnce);
      }
      return this;
    }

    @Override
    public boolean abort() {
      return end(new Outcome.Aborted(Stage.HEAD), Ender.ALONE);
    }

    /** The exchange ends once, as a transport's does. */
    boolean end(Outcome outcome, Ender thread) {
      if (!ended.compareAndSet(0, 1)) {
        return false;
      }
      listener.onOutcome(outcome, thread);
      return true;
    }
  }

  private static Outcome answer(String text) {
    List<HttpField> fields = List.of(new HttpField("Content-Type", "application/json"), new HttpField("X-Caravan-Rpc-Version", "2"));
    return new Outcome.Reply(new ResponseHead(200, "OK", fields), ("{\"ok\":true,\"result\":\"" + text + "\"}").getBytes(StandardCharsets.UTF_8));
  }

  private static Outcome expired() {
    return new Outcome.Expired(Stage.HEAD, null);
  }

  // ----- what a future or a waiting thread gave -----

  private static String failure(Throwable e) {
    StringBuilder out = new StringBuilder();
    for (Throwable t = e; t != null; t = t.getCause()) {
      out.append(out.length() == 0 ? "" : " < ").append(t.getClass().getSimpleName());
      if (t.getCause() == null && t.getMessage() != null) {
        out.append(": ").append(t.getMessage());
      }
    }
    return out.toString();
  }

  private static String gives(Callable<?> ask) {
    try {
      return "value " + ask.call();
    } catch (Throwable e) {
      return failure(e);
    }
  }

  /** The result without the wrapper a stage adds. */
  private static String result(Object value, Throwable e) {
    return e == null ? "value " + value : failure(e instanceof CompletionException && e.getCause() != null ? e.getCause() : e);
  }

  private static String result(CompletableFuture<?> done) {
    AtomicReference<String> out = new AtomicReference<>();
    done.whenComplete((value, e) -> out.set(result(value, e)));
    return out.get();
  }

  private static void await(BooleanSupplier condition, String what) throws InterruptedException {
    long until = System.nanoTime() + TimeUnit.SECONDS.toNanos(10);
    while (!condition.getAsBoolean()) {
      assertTrue(System.nanoTime() - until < 0, what);
      Thread.sleep(1);
    }
  }

  // ----- what the ending thread hands on -----

  /** Everything that can hang on the future, each with a function that notes its name and its thread. */
  private static Map<String, BiFunction<CompletableFuture<String>, Runnable, Object>> attachments() {
    Map<String, BiFunction<CompletableFuture<String>, Runnable, Object>> all = new LinkedHashMap<>();
    all.put("whenComplete", (f, noted) -> f.whenComplete((r, e) -> noted.run()));
    all.put("allOf", (f, noted) -> CompletableFuture.allOf(f).whenComplete((r, e) -> noted.run()));
    all.put("anyOf", (f, noted) -> CompletableFuture.anyOf(f).whenComplete((r, e) -> noted.run()));
    all.put("copy", (f, noted) -> f.copy().whenComplete((r, e) -> noted.run()));
    all.put("minimal", (f, noted) -> f.minimalCompletionStage().whenComplete((r, e) -> noted.run()));
    all.put("handle", (f, noted) -> f.handle((r, e) -> {
      noted.run();
      return null;
    }));
    all.put("allOfTwo", (f, noted) -> CompletableFuture.allOf(f, f).whenComplete((r, e) -> noted.run()));
    return all;
  }

  /** Starts a thread that waits in {@code join}, and returns once it does. */
  private static Thread joins(CompletableFuture<?> future, Runnable wentOn) throws InterruptedException {
    Thread waiter = new Thread(() -> {
      try {
        future.join();
      } catch (RuntimeException e) {
        // the end is what it waited for
      }
      wentOn.run();
    }, "joins");
    waiter.setDaemon(true);
    waiter.start();
    await(() -> waiter.getState() == Thread.State.WAITING, "the thread does not wait");
    return waiter;
  }

  @Test
  void whenTheFunctionsAreHandedOnTheFutureIsDoneAndNoneHasRun() throws Exception {
    List<String> names = new ArrayList<>(attachments().keySet());
    for (Outcome outcome : List.of(answer("hello"), expired())) {
      for (int turn = 0; turn < names.size(); turn++) { // each of them attached first once, and last once
        for (boolean waits : new boolean[] {false, true}) {
          handsOn(outcome, names, turn, waits);
        }
      }
    }
  }

  private static void handsOn(Outcome outcome, List<String> names, int turn, boolean waits) throws Exception {
    Call call = new Call();
    Map<String, String> ran = new ConcurrentHashMap<>();
    CountDownLatch wentOn = new CountDownLatch(waits ? 1 : 0);
    for (int i = 0; i < names.size(); i++) {
      if (waits && i == turn) {
        joins(call.future, wentOn::countDown);
      }
      String name = names.get((turn + i) % names.size());
      attachments().get(name).apply(call.future, () -> ran.merge(name, Thread.currentThread().getName(), (a, b) -> a + " and " + b));
    }
    String where = names.get(turn) + " first, waits=" + waits;
    AtomicInteger handedOn = new AtomicInteger();
    AtomicReference<String> seen = new AtomicReference<>("never");
    call.end(outcome, new Ender() {
      @Override
      public boolean mayRun() {
        return false;
      }

      @Override
      public void handOn(Functions combined, Functions callbacks) {
        handedOn.incrementAndGet();
        seen.set("done=" + call.future.isDone() + " ran=" + ran + " combined=" + combined.any() + " callbacks=" + callbacks.any());
        FREE.handOn(combined, callbacks);
      }
    });
    assertEquals("done=true ran={} combined=true callbacks=true", seen.get(), where);
    assertEquals(1, handedOn.get(), where);
    await(() -> ran.size() == names.size(), "not all ran, " + where + ": " + ran);
    assertEquals(List.of("author-future-test"), ran.values().stream().distinct().toList(), where);
    assertTrue(wentOn.await(5, TimeUnit.SECONDS), "the waiting thread did not go on, " + where);
  }

  @Test
  void aFunctionThatHoldsItsThreadLeavesTheOthersToAnother() throws Exception {
    Call call = new Call();
    CountDownLatch release = new CountDownLatch(1);
    CountDownLatch holds = new CountDownLatch(1);
    List<String> ran = new CopyOnWriteArrayList<>();
    CompletableFuture.allOf(call.future).whenComplete((r, e) -> ran.add("first " + Thread.currentThread().getName()));
    CompletableFuture<String> copy = call.future.copy();
    CompletableFuture.allOf(call.future).whenComplete((r, e) -> { // attached last, so run first
      holds.countDown();
      try {
        release.await(20, TimeUnit.SECONDS);
      } catch (InterruptedException interrupted) {
        Thread.currentThread().interrupt();
      }
      ran.add("held");
    });
    call.end(expired(), new Ender() {
      @Override
      public boolean mayRun() {
        return false;
      }

      @Override
      public void handOn(Functions combined, Functions callbacks) {
        callbacks.run(); // none is attached
        POOL.execute(combined::run);
        try {
          assertTrue(holds.await(5, TimeUnit.SECONDS));
        } catch (InterruptedException e) {
          throw new AssertionError(e);
        }
        FREE.handOn(combined, callbacks); // returns once a second thread has begun the rest
      }
    });
    await(() -> !ran.isEmpty() && copy.isDone(), "held up: " + ran);
    assertEquals(List.of("first author-future-test"), ran);
    release.countDown();
    await(() -> ran.size() == 2, "the held function did not end: " + ran);
  }

  @Test
  void aThreadThatMayRunFunctionsRunsThemAll() {
    Call call = new Call();
    List<String> ran = new ArrayList<>();
    attachments().forEach((name, attach) -> attach.apply(call.future, () -> ran.add(name + " on " + Thread.currentThread().getName())));
    call.end(answer("hello"), Ender.ALONE);
    String here = Thread.currentThread().getName();
    assertEquals(new TreeSet<>(attachments().keySet().stream().map(name -> name + " on " + here).toList()), new TreeSet<>(ran));
    assertEquals(attachments().size(), ran.size());
  }

  /** A transport that does not say what its thread may do still ends the call: a refusal, told before the caller has the future, as well as an answer. */
  @Test
  void anOutcomeToldWithoutItsThreadEndsTheCall() {
    for (Outcome outcome : List.of(new Outcome.Refused("no thread", null), answer("hello"))) {
      Call atOnce = new Call(outcome);
      assertTrue(atOnce.future.isDone(), "told before start returned: " + outcome);
      Call later = new Call();
      List<String> ran = new ArrayList<>();
      attachments().forEach((name, attach) -> attach.apply(later.future, () -> ran.add(name)));
      later.listener.onOutcome(outcome);
      assertEquals(attachments().size(), ran.size(), "ran: " + ran);
      assertEquals(result(later.future), result(atOnce.future));
      assertEquals(outcome instanceof Outcome.Refused, result(atOnce.future).startsWith("RpcTransportError: overloaded: "), result(atOnce.future));
    }
  }

  // ----- waiting -----

  /** The ways to end the future from outside. */
  private static Map<String, Consumer<CompletableFuture<String>>> ways() {
    Map<String, Consumer<CompletableFuture<String>>> all = new LinkedHashMap<>();
    all.put("complete", f -> f.complete("own"));
    all.put("completeExceptionally", f -> f.completeExceptionally(new IllegalStateException("own")));
    all.put("cancel", f -> f.cancel(true));
    all.put("completeAsync", f -> f.completeAsync(() -> "own"));
    all.put("completeAsync on an executor", f -> f.completeAsync(() -> "own", POOL));
    all.put("completeAsync that throws", f -> f.completeAsync(() -> {
      throw new IllegalStateException("own");
    }));
    all.put("orTimeout", f -> f.orTimeout(20, TimeUnit.MILLISECONDS));
    all.put("completeOnTimeout", f -> f.completeOnTimeout("own", 20, TimeUnit.MILLISECONDS));
    all.put("obtrudeValue", f -> f.obtrudeValue("own"));
    all.put("obtrudeException", f -> f.obtrudeException(new IllegalStateException("own")));
    return all;
  }

  private static Map<String, Callable<?>> waits(CompletableFuture<String> future) {
    Map<String, Callable<?>> all = new LinkedHashMap<>();
    all.put("get", future::get);
    all.put("get(30 s)", () -> future.get(30, TimeUnit.SECONDS));
    all.put("join", future::join);
    return all;
  }

  /** What each waiting method gives a thread that waited in it before {@code end}. */
  private static Map<String, String> woken(CompletableFuture<String> future, Runnable end) throws Exception {
    Map<String, CompletableFuture<String>> given = new LinkedHashMap<>();
    List<Thread> waiters = new ArrayList<>();
    waits(future).forEach((name, wait) -> {
      CompletableFuture<String> gave = new CompletableFuture<>();
      given.put(name, gave);
      Thread waiter = new Thread(() -> gave.complete(gives(wait)), name);
      waiter.setDaemon(true);
      waiter.start();
      waiters.add(waiter);
    });
    for (Thread waiter : waiters) {
      await(() -> waiter.getState() == Thread.State.WAITING || waiter.getState() == Thread.State.TIMED_WAITING, waiter.getName() + " does not wait");
    }
    end.run();
    Map<String, String> out = new LinkedHashMap<>();
    for (Map.Entry<String, CompletableFuture<String>> one : given.entrySet()) {
      out.put(one.getKey(), gives(() -> one.getValue().get(10, TimeUnit.SECONDS)));
    }
    return out;
  }

  @Test
  void aWaitingThreadWakesWithWhatAPlainFutureGives() throws Exception {
    for (Map.Entry<String, Consumer<CompletableFuture<String>>> way : ways().entrySet()) {
      Call call = new Call();
      CompletableFuture<String> plain = new CompletableFuture<>();
      assertEquals(woken(plain, () -> way.getValue().accept(plain)), woken(call.future, () -> way.getValue().accept(call.future)), way.getKey());
    }
    for (Ender thread : List.of(Ender.ALONE, FREE)) {
      Call answered = new Call();
      CompletableFuture<String> plain = new CompletableFuture<>();
      assertEquals(woken(plain, () -> plain.complete("hello")), woken(answered.future, () -> answered.end(answer("hello"), thread)));
      Call late = new Call();
      Map<String, String> given = woken(late.future, () -> late.end(expired(), thread));
      CompletableFuture<String> failed = new CompletableFuture<>();
      assertEquals(woken(failed, () -> failed.completeExceptionally(error(late.future))), given);
    }
  }

  private static Throwable error(CompletableFuture<?> failed) {
    AtomicReference<Throwable> out = new AtomicReference<>();
    failed.whenComplete((r, e) -> out.set(e));
    return out.get();
  }

  /** What waiting gives with no result yet, a thread interrupted before or while it waits, and afterwards. */
  private static List<String> unfinished(CompletableFuture<String> future) throws Exception {
    List<String> out = new ArrayList<>();
    out.add("get(0): " + gives(() -> future.get(0, TimeUnit.SECONDS)));
    out.add("get(-1): " + gives(() -> future.get(-1, TimeUnit.SECONDS)));
    long start = System.nanoTime();
    out.add("get(50 ms): " + gives(() -> future.get(50, TimeUnit.MILLISECONDS)));
    out.add("waited: " + (System.nanoTime() - start >= TimeUnit.MILLISECONDS.toNanos(50)));
    out.add("getNow: " + gives(() -> future.getNow("absent")));
    Map<String, Callable<?>> interruptible = waits(future);
    interruptible.remove("join");
    interruptible.put("get(0)", () -> future.get(0, TimeUnit.SECONDS));
    for (Map.Entry<String, Callable<?>> wait : interruptible.entrySet()) {
      out.add("interrupted before " + wait.getKey() + ": " + onThread(true, wait.getValue(), waiter -> {}));
    }
    interruptible.remove("get(0)");
    for (Map.Entry<String, Callable<?>> wait : interruptible.entrySet()) {
      out.add("interrupted in " + wait.getKey() + ": " + onThread(false, wait.getValue(), Thread::interrupt));
    }
    out.add("done: " + future.isDone());
    out.add("interrupted in join: " + onThread(false, future::join, waiter -> {
      waiter.interrupt();
      try {
        Thread.sleep(50);
      } catch (InterruptedException e) {
        throw new AssertionError(e);
      }
      out.add("join still waits: " + waiter.isAlive());
      future.complete("own");
    }));
    out.add("get(0) when done: " + gives(() -> future.get(0, TimeUnit.SECONDS)));
    for (Map.Entry<String, Callable<?>> wait : waits(future).entrySet()) {
      out.add("interrupted before " + wait.getKey() + " when done: " + onThread(true, wait.getValue(), waiter -> {}));
    }
    return out;
  }

  /** What {@code wait} gives on a thread of its own, and whether that thread is interrupted after; {@code meanwhile} acts once it waits. */
  private static String onThread(boolean interruptedBefore, Callable<?> wait, Consumer<Thread> meanwhile) throws Exception {
    AtomicReference<String> out = new AtomicReference<>();
    Thread waiter = new Thread(() -> {
      if (interruptedBefore) {
        Thread.currentThread().interrupt();
      }
      String gave = gives(wait);
      out.set(gave + ", flag=" + Thread.currentThread().isInterrupted());
    }, "waits");
    waiter.setDaemon(true);
    waiter.start();
    if (!interruptedBefore) {
      await(() -> waiter.getState() == Thread.State.WAITING || waiter.getState() == Thread.State.TIMED_WAITING, "the thread does not wait");
      meanwhile.accept(waiter);
    }
    waiter.join(10_000);
    assertFalse(waiter.isAlive(), "the thread still waits");
    return out.get();
  }

  @Test
  void interruptsAndElapsedTimesAreThoseOfAPlainFuture() throws Exception {
    assertEquals(unfinished(new CompletableFuture<>()), unfinished(new Call().future));
  }

  // ----- the outcome against the author -----

  private static final int ROUNDS = 4000;

  @Test
  void anOutcomeAgainstACancelRunsEachCallbackOnceWithWhatTheFutureHolds() throws Exception {
    race(f -> f.cancel(true), "CancellationException");
  }

  @Test
  void anOutcomeAgainstACompletionWithNullRunsEachCallbackOnceWithWhatTheFutureHolds() throws Exception {
    race(f -> f.complete(null), "value null");
  }

  private static void race(Consumer<CompletableFuture<String>> own, String owns) throws Exception {
    CyclicBarrier together = new CyclicBarrier(3);
    int won = 0;
    for (int round = 0; round < ROUNDS; round++) {
      Call call = new Call();
      Ender thread = round % 2 == 0 ? Ender.ALONE : FREE;
      Outcome outcome = round % 4 < 2 ? answer("hello") : expired();
      long wait = round % 50 * 1000L; // the author comes at any moment of the ending
      String[] names = {"whenComplete", "copy", "allOf", "attached meanwhile", "copy meanwhile"};
      List<List<String>> saw = new ArrayList<>();
      for (int i = 0; i < names.length; i++) {
        saw.add(new CopyOnWriteArrayList<>());
      }
      call.future.whenComplete((r, e) -> saw.get(0).add(result(r, e)));
      call.future.copy().whenComplete((r, e) -> saw.get(1).add(result(r, e)));
      CompletableFuture.allOf(call.future).whenComplete((r, e) -> saw.get(2).add(e == null ? "a value" : result(r, e)));
      CompletableFuture<Void> outcomes = CompletableFuture.runAsync(() -> {
        meet(together);
        call.end(outcome, thread);
      }, POOL);
      CompletableFuture<Void> authors = CompletableFuture.runAsync(() -> {
        meet(together);
        long from = System.nanoTime() + wait;
        while (System.nanoTime() - from < 0) {
          Thread.onSpinWait();
        }
        own.accept(call.future);
      }, POOL);
      meet(together);
      call.future.whenComplete((r, e) -> saw.get(3).add(result(r, e)));
      call.future.copy().whenComplete((r, e) -> saw.get(4).add(result(r, e)));
      outcomes.get(10, TimeUnit.SECONDS);
      authors.get(10, TimeUnit.SECONDS);
      int number = round;
      await(() -> saw.stream().noneMatch(List::isEmpty), "round " + number + ": a callback did not run: " + saw);
      String holds = result(call.future);
      won += holds.equals(owns) ? 1 : 0;
      for (int i = 0; i < names.length; i++) {
        String expected = i == 2 && holds.startsWith("value") ? "a value" : holds;
        assertEquals(List.of(expected), saw.get(i), "round " + round + ", " + names[i] + ", the future holds " + holds);
      }
    }
    System.out.println("AUTHOR-FUTURE race against " + owns + ": the author won " + won + " of " + ROUNDS);
    assertTrue(won > 0 && won < ROUNDS, "no race: the author won " + won + " of " + ROUNDS);
  }

  private static void meet(CyclicBarrier together) {
    try {
      together.await(10, TimeUnit.SECONDS);
    } catch (Exception e) {
      throw new AssertionError(e);
    }
  }

  // ----- attaching -----

  /** One attaching method: given the future, a second stage and an executor, what it returns. Functions note what they are given. */
  private interface Attach {
    CompletionStage<?> to(CompletableFuture<String> f, CompletionStage<String> other, List<String> log);
  }

  private static <T> T noted(List<String> log, T value, String given) {
    log.add(given);
    return value;
  }

  private static CompletableFuture<String> composed(List<String> log, Object given) {
    log.add(String.valueOf(given));
    return CompletableFuture.completedFuture("composed");
  }

  private static String given(Object value, Throwable e) {
    return value + "/" + (e == null ? null : failure(e));
  }

  /** Every method of {@link CompletionStage} that attaches, by name and number of parameters. */
  private static Map<String, Attach> attaching() {
    Map<String, Attach> all = new LinkedHashMap<>();
    all.put("thenApply/1", (f, o, log) -> f.thenApply(v -> noted(log, "applied", v)));
    all.put("thenApplyAsync/1", (f, o, log) -> f.thenApplyAsync(v -> noted(log, "applied", v)));
    all.put("thenApplyAsync/2", (f, o, log) -> f.thenApplyAsync(v -> noted(log, "applied", v), POOL));
    all.put("thenAccept/1", (f, o, log) -> f.thenAccept(log::add));
    all.put("thenAcceptAsync/1", (f, o, log) -> f.thenAcceptAsync(log::add));
    all.put("thenAcceptAsync/2", (f, o, log) -> f.thenAcceptAsync(log::add, POOL));
    all.put("thenRun/1", (f, o, log) -> f.thenRun(() -> log.add("ran")));
    all.put("thenRunAsync/1", (f, o, log) -> f.thenRunAsync(() -> log.add("ran")));
    all.put("thenRunAsync/2", (f, o, log) -> f.thenRunAsync(() -> log.add("ran"), POOL));
    all.put("thenCombine/2", (f, o, log) -> f.thenCombine(o, (v, w) -> noted(log, "both", v + w)));
    all.put("thenCombineAsync/2", (f, o, log) -> f.thenCombineAsync(o, (v, w) -> noted(log, "both", v + w)));
    all.put("thenCombineAsync/3", (f, o, log) -> f.thenCombineAsync(o, (v, w) -> noted(log, "both", v + w), POOL));
    all.put("thenAcceptBoth/2", (f, o, log) -> f.thenAcceptBoth(o, (v, w) -> log.add(v + w)));
    all.put("thenAcceptBothAsync/2", (f, o, log) -> f.thenAcceptBothAsync(o, (v, w) -> log.add(v + w)));
    all.put("thenAcceptBothAsync/3", (f, o, log) -> f.thenAcceptBothAsync(o, (v, w) -> log.add(v + w), POOL));
    all.put("runAfterBoth/2", (f, o, log) -> f.runAfterBoth(o, () -> log.add("ran")));
    all.put("runAfterBothAsync/2", (f, o, log) -> f.runAfterBothAsync(o, () -> log.add("ran")));
    all.put("runAfterBothAsync/3", (f, o, log) -> f.runAfterBothAsync(o, () -> log.add("ran"), POOL));
    all.put("applyToEither/2", (f, o, log) -> f.applyToEither(never(o), v -> noted(log, "either", v)));
    all.put("applyToEitherAsync/2", (f, o, log) -> f.applyToEitherAsync(never(o), v -> noted(log, "either", v)));
    all.put("applyToEitherAsync/3", (f, o, log) -> f.applyToEitherAsync(never(o), v -> noted(log, "either", v), POOL));
    all.put("acceptEither/2", (f, o, log) -> f.acceptEither(never(o), log::add));
    all.put("acceptEitherAsync/2", (f, o, log) -> f.acceptEitherAsync(never(o), log::add));
    all.put("acceptEitherAsync/3", (f, o, log) -> f.acceptEitherAsync(never(o), log::add, POOL));
    all.put("runAfterEither/2", (f, o, log) -> f.runAfterEither(never(o), () -> log.add("ran")));
    all.put("runAfterEitherAsync/2", (f, o, log) -> f.runAfterEitherAsync(never(o), () -> log.add("ran")));
    all.put("runAfterEitherAsync/3", (f, o, log) -> f.runAfterEitherAsync(never(o), () -> log.add("ran"), POOL));
    all.put("thenCompose/1", (f, o, log) -> f.thenCompose(v -> composed(log, v)));
    all.put("thenComposeAsync/1", (f, o, log) -> f.thenComposeAsync(v -> composed(log, v)));
    all.put("thenComposeAsync/2", (f, o, log) -> f.thenComposeAsync(v -> composed(log, v), POOL));
    all.put("handle/1", (f, o, log) -> f.handle((v, e) -> noted(log, "handled", given(v, e))));
    all.put("handleAsync/1", (f, o, log) -> f.handleAsync((v, e) -> noted(log, "handled", given(v, e))));
    all.put("handleAsync/2", (f, o, log) -> f.handleAsync((v, e) -> noted(log, "handled", given(v, e)), POOL));
    all.put("whenComplete/1", (f, o, log) -> f.whenComplete((v, e) -> log.add(given(v, e))));
    all.put("whenCompleteAsync/1", (f, o, log) -> f.whenCompleteAsync((v, e) -> log.add(given(v, e))));
    all.put("whenCompleteAsync/2", (f, o, log) -> f.whenCompleteAsync((v, e) -> log.add(given(v, e)), POOL));
    all.put("exceptionally/1", (f, o, log) -> f.exceptionally(e -> noted(log, "rescued", failure(e))));
    all.put("exceptionallyAsync/1", (f, o, log) -> f.exceptionallyAsync(e -> noted(log, "rescued", failure(e))));
    all.put("exceptionallyAsync/2", (f, o, log) -> f.exceptionallyAsync(e -> noted(log, "rescued", failure(e)), POOL));
    all.put("exceptionallyCompose/1", (f, o, log) -> f.exceptionallyCompose(e -> composed(log, failure(e))));
    all.put("exceptionallyComposeAsync/1", (f, o, log) -> f.exceptionallyComposeAsync(e -> composed(log, failure(e))));
    all.put("exceptionallyComposeAsync/2", (f, o, log) -> f.exceptionallyComposeAsync(e -> composed(log, failure(e)), POOL));
    return all;
  }

  /** For the methods that take either of two: a second stage of the same kind that never ends. */
  private static CompletionStage<String> never(CompletionStage<String> other) {
    return other instanceof AuthorFuture ? new Call().future : new CompletableFuture<>();
  }

  @Test
  void everyMethodThatAttachesIsInTheTable() {
    TreeSet<String> methods = new TreeSet<>();
    for (Method method : CompletionStage.class.getMethods()) {
      if (!method.getName().equals("toCompletableFuture")) {
        methods.add(method.getName() + "/" + method.getParameterCount());
      }
    }
    assertEquals(methods, new TreeSet<>(attaching().keySet()));
  }

  @Test
  void whatIsAttachedGivesWhatItGivesOnAPlainFuture() throws Exception {
    List<String> different = new ArrayList<>();
    int compared = 0;
    for (String end : List.of("value", "error", "cancel")) {
      for (boolean before : new boolean[] {true, false}) {
        for (boolean both : new boolean[] {false, true}) { // the second stage is an author's future as well
          for (Map.Entry<String, Attach> attach : attaching().entrySet()) {
            Call call = new Call();
            Call second = new Call();
            second.end(answer("+other"), Ender.ALONE);
            CompletionStage<String> other = both ? second.future : CompletableFuture.completedFuture("+other");
            String authors = attached(call.future, other, attach.getValue(), before, () -> {
              if (end.equals("cancel")) {
                call.future.cancel(true);
              } else {
                call.end(end.equals("value") ? answer("hello") : expired(), FREE);
              }
            });
            CompletableFuture<String> plain = new CompletableFuture<>();
            String plains = attached(plain, CompletableFuture.completedFuture("+other"), attach.getValue(), before, () -> {
              if (end.equals("cancel")) {
                plain.cancel(true);
              } else if (end.equals("value")) {
                plain.complete("hello");
              } else {
                plain.completeExceptionally(error(call.future));
              }
            });
            compared++;
            if (!authors.equals(plains)) {
              different.add(attach.getKey() + " " + end + " before=" + before + " both=" + both + ": " + authors + " and not " + plains);
            }
          }
        }
      }
    }
    assertEquals(List.of(), different);
    assertEquals(attaching().size() * 12, compared);
  }

  private static String attached(CompletableFuture<String> future, CompletionStage<String> other, Attach attach, boolean before, Runnable end) throws Exception {
    List<String> log = new CopyOnWriteArrayList<>();
    CompletableFuture<?> stage = null;
    if (before) {
      stage = attach.to(future, other, log).toCompletableFuture();
      assertFalse(stage.isDone());
    }
    end.run();
    if (!before) {
      stage = attach.to(future, other, log).toCompletableFuture();
    }
    CompletableFuture<?> made = stage;
    await(made::isDone, "the stage did not end");
    return gives(made::join) + ", cancelled=" + made.isCancelled() + ", failed=" + made.isCompletedExceptionally() + ", given " + log;
  }

  /** A stage is a future of its own, and ending it does not end the call. */
  @Test
  void endingAStageLeavesTheCallAlone() {
    Call call = new Call();
    CompletableFuture<String> stage = call.future.thenApply(v -> v);
    assertSame(CompletableFuture.class, stage.getClass());
    stage.cancel(true);
    assertFalse(call.future.isDone());
    assertTrue(call.end(answer("hello"), Ender.ALONE));
    assertEquals("hello", call.future.join());
  }
}
