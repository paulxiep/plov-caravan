package caravan.rpc;

import fixtures.conformance.Conformance;
import java.io.IOException;
import java.lang.reflect.Method;
import java.time.Duration;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Queue;
import java.util.Set;
import java.util.concurrent.Callable;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CompletionException;
import java.util.concurrent.ConcurrentLinkedQueue;
import java.util.concurrent.ConcurrentSkipListSet;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.function.BooleanSupplier;

/**
 * Remote calls that wait behind one long call, so that each of them ends at its deadline, and the
 * application's functions that hold threads meanwhile. The threads that run callbacks are shared by
 * the whole JVM, so what uses this runs in a JVM of its own ({@link #facts}): {@link
 * HeldCallbacksMain} and {@link OverloadMain}. It prints one line of facts, and the test asserts on them.
 */
final class HeldCalls implements AutoCloseable {
  /** A future or a waiting thread, when it should have ended, and when it had. */
  private static final class Watched {
    final String name;
    final CompletableFuture<?> future;
    final long due;
    volatile long endedAt;

    Watched(String name, CompletableFuture<?> future, long due) {
      this.name = name;
      this.future = future;
      this.due = due;
    }

    /** How late it ended; if it has not ended, how late it is by now. */
    long lateMs() {
      long at = endedAt;
      return TimeUnit.NANOSECONDS.toMillis((at == 0 ? System.nanoTime() : at) - due);
    }
  }

  /** The thread that makes the calls and attaches the functions. */
  private final Thread maker = Thread.currentThread();
  final RawPeer silent = new RawPeer(RawPeer.stall());
  final RawPeer answering = new RawPeer(RawPeer.reply(RawPeer.ok200("{\"ok\":true,\"result\":null}")));
  final Caravan rpc = Caravan.inProcess().maxCallsInFlight(1);
  /** The functions that have begun, and those that have ended. */
  final AtomicInteger begun = new AtomicInteger();
  final AtomicInteger ended = new AtomicInteger();
  private final Conformance client = rpc.client(Conformance.WAGON, options(silent));
  private final List<AtomicInteger> runs = new ArrayList<>();
  private final Set<String> threads = new ConcurrentSkipListSet<>();
  private final Queue<Watched> watched = new ConcurrentLinkedQueue<>();
  private final CountDownLatch functionsMayEnd = new CountDownLatch(1);
  private final CountDownLatch carriersAreFree = new CountDownLatch(1);
  private final CompletableFuture<Void> first;
  private volatile boolean closed;
  private volatile long longestPause;

  /** Makes the long call, which takes the only slot. */
  HeldCalls() throws Exception {
    first = client.ping(CallContext.background(), Conformance.PingArgs.of());
    if (!silent.gotRequest.await(10, TimeUnit.SECONDS)) {
      throw new AssertionError("the long call did not start");
    }
    Thread watcher = new Thread(this::watch, "watcher");
    watcher.setDaemon(true);
    watcher.setPriority(Thread.MAX_PRIORITY);
    watcher.start();
  }

  static ClientOptions options(RawPeer peer) {
    return ClientOptions.defaults().withUrl(peer.url()).withToken("t").withTimeout(Duration.ofSeconds(60));
  }

  static long inMs(long ms) {
    return System.nanoTime() + TimeUnit.MILLISECONDS.toNanos(ms);
  }

  static boolean await(BooleanSupplier condition, long ms) throws InterruptedException {
    long until = inMs(ms);
    while (!condition.getAsBoolean()) {
      if (System.nanoTime() - until > 0) {
        return false;
      }
      Thread.sleep(1);
    }
    return true;
  }

  /**
   * Where the JVM has virtual threads: two of them compute until {@link #freeTheCarriers()}, one for
   * each of the two carriers the JVM was started with, so no other virtual thread runs.
   */
  void computeOnEveryCarrier() throws Exception {
    if (Runtime.version().feature() < 21) {
      return;
    }
    Method start = Thread.class.getMethod("startVirtualThread", Runnable.class);
    CountDownLatch computing = new CountDownLatch(2);
    Runnable compute = () -> {
      computing.countDown();
      while (carriersAreFree.getCount() > 0) {
        Thread.onSpinWait();
      }
    };
    start.invoke(null, compute);
    start.invoke(null, compute);
    if (!computing.await(5, TimeUnit.SECONDS)) {
      throw new AssertionError("the carriers are not both computing");
    }
  }

  void freeTheCarriers() {
    carriersAreFree.countDown();
  }

  /** A call that waits for the slot and ends at {@code due}, on {@link System#nanoTime()}. */
  CompletableFuture<Void> call(long due) {
    return client.ping(CallContext.background().withTimeout(Duration.ofNanos(Math.max(1, due - System.nanoTime()))), Conformance.PingArgs.of());
  }

  /** One more function of the application, which holds its thread until {@link #release()}. */
  Runnable holding() {
    return counted(() -> {
      try {
        functionsMayEnd.await(60, TimeUnit.SECONDS);
      } catch (InterruptedException e) {
        Thread.currentThread().interrupt();
      }
    });
  }

  /**
   * One more function of the application: counted, and its thread's name kept without the number. A function attached to a
   * call that has ended runs at once, on the thread that attaches it: then the calls were made too slowly for the case, and
   * the JVM ends here and says so. Otherwise the function would hold the only thread that can let it go.
   */
  Runnable counted(Runnable work) {
    AtomicInteger ran = new AtomicInteger();
    runs.add(ran);
    return () -> {
      if (Thread.currentThread() == maker) {
        System.out.println("the calls were made too slowly for this case: one had ended before its function was attached");
        System.out.flush();
        Runtime.getRuntime().halt(3);
      }
      ran.incrementAndGet();
      threads.add(Thread.currentThread().getName().replaceAll("\\d+$", "N"));
      begun.incrementAndGet();
      work.run();
      ended.incrementAndGet();
    };
  }

  int functions() {
    return runs.size();
  }

  /** Lets every function end, and the carriers go. */
  void release() {
    functionsMayEnd.countDown();
    freeTheCarriers();
  }

  /** Whether every function has ended within {@code ms} and, a moment later, still ran only once. */
  boolean eachRanOnce(long ms) throws InterruptedException {
    if (!await(() -> ended.get() >= functions(), ms)) {
      return false;
    }
    Thread.sleep(200);
    return runs.stream().allMatch(ran -> ran.get() == 1);
  }

  /** The threads the functions ran on. */
  String threads() {
    return String.join(",", threads);
  }

  // ----- when things end -----

  private void watch() {
    long last = System.nanoTime();
    while (!closed) {
      long now = System.nanoTime();
      longestPause = Math.max(longestPause, now - last);
      last = now;
      for (Watched one : watched) {
        if (one.endedAt == 0 && one.future.isDone()) {
          one.endedAt = System.nanoTime();
        }
      }
      try {
        Thread.sleep(1);
      } catch (InterruptedException e) {
        return;
      }
    }
  }

  /** The longest the watching thread, which sleeps a millisecond at a time, was kept from looking: how much of a delay is the machine's. */
  long longestPauseMs() {
    return TimeUnit.NANOSECONDS.toMillis(longestPause);
  }

  /** Notes when {@code future} ends. Nothing is attached to it. */
  void watch(String name, CompletableFuture<?> future, long due) {
    watched.add(new Watched(name, future, due));
  }

  /** Has a thread wait as {@code waits} says, and notes when it goes on; returns once it waits. */
  void watchWaiter(String name, Callable<?> waits, long due) throws InterruptedException {
    CompletableFuture<Void> wentOn = new CompletableFuture<>();
    Thread waiter = new Thread(() -> {
      try {
        waits.call();
        wentOn.complete(null);
      } catch (Exception e) {
        wentOn.completeExceptionally(e);
      }
    }, "waiter");
    waiter.setDaemon(true);
    waiter.start();
    if (!await(() -> waiter.getState() == Thread.State.WAITING || waiter.getState() == Thread.State.TIMED_WAITING, 5000)) {
      throw new AssertionError(name + " does not wait");
    }
    watch(name, wentOn, due);
  }

  /** Waits until everything watched under a name that begins with {@code prefix} has ended, at most {@code ms}. */
  void awaitEnded(String prefix, long ms) throws InterruptedException {
    await(() -> watched.stream().filter(w -> w.name.startsWith(prefix)).allMatch(w -> w.endedAt != 0), ms);
  }

  /** The most milliseconds anything watched under {@code prefix} was late. */
  long latest(String prefix) {
    return watched.stream().filter(w -> w.name.startsWith(prefix)).mapToLong(Watched::lateMs).max().orElseThrow();
  }

  /** The least; below zero for one that ended before its time. */
  long earliest(String prefix) {
    return watched.stream().filter(w -> w.name.startsWith(prefix)).mapToLong(Watched::lateMs).min().orElseThrow();
  }

  /** Each one watched under {@code prefix}: how many milliseconds late it was, or that it does not show the timeout. */
  String each(String prefix) {
    List<String> out = new ArrayList<>();
    for (Watched one : watched) {
      if (one.name.startsWith(prefix)) {
        out.add(one.name.substring(prefix.length()) + ":" + (one.endedAt == 0 ? "not-ended" : showsTheTimeout(one.future) ? one.lateMs() : "wrong"));
      }
    }
    return String.join(",", out);
  }

  boolean allShowTheTimeout() {
    return watched.stream().allMatch(w -> showsTheTimeout(w.future));
  }

  static boolean showsTheTimeout(CompletableFuture<?> future) {
    if (!future.isDone() || !future.isCompletedExceptionally()) {
      return false;
    }
    try {
      future.join();
      return false;
    } catch (CompletionException e) {
      return isTheTimeout(e);
    }
  }

  static boolean isTheTimeout(Throwable e) {
    Throwable failure = RpcError.unwrap(e);
    return failure instanceof RpcTransportError && ((RpcTransportError) failure).timedOut();
  }

  @Override
  public void close() throws IOException {
    release();
    closed = true;
    first.cancel(true);
    silent.close();
    answering.close();
  }

  // ----- between the two JVMs -----

  /** Prints {@code facts} on one line; no value has a space. */
  static void print(Map<String, Object> facts) {
    StringBuilder line = new StringBuilder("FACTS jdk=" + Runtime.version().feature());
    facts.forEach((name, value) -> line.append(' ').append(name).append('=').append(value));
    System.out.println(line);
    System.out.flush();
  }

  /** Runs {@code main} with {@code mode} in a fresh JVM with two processors and, where there are virtual threads, two carriers. */
  static Map<String, String> facts(Class<?> main, String mode) throws Exception {
    return facts(main, mode, 2);
  }

  /** The same with {@code processors} of them, and as many carriers. */
  static Map<String, String> facts(Class<?> main, String mode, int processors) throws Exception {
    List<String> options = new ArrayList<>(List.of("-XX:ActiveProcessorCount=" + processors));
    if (Runtime.version().feature() >= 21) {
      options.add("-Djdk.virtualThreadScheduler.parallelism=" + processors);
    }
    try (ChildJvm child = ChildJvm.start(options, main, List.of(mode), Map.of())) {
      String line = child.await(l -> l.startsWith("FACTS "), 60);
      System.out.println(line.replaceFirst("FACTS", "FACTS " + main.getSimpleName() + " " + mode) + " tookMs=" + child.elapsed());
      Map<String, String> facts = new LinkedHashMap<>();
      for (String fact : line.split(" ")) {
        int at = fact.indexOf('=');
        if (at > 0) {
          facts.put(fact.substring(0, at), fact.substring(at + 1));
        }
      }
      return facts;
    }
  }
}
