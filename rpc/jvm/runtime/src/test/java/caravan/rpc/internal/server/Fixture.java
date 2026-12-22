package caravan.rpc.internal.server;

import caravan.rpc.CallContext;
import caravan.rpc.Caravan;
import caravan.rpc.internal.dispatch.Dispatcher;
import caravan.rpc.internal.dispatch.Routes;
import fixtures.conformance.Conformance;
import java.net.InetAddress;
import java.net.InetSocketAddress;
import java.time.Duration;
import java.util.Arrays;
import java.util.List;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CompletionStage;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;

/**
 * What the server tests share: the reference interface served by a provider that counts its runs,
 * the dispatcher's options over it, short limits that keep the timing tests quick (head 2 s, body 3
 * s, stall 1 s, write 2 s, discard 1 s, close wait 1 s) and the requests the tests send.
 */
final class Fixture {
  static final String TOKEN = "listener-token";
  static final long LIMIT = 64 * 1024;
  static final String IDENTITY = Conformance.WAGON.identity();
  static final InetSocketAddress LOOPBACK = new InetSocketAddress(InetAddress.getLoopbackAddress(), 0);
  /** The short limits of the timing tests, with 4 workers. */
  static final ListenerLimits PROBE = ListenerLimits.defaults()
      .withHead(Duration.ofMillis(2000))
      .withBodyTotal(Duration.ofMillis(3000))
      .withBodyStall(Duration.ofMillis(1000))
      .withWriteTotal(Duration.ofMillis(2000))
      .withDiscard(Duration.ofMillis(1000), 16L << 20)
      .withCloseWait(Duration.ofMillis(1000))
      .withWorkers(4);

  /** The reference provider: counts its runs; {@code async_echo} answers after its delay; {@code echo_bytes} of nothing answers {@link #BIG}. */
  static final class Provider implements Conformance.Provider {
    static final byte[] BIG = new byte[8 << 20];
    /** The {@code async_echo} text the provider fails with an undeclared exception, which is reported. */
    static final String REPORTED = "fail-and-report";
    /** What an {@code async_echo} text begins with to run, on the thread that calls the provider, what {@link #acts} holds for it. */
    static final String ACTING = "acting-";
    /** What an {@code async_echo} text begins with to be answered when its {@link #gate} is opened, and not before. */
    static final String GATED = "gated-";

    final AtomicInteger runs = new AtomicInteger();
    /** The {@code async_echo} texts, in the order their calls started. */
    final List<String> started = new CopyOnWriteArrayList<>();
    private final ConcurrentHashMap<String, CompletableFuture<Void>> gates = new ConcurrentHashMap<>();
    /** What a call {@code acting-name} does on the listener's own thread, by its name; it is answered when that returns. */
    final ConcurrentHashMap<String, Runnable> acts = new ConcurrentHashMap<>();

    /** The gate that holds the call {@code gated-name}: completing it lets the call be answered. */
    CompletableFuture<Void> gate(String name) {
      return gates.computeIfAbsent(name, n -> new CompletableFuture<>());
    }

    @Override
    public CompletionStage<String> asyncEcho(CallContext ctx, Conformance.AsyncEchoInput args) {
      runs.incrementAndGet();
      started.add(args.text());
      if (args.text().startsWith(ACTING)) {
        acts.get(args.text().substring(ACTING.length())).run();
        return CompletableFuture.completedFuture(args.text());
      }
      if (args.text().startsWith(GATED)) {
        return gate(args.text().substring(GATED.length())).thenApply(open -> args.text());
      }
      if (args.text().equals(REPORTED)) {
        return CompletableFuture.failedFuture(new IllegalStateException("an undeclared failure, for the reporter"));
      }
      if (args.delayMs() <= 0) {
        return CompletableFuture.completedFuture(args.text());
      }
      return CompletableFuture.supplyAsync(args::text, CompletableFuture.delayedExecutor(args.delayMs(), TimeUnit.MILLISECONDS));
    }

    @Override
    public CompletionStage<byte[]> echoBytes(CallContext ctx, Conformance.EchoBytesInput args) {
      runs.incrementAndGet();
      return CompletableFuture.completedFuture(args.data().length == 0 ? BIG : args.data());
    }

    @Override
    public CompletionStage<Conformance.EchoCollections> echoCollections(CallContext ctx, Conformance.EchoCollectionsInput args) {
      return CompletableFuture.failedFuture(new UnsupportedOperationException("not used here"));
    }

    @Override
    public CompletionStage<Conformance.EchoOptional> echoOptional(CallContext ctx, Conformance.EchoOptionalInput args) {
      return CompletableFuture.failedFuture(new UnsupportedOperationException("not used here"));
    }

    @Override
    public CompletionStage<Conformance.EchoScalars> echoScalars(CallContext ctx, Conformance.EchoScalarsInput args) {
      return CompletableFuture.failedFuture(new UnsupportedOperationException("not used here"));
    }

    @Override
    public CompletionStage<Conformance.TraceReport> echoTrace(CallContext ctx, Conformance.EchoTraceInput args) {
      return CompletableFuture.failedFuture(new UnsupportedOperationException("not used here"));
    }

    @Override
    public CompletionStage<String> failLogical(CallContext ctx, Conformance.FailLogicalInput args) {
      return CompletableFuture.failedFuture(new UnsupportedOperationException("not used here"));
    }

    @Override
    public CompletionStage<Void> ping(CallContext ctx, Conformance.PingInput args) {
      runs.incrementAndGet();
      return CompletableFuture.completedFuture(null);
    }
  }

  final Provider provider = new Provider();
  final List<Throwable> reports = new CopyOnWriteArrayList<>();
  final AtomicInteger owned = new AtomicInteger();
  final AtomicInteger released = new AtomicInteger();
  private final Dispatcher.Options options;

  Fixture() {
    this(null);
  }

  /** With {@code reportsExecutor} running the reporter, or the dispatcher's own reporting thread when null. */
  Fixture(java.util.concurrent.Executor reportsExecutor) {
    Caravan runtime = Caravan.inProcess();
    runtime.provide(Conformance.WAGON, provider);
    List<Dispatcher.Served> served = List.of(new Dispatcher.Served(Routes.of(runtime, Conformance.WAGON), null));
    options = reportsExecutor == null
        ? new Dispatcher.Options(served, "bearer", TOKEN, LIMIT, () -> true, reports::add)
        : new Dispatcher.Options(served, "bearer", TOKEN, LIMIT, () -> true, reports::add, reportsExecutor);
  }

  Dispatcher.Options options() {
    return options;
  }

  /** An ownership that counts its beginnings and ends. */
  Ownership ownership() {
    return () -> {
      owned.incrementAndGet();
      return released::incrementAndGet;
    };
  }

  /** A listener on loopback with {@code limits}, serving. */
  Listener listen(ListenerLimits limits) throws java.io.IOException {
    Listener l = Listener.start(LOOPBACK, options, limits, ownership());
    l.serve();
    return l;
  }

  /** A listener on loopback with {@code limits} and its deadlines on {@code timer}, serving. */
  Listener listen(ListenerLimits limits, DeadlineTimer timer) throws java.io.IOException {
    Listener l = Listener.start(LOOPBACK, options, limits, ownership(), timer);
    l.serve();
    return l;
  }

  // ----- requests -----

  static String head(String method, String path, String token, String identity, String extra) {
    return method + " " + path + " HTTP/1.1\r\nHost: x\r\nX-Caravan-Rpc-Version: 2\r\nX-Caravan-Rpc-Interface: " + identity + "\r\n"
        + (token != null ? "Authorization: Bearer " + token + "\r\n" : "") + "Content-Type: application/json\r\n" + extra + "\r\n";
  }

  /** A whole call of {@code method} with {@code args} (a JSON object). */
  static String call(String method, String token, String args) {
    String body = "{\"args\":" + args + "}";
    return head("POST", "/_caravan/rpc/Conformance/" + method, token, IDENTITY, "Content-Length: " + body.length() + "\r\n") + body;
  }

  static String ping(String token) {
    return call("ping", token, "{}");
  }

  /** A call to {@code async_echo} that its provider answers after {@code delayMs}. */
  static String held(long delayMs) {
    return call("async_echo", TOKEN, "{\"text\":\"held\",\"delay_ms\":" + delayMs + "}");
  }

  /** A call to {@code async_echo} that its provider answers when the gate of {@code gated-name} is opened ({@link Provider#gate}). */
  static String gated(String name) {
    return call("async_echo", TOKEN, "{\"text\":\"" + Provider.GATED + name + "\",\"delay_ms\":0}");
  }

  /** A call to {@code async_echo} whose provider runs what {@link Provider#acts} holds for {@code name}, on the listener's thread. */
  static String acting(String name) {
    return call("async_echo", TOKEN, "{\"text\":\"" + Provider.ACTING + name + "\",\"delay_ms\":0}");
  }

  static final String HEALTH = "GET /_caravan/health HTTP/1.1\r\nHost: x\r\n\r\n";

  static byte[] zeros(int n) {
    byte[] b = new byte[n];
    Arrays.fill(b, (byte) '0');
    return b;
  }

  static long ms(long fromNanos, long toNanos) {
    return toNanos < 0 ? -1 : (toNanos - fromNanos) / 1_000_000;
  }

  static long since(long fromNanos) {
    return (System.nanoTime() - fromNanos) / 1_000_000;
  }

  static void sleep(long ms) {
    try {
      Thread.sleep(ms);
    } catch (InterruptedException e) {
      Thread.currentThread().interrupt();
      throw new AssertionError(e);
    }
  }

  static boolean waitFor(java.util.function.BooleanSupplier condition, long ms) {
    long t = System.nanoTime();
    while (!condition.getAsBoolean() && since(t) < ms) {
      sleep(2);
    }
    return condition.getAsBoolean();
  }

  /** "connections=… threads=… workersBusy=… waiting=… held=… socketClosed=…" */
  static String state(Listener l) {
    return "connections=" + l.connectionCount() + " threads=" + l.threadsRunning() + " workersBusy=" + l.workersBusy() + " waiting=" + l.waitingCount()
        + " held=" + l.heldCount() + " socketClosed=" + l.socketClosed();
  }

  static int jdk() {
    return Runtime.version().feature();
  }
}
