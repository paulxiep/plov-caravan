package caravan.rpc.internal.client;

import caravan.rpc.CallContext;
import caravan.rpc.internal.http.AttemptObserver;
import caravan.rpc.internal.http.Exchange;
import caravan.rpc.internal.http.HttpField;
import caravan.rpc.internal.http.HttpTransport;
import caravan.rpc.internal.http.Outcome;
import caravan.rpc.internal.http.Request;
import caravan.rpc.internal.http.Transport;
import caravan.rpc.internal.wire.Wire;
import java.net.URI;
import java.time.Duration;
import java.time.Instant;
import java.util.ArrayList;
import java.util.List;
import java.util.Objects;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CompletionException;
import java.util.concurrent.Executor;
import java.util.concurrent.Future;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.function.Supplier;

/**
 * One call over the wire: one exchange of the transport, and the future the author receives.
 *
 * <p>The author's future is this class's own object, not a stage derived from an inner one. The
 * transport delivers the exchange's one outcome on a thread of its own (never its timer thread);
 * the outcome is decoded there and the future completed there, so the author's callbacks run on it
 * and hold no thread another call needs.
 *
 * <p>Ending the future from outside aborts the exchange first, before the future completes and so
 * before any dependent action runs. Every way {@code CompletableFuture} offers to complete a
 * future from outside ends in one of five methods this class overrides ({@code complete}, {@code
 * completeExceptionally}, {@code cancel}, {@code obtrudeValue}, {@code obtrudeException}): {@code
 * completeAsync}, which the JDK completes by an internal path, is overridden to complete through
 * {@code complete}, and {@code orTimeout} and {@code completeOnTimeout} complete through {@code
 * completeExceptionally} and {@code complete}. A test lists the JDK's methods and fails on one it
 * does not know. A stage derived from the future is a plain {@code CompletableFuture}, and ending it
 * stops nothing.
 */
public final class RemoteCall {
  private RemoteCall() {}

  /**
   * Where and how to send: the peer's base address, its bearer token (none when null or empty), the
   * client's timeout, and the attempt observer (none when null).
   */
  public record Target(URI peer, String url, String token, long timeoutMs, AttemptObserver observer) {}

  /**
   * Starts the call and returns the author's future at once. {@code body} is the request body,
   * already encoded, and is the call's own. {@code startedNanos} is when the author made the call,
   * on {@link System#nanoTime()}: the client's timeout runs from then.
   */
  public static <R> CompletableFuture<R> start(
      Transport transport, Answers.Call call, String identity, Target target, CallContext ctx, byte[] body, long startedNanos) {
    String path = Wire.RPC_PREFIX + call.codec().description().name() + "/" + call.method().name();
    return begin(transport, call, path, identity, target, ctx, body, startedNanos);
  }

  private static <R> CompletableFuture<R> begin(
      Transport transport, Answers.Call call, String path, String identity, Target target, CallContext ctx, byte[] body, long startedNanos) {
    Answers.Deadline limit = deadline(startedNanos, target.timeoutMs(), ctx);
    List<HttpField> headers = new ArrayList<>();
    headers.add(new HttpField("Content-Type", "application/json"));
    headers.add(new HttpField(Wire.HEADER_VERSION, Wire.WIRE_VERSION));
    headers.add(new HttpField(Wire.HEADER_INTERFACE, identity));
    if (target.token() != null && !target.token().isEmpty()) {
      headers.add(new HttpField("Authorization", "Bearer " + target.token()));
    }
    if (!ctx.traceparent().isEmpty()) {
      headers.add(new HttpField("traceparent", ctx.traceparent()));
    }
    if (!ctx.tracestate().isEmpty()) {
      headers.add(new HttpField("tracestate", ctx.tracestate()));
    }
    Request request = new Request(target.peer(), path, headers, body, limit.nanos(), target.observer());
    AuthorFuture<R> future = new AuthorFuture<>();
    future.exchange = transport.start(request, outcome -> future.settle(call, limit, outcome));
    return future;
  }

  /**
   * The call's deadline on {@link System#nanoTime()}, and which deadline it is: the client's
   * timeout from {@code startedNanos}, or the context's deadline when that is not later.
   */
  static Answers.Deadline deadline(long startedNanos, long timeoutMs, CallContext ctx) {
    long timeout = timeoutMs >= Long.MAX_VALUE / 1_000_000L ? Long.MAX_VALUE / 2 : timeoutMs * 1_000_000L;
    long byTimeout = saturatedAdd(startedNanos, timeout);
    if (ctx.deadline().isEmpty()) {
      return new Answers.Deadline(byTimeout, Answers.Deadline.Kind.TIMEOUT, timeoutMs);
    }
    long now = System.nanoTime();
    Duration left = Duration.between(Instant.now(), ctx.deadline().get());
    long leftNanos;
    try {
      leftNanos = left.toNanos();
    } catch (ArithmeticException e) {
      leftNanos = left.isNegative() ? Long.MIN_VALUE / 2 : Long.MAX_VALUE / 2;
    }
    long byContext = saturatedAdd(now, leftNanos);
    if (byContext - byTimeout > 0) {
      return new Answers.Deadline(byTimeout, Answers.Deadline.Kind.TIMEOUT, timeoutMs);
    }
    if (leftNanos <= 0) {
      return new Answers.Deadline(byContext, Answers.Deadline.Kind.CONTEXT_PASSED, 0);
    }
    return new Answers.Deadline(byContext, Answers.Deadline.Kind.CONTEXT, TimeUnit.NANOSECONDS.toMillis(saturatedAdd(byContext, -startedNanos)));
  }

  private static long saturatedAdd(long a, long b) {
    long sum = a + b;
    if (((a ^ sum) & (b ^ sum)) < 0) {
      return b > 0 ? Long.MAX_VALUE : Long.MIN_VALUE;
    }
    return sum;
  }

  /**
   * Whether the request of the call behind {@code future} may have reached its provider: for a
   * remote call, false only when the exchange ended before its request was being written (waiting
   * for a slot, looking the peer up, connecting, or in the TLS handshake), and true while that is
   * not known yet; for any other future (a call to a provider in this process, which ran on the
   * caller's thread), true.
   */
  public static boolean requestWritten(Future<?> future) {
    if (future instanceof AuthorFuture) {
      return ((AuthorFuture<?>) future).written != AuthorFuture.NOT_WRITTEN;
    }
    return true;
  }

  private static final AtomicBoolean PREPARED = new AtomicBoolean();

  /**
   * Loads and initializes, once in this JVM, what a remote call uses on its way out and back: the
   * transport's timer and threads, an exchange, its delivery, the mapping of its outcome and the
   * author's future. A cold JVM can take longer to load these than a short deadline allows, and on
   * the caller's thread that time would pass before the deadline's timer exists. Runs one exchange
   * whose deadline has passed: it starts no I/O and opens no connection.
   */
  public static void prepare() {
    if (!PREPARED.compareAndSet(false, true)) {
      return;
    }
    try {
      Transport transport = new HttpTransport(HttpTransport.Settings.defaults());
      String url = "http://127.0.0.1:9";
      Target target = new Target(URI.create(url + "/"), url, "prepare", 1, null);
      Answers.Call call = new Answers.Call("Prepare.prepare", url, null, null);
      CallContext ctx = CallContext.background().withDeadline(Instant.EPOCH);
      CompletableFuture<Object> done = begin(transport, call, Wire.RPC_PREFIX + "Prepare/prepare", "Prepare@0.0.0", target, ctx, new byte[0], System.nanoTime());
      done.handle((result, failure) -> null).get(10, TimeUnit.SECONDS);
    } catch (InterruptedException e) {
      Thread.currentThread().interrupt();
    } catch (Exception | LinkageError e) {
      // Preparing is an optimization: a call made afterwards loads what it needs as it goes.
    }
  }

  /** The future an author receives for a remote call. */
  static final class AuthorFuture<R> extends CompletableFuture<R> {
    static final int UNKNOWN = 0;
    static final int WRITTEN = 1;
    static final int NOT_WRITTEN = 2;

    volatile Exchange exchange;
    // Whether the request may have reached the peer, from the exchange's outcome, whoever ended it.
    volatile int written = UNKNOWN;
    // Set by whichever ends the call first: the outcome, or the author from outside.
    private final AtomicBoolean ended = new AtomicBoolean();

    /** Completes the future from the exchange's outcome, unless the author has ended it. */
    @SuppressWarnings("unchecked")
    void settle(Answers.Call call, Answers.Deadline limit, Outcome outcome) {
      written = outcome.stage().requestMayHaveArrived() ? WRITTEN : NOT_WRITTEN;
      if (outcome instanceof Outcome.Aborted || !ended.compareAndSet(false, true)) {
        return;
      }
      Answers.Settled settled;
      try {
        settled = Answers.settle(call, limit, outcome);
      } catch (RuntimeException | Error fault) {
        super.completeExceptionally(fault);
        return;
      }
      if (settled.error() != null) {
        super.completeExceptionally(settled.error());
      } else {
        super.complete((R) settled.result());
      }
    }

    /** The author ends the call: the exchange is aborted before the future completes. */
    private void end() {
      if (!ended.compareAndSet(false, true)) {
        return;
      }
      Exchange current = exchange;
      if (current != null) {
        current.abort();
      }
    }

    @Override
    public boolean cancel(boolean mayInterruptIfRunning) {
      end();
      return super.cancel(mayInterruptIfRunning);
    }

    @Override
    public boolean complete(R value) {
      end();
      return super.complete(value);
    }

    @Override
    public boolean completeExceptionally(Throwable ex) {
      Objects.requireNonNull(ex);
      end();
      return super.completeExceptionally(ex);
    }

    @Override
    public void obtrudeValue(R value) {
      end();
      super.obtrudeValue(value);
    }

    @Override
    public void obtrudeException(Throwable ex) {
      Objects.requireNonNull(ex);
      end();
      super.obtrudeException(ex);
    }

    /** As the JDK's, but completed through {@link #complete} and {@link #completeExceptionally}, which abort the exchange first. */
    @Override
    public CompletableFuture<R> completeAsync(Supplier<? extends R> supplier) {
      return completeAsync(supplier, defaultExecutor());
    }

    /** As the JDK's, but completed through {@link #complete} and {@link #completeExceptionally}, which abort the exchange first. */
    @Override
    public CompletableFuture<R> completeAsync(Supplier<? extends R> supplier, Executor executor) {
      Objects.requireNonNull(supplier, "supplier");
      Objects.requireNonNull(executor, "executor");
      executor.execute(() -> {
        if (isDone()) {
          return;
        }
        R value;
        try {
          value = supplier.get();
        } catch (Throwable failure) {
          completeExceptionally(failure instanceof CompletionException ? failure : new CompletionException(failure));
          return;
        }
        complete(value);
      });
      return this;
    }

    @Override
    public <U> CompletableFuture<U> newIncompleteFuture() {
      return new CompletableFuture<>();
    }
  }
}
