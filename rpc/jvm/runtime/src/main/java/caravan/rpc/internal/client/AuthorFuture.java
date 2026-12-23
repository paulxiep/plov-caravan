package caravan.rpc.internal.client;

import caravan.rpc.internal.http.Ender;
import caravan.rpc.internal.http.Exchange;
import caravan.rpc.internal.http.Outcome;
import java.util.Objects;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CompletionException;
import java.util.concurrent.CompletionStage;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.Executor;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.TimeoutException;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.concurrent.atomic.AtomicReference;
import java.util.concurrent.locks.ReentrantLock;
import java.util.function.BiConsumer;
import java.util.function.BiFunction;
import java.util.function.Consumer;
import java.util.function.Function;
import java.util.function.Supplier;

/**
 * The future an author receives for a remote call. It is really completed, once: {@code isDone},
 * {@code get}, {@code allOf}, {@code copy} and the rest all read that one completion.
 *
 * <p>A {@code CompletableFuture} runs what hangs on it on the thread that completes it. That thread
 * may have other calls to end, so nothing that can block is to run on it. Three kinds of things
 * hang on this future, and each is kept off it:
 *
 * <ul>
 *   <li>Callbacks attached to it ({@code thenApply}, {@code whenComplete} and the like) hang on
 *       {@link #attached} instead, which is completed on another thread.
 *   <li>Threads that wait in {@code get} or {@code join} wait on {@link #waiters}, where nothing
 *       else hangs, and are woken first.
 *   <li>What the JDK attaches itself (for {@code allOf}, {@code anyOf}, {@code copy} and the like)
 *       can hang nowhere else, and it runs the functions attached to those in turn. The JDK begins
 *       with what was attached last, so a function attached just before completing runs when the
 *       result is there and nothing else has run: it has another thread begin the rest ({@link
 *       Ender#handOn}). Should a JDK keep another order, they run on the completing thread, as they
 *       do for any other future.
 * </ul>
 *
 * <p>Ending the future from outside aborts the exchange first, and then completes everything on the
 * author's own thread.
 */
final class AuthorFuture<R> extends CompletableFuture<R> {
  private static final int UNKNOWN = 0;
  private static final int WRITTEN = 1;
  private static final int NOT_WRITTEN = 2;

  private volatile Exchange exchange;
  // Whether the request may have reached the peer, from the exchange's outcome, whoever ended it.
  private volatile int written = UNKNOWN;
  // Set by whichever ends the call first: the outcome, or the author from outside.
  private final AtomicBoolean ended = new AtomicBoolean();
  // Held while the exchange is aborted from outside.
  private final ReentrantLock aborting = new ReentrantLock();
  // The callbacks attached to this future. Completed after it, with its result, by whoever completed it.
  private final CompletableFuture<R> attached = new CompletableFuture<>();
  // Completed once this future is; null until a thread waits.
  private final AtomicReference<CompletableFuture<Void>> waiters = new AtomicReference<>();
  // Whether what completes waiters hangs on this future, beside what the JDK attached.
  private volatile boolean wakes;

  /** Keeps the exchange, which ending this future aborts. */
  void runs(Exchange started) {
    exchange = started;
    if (isDone()) {
      exchange = null;
    }
  }

  /** False only when the exchange is known to have ended before its request was being written. */
  boolean requestMayBeWritten() {
    return written != NOT_WRITTEN;
  }

  /** Completes the future from the exchange's outcome, unless the author has ended it. */
  @SuppressWarnings("unchecked")
  void settle(Answers.Call call, Answers.Deadline limit, Outcome outcome, Ender thread) {
    written = outcome.stage().requestMayHaveArrived() ? WRITTEN : NOT_WRITTEN;
    if (outcome instanceof Outcome.Aborted || !ended.compareAndSet(false, true)) {
      return;
    }
    R value = null;
    Throwable error;
    try {
      Answers.Settled settled = Answers.settle(call, limit, outcome);
      value = (R) settled.result();
      error = settled.error();
    } catch (Throwable fault) {
      error = fault;
    }
    finish(value, error, thread);
    exchange = null;
  }

  private void finish(R value, Throwable error, Ender thread) {
    Callbacks callbacks = new Callbacks(value, error);
    Thread here = Thread.currentThread();
    boolean[] handedOn = new boolean[1];
    super.handle(
        (r, e) -> {
          wake();
          if (Thread.currentThread() == here) { // else the author completes the future now, on a thread of its own
            boolean mine = r == value && e == error;
            handOn(thread, mine ? callbacks : Ender.Functions.NONE);
            handedOn[0] = mine;
          }
          return null;
        });
    boolean won = error != null ? super.completeExceptionally(error) : super.complete(value);
    if (!won) {
      return; // the author has, and completes what is attached
    }
    if (!handedOn[0]) {
      handOn(thread, callbacks);
    }
    if (thread.mayRun()) {
      callbacks.run();
    }
  }

  private void handOn(Ender thread, Ender.Functions callbacks) {
    if (callbacks.any() && attached.getNumberOfDependents() == 0) {
      callbacks.run(); // there are none: nothing to run elsewhere
    }
    thread.handOn(combined, callbacks);
  }

  /** What the JDK attached to this future, with the functions the application attached to that. */
  private final Ender.Functions combined =
      new Ender.Functions() {
        @Override
        public boolean any() {
          return AuthorFuture.super.getNumberOfDependents() > (wakes ? 1 : 0);
        }

        @Override
        public void run() {
          AuthorFuture.super.complete(null); // it has its result: this only runs what still hangs on it
        }
      };

  /** The callbacks attached to this future; completing {@link #attached}, once, runs them. */
  private final class Callbacks extends AtomicBoolean implements Ender.Functions {
    private static final long serialVersionUID = 1L;

    private final transient R value;
    private final transient Throwable error;

    Callbacks(R value, Throwable error) {
      this.value = value;
      this.error = error;
    }

    @Override
    public boolean any() {
      return !get();
    }

    @Override
    public void run() {
      if (!compareAndSet(false, true)) {
        return;
      }
      if (error != null) {
        attached.completeExceptionally(error);
      } else {
        attached.complete(value);
      }
    }
  }

  // ----- waiting -----

  private void wake() {
    CompletableFuture<Void> w = waiters.get();
    if (w != null) {
      w.complete(null);
    }
  }

  /** What a thread waits on. It hangs on this future too, so however that is completed, the thread wakes. */
  private CompletableFuture<Void> waiters() {
    CompletableFuture<Void> w = waiters.get();
    if (w != null) {
      return w;
    }
    CompletableFuture<Void> made = new CompletableFuture<>();
    if (!waiters.compareAndSet(null, made)) {
      return waiters();
    }
    boolean hangs = false;
    try {
      wakes = true;
      super.handle(
          (r, e) -> {
            wakes = false;
            return made.complete(null);
          });
      hangs = true;
    } finally {
      if (!hangs) { // no heap: whoever waits already tries again
        wakes = false;
        waiters.set(null);
        made.complete(null);
      }
    }
    return made;
  }

  @Override
  public R get() throws InterruptedException, ExecutionException {
    while (!isDone()) {
      waiters().get();
    }
    return super.get();
  }

  @Override
  public R get(long timeout, TimeUnit unit) throws InterruptedException, ExecutionException, TimeoutException {
    long nanos = unit.toNanos(timeout);
    long since = System.nanoTime();
    while (!isDone()) {
      waiters().get(nanos - (System.nanoTime() - since), TimeUnit.NANOSECONDS);
    }
    return super.get(timeout, unit);
  }

  @Override
  public R join() {
    while (!isDone()) {
      waiters().join();
    }
    return super.join();
  }

  // ----- attaching -----

  /** Where a callback is attached: once this future is done, to a completed one, so it runs on the attaching thread as the JDK's do. */
  private CompletableFuture<R> stage() {
    if (!isDone()) {
      return attached;
    }
    CompletableFuture<R> done = new CompletableFuture<>();
    super.whenComplete((r, e) -> {
      if (e != null) {
        done.completeExceptionally(e);
      } else {
        done.complete(r);
      }
    });
    return done;
  }

  @SuppressWarnings("unchecked")
  private static <T> CompletionStage<T> of(CompletionStage<T> other) {
    return other instanceof AuthorFuture ? ((AuthorFuture<T>) other).stage() : other;
  }

  @Override public <U> CompletableFuture<U> thenApply(Function<? super R, ? extends U> fn) { return stage().thenApply(fn); }
  @Override public <U> CompletableFuture<U> thenApplyAsync(Function<? super R, ? extends U> fn) { return stage().thenApplyAsync(fn); }
  @Override public <U> CompletableFuture<U> thenApplyAsync(Function<? super R, ? extends U> fn, Executor executor) { return stage().thenApplyAsync(fn, executor); }
  @Override public CompletableFuture<Void> thenAccept(Consumer<? super R> fn) { return stage().thenAccept(fn); }
  @Override public CompletableFuture<Void> thenAcceptAsync(Consumer<? super R> fn) { return stage().thenAcceptAsync(fn); }
  @Override public CompletableFuture<Void> thenAcceptAsync(Consumer<? super R> fn, Executor executor) { return stage().thenAcceptAsync(fn, executor); }
  @Override public CompletableFuture<Void> thenRun(Runnable fn) { return stage().thenRun(fn); }
  @Override public CompletableFuture<Void> thenRunAsync(Runnable fn) { return stage().thenRunAsync(fn); }
  @Override public CompletableFuture<Void> thenRunAsync(Runnable fn, Executor executor) { return stage().thenRunAsync(fn, executor); }
  @Override public <U, V> CompletableFuture<V> thenCombine(CompletionStage<? extends U> other, BiFunction<? super R, ? super U, ? extends V> fn) { return stage().thenCombine(of(other), fn); }
  @Override public <U, V> CompletableFuture<V> thenCombineAsync(CompletionStage<? extends U> other, BiFunction<? super R, ? super U, ? extends V> fn) { return stage().thenCombineAsync(of(other), fn); }
  @Override public <U, V> CompletableFuture<V> thenCombineAsync(CompletionStage<? extends U> other, BiFunction<? super R, ? super U, ? extends V> fn, Executor executor) { return stage().thenCombineAsync(of(other), fn, executor); }
  @Override public <U> CompletableFuture<Void> thenAcceptBoth(CompletionStage<? extends U> other, BiConsumer<? super R, ? super U> fn) { return stage().thenAcceptBoth(of(other), fn); }
  @Override public <U> CompletableFuture<Void> thenAcceptBothAsync(CompletionStage<? extends U> other, BiConsumer<? super R, ? super U> fn) { return stage().thenAcceptBothAsync(of(other), fn); }
  @Override public <U> CompletableFuture<Void> thenAcceptBothAsync(CompletionStage<? extends U> other, BiConsumer<? super R, ? super U> fn, Executor executor) { return stage().thenAcceptBothAsync(of(other), fn, executor); }
  @Override public CompletableFuture<Void> runAfterBoth(CompletionStage<?> other, Runnable fn) { return stage().runAfterBoth(of(other), fn); }
  @Override public CompletableFuture<Void> runAfterBothAsync(CompletionStage<?> other, Runnable fn) { return stage().runAfterBothAsync(of(other), fn); }
  @Override public CompletableFuture<Void> runAfterBothAsync(CompletionStage<?> other, Runnable fn, Executor executor) { return stage().runAfterBothAsync(of(other), fn, executor); }
  @Override public <U> CompletableFuture<U> applyToEither(CompletionStage<? extends R> other, Function<? super R, U> fn) { return stage().applyToEither(of(other), fn); }
  @Override public <U> CompletableFuture<U> applyToEitherAsync(CompletionStage<? extends R> other, Function<? super R, U> fn) { return stage().applyToEitherAsync(of(other), fn); }
  @Override public <U> CompletableFuture<U> applyToEitherAsync(CompletionStage<? extends R> other, Function<? super R, U> fn, Executor executor) { return stage().applyToEitherAsync(of(other), fn, executor); }
  @Override public CompletableFuture<Void> acceptEither(CompletionStage<? extends R> other, Consumer<? super R> fn) { return stage().acceptEither(of(other), fn); }
  @Override public CompletableFuture<Void> acceptEitherAsync(CompletionStage<? extends R> other, Consumer<? super R> fn) { return stage().acceptEitherAsync(of(other), fn); }
  @Override public CompletableFuture<Void> acceptEitherAsync(CompletionStage<? extends R> other, Consumer<? super R> fn, Executor executor) { return stage().acceptEitherAsync(of(other), fn, executor); }
  @Override public CompletableFuture<Void> runAfterEither(CompletionStage<?> other, Runnable fn) { return stage().runAfterEither(of(other), fn); }
  @Override public CompletableFuture<Void> runAfterEitherAsync(CompletionStage<?> other, Runnable fn) { return stage().runAfterEitherAsync(of(other), fn); }
  @Override public CompletableFuture<Void> runAfterEitherAsync(CompletionStage<?> other, Runnable fn, Executor executor) { return stage().runAfterEitherAsync(of(other), fn, executor); }
  @Override public <U> CompletableFuture<U> thenCompose(Function<? super R, ? extends CompletionStage<U>> fn) { return stage().thenCompose(fn); }
  @Override public <U> CompletableFuture<U> thenComposeAsync(Function<? super R, ? extends CompletionStage<U>> fn) { return stage().thenComposeAsync(fn); }
  @Override public <U> CompletableFuture<U> thenComposeAsync(Function<? super R, ? extends CompletionStage<U>> fn, Executor executor) { return stage().thenComposeAsync(fn, executor); }
  @Override public <U> CompletableFuture<U> handle(BiFunction<? super R, Throwable, ? extends U> fn) { return stage().handle(fn); }
  @Override public <U> CompletableFuture<U> handleAsync(BiFunction<? super R, Throwable, ? extends U> fn) { return stage().handleAsync(fn); }
  @Override public <U> CompletableFuture<U> handleAsync(BiFunction<? super R, Throwable, ? extends U> fn, Executor executor) { return stage().handleAsync(fn, executor); }
  @Override public CompletableFuture<R> whenComplete(BiConsumer<? super R, ? super Throwable> fn) { return stage().whenComplete(fn); }
  @Override public CompletableFuture<R> whenCompleteAsync(BiConsumer<? super R, ? super Throwable> fn) { return stage().whenCompleteAsync(fn); }
  @Override public CompletableFuture<R> whenCompleteAsync(BiConsumer<? super R, ? super Throwable> fn, Executor executor) { return stage().whenCompleteAsync(fn, executor); }
  @Override public CompletableFuture<R> exceptionally(Function<Throwable, ? extends R> fn) { return stage().exceptionally(fn); }
  @Override public CompletableFuture<R> exceptionallyAsync(Function<Throwable, ? extends R> fn) { return stage().exceptionallyAsync(fn); }
  @Override public CompletableFuture<R> exceptionallyAsync(Function<Throwable, ? extends R> fn, Executor executor) { return stage().exceptionallyAsync(fn, executor); }
  @Override public CompletableFuture<R> exceptionallyCompose(Function<Throwable, ? extends CompletionStage<R>> fn) { return stage().exceptionallyCompose(fn); }
  @Override public CompletableFuture<R> exceptionallyComposeAsync(Function<Throwable, ? extends CompletionStage<R>> fn) { return stage().exceptionallyComposeAsync(fn); }
  @Override public CompletableFuture<R> exceptionallyComposeAsync(Function<Throwable, ? extends CompletionStage<R>> fn, Executor executor) { return stage().exceptionallyComposeAsync(fn, executor); }

  @Override public int getNumberOfDependents() { return super.getNumberOfDependents() + attached.getNumberOfDependents(); }

  // ----- ending from outside -----

  /**
   * The author ends the call: the exchange is over when this returns, and only then may the future
   * complete. Of several threads that end it together each waits for the one that aborts, or the first
   * to go on would show a result while the request can still be sent. No code of the application runs
   * under the lock.
   */
  private void end() {
    aborting.lock();
    try {
      ended.set(true);
      Exchange current = exchange;
      if (current != null) {
        current.abort();
        exchange = null;
      }
    } finally {
      aborting.unlock();
    }
  }

  @Override
  public boolean cancel(boolean mayInterruptIfRunning) {
    end();
    boolean won = super.cancel(mayInterruptIfRunning);
    if (won) {
      attached.cancel(mayInterruptIfRunning);
    }
    return won;
  }

  @Override
  public boolean complete(R value) {
    end();
    boolean won = super.complete(value);
    if (won) {
      attached.complete(value);
    }
    return won;
  }

  @Override
  public boolean completeExceptionally(Throwable ex) {
    Objects.requireNonNull(ex);
    end();
    boolean won = super.completeExceptionally(ex);
    if (won) {
      attached.completeExceptionally(ex);
    }
    return won;
  }

  @Override
  public void obtrudeValue(R value) {
    end();
    super.obtrudeValue(value);
    attached.obtrudeValue(value);
  }

  @Override
  public void obtrudeException(Throwable ex) {
    Objects.requireNonNull(ex);
    end();
    super.obtrudeException(ex);
    attached.obtrudeException(ex);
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
