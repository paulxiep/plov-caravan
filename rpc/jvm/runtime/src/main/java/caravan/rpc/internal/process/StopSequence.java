package caravan.rpc.internal.process;

import caravan.rpc.internal.report.StandardError;
import java.time.Duration;
import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.TimeoutException;
import java.util.function.IntConsumer;
import java.util.function.Supplier;

/**
 * What a stop does, in its one order, once it has been decided:
 *
 * <ol>
 *   <li>every server's drain is begun;
 *   <li>the stop is {@link #published()};
 *   <li>every {@code main} still running is interrupted;
 *   <li>the stop callbacks run, in the order registered;
 *   <li>it is decided, once, whether {@code main} is waited for;
 *   <li>the drains are awaited, then the end of {@code main}, both without bound;
 *   <li>what is left has one bounded time in all, {@link #LAST_WRITES}: whether a {@code main} that was
 *       waited for failed, and what was logged and reported to be written. Then the process exits.
 * </ol>
 *
 * <p>So application code that learns of the stop, by asking, by the interrupt or in a callback, finds
 * every server already refusing new calls. A step that fails is logged and the next one follows; no
 * method of the exception it failed with is called here. It runs on one thread, holding no lock.
 */
final class StopSequence implements Runnable {
  /** How long the process waits, in all, once the drains and {@code main} have ended: for what is still to be asked, logged and reported. */
  static final Duration LAST_WRITES = Duration.ofSeconds(1);

  /** The end of {@link #LAST_WRITES}, which is for writing alone: that a failure did not answer is still to be written. */
  private static final Duration FOR_WRITING = Duration.ofMillis(250);

  /**
   * What the stop works on, as it was when the stop was decided.
   *
   * @param status the exit status reserved for it
   * @param drains each server's drain
   * @param runs the runs of {@code main} there are
   * @param startUp the start-up of the server whose end from code decided the stop, or one that is over:
   *     the exit gives it some time, as it may still fail and log that
   */
  record Plan(int status, List<Supplier<CompletableFuture<Void>>> drains, List<MainRun> runs, CompletableFuture<Void> startUp) {}

  private final Plan plan;
  private final IntConsumer exit;
  private final CountDownLatch published = new CountDownLatch(1);

  StopSequence(Plan plan, IntConsumer exit) {
    this.plan = plan;
    this.exit = exit;
  }

  /** Whether the stop may be seen: every server's drain has begun. */
  boolean published() {
    return published.getCount() == 0;
  }

  @Override
  public void run() {
    List<CompletableFuture<Void>> drains = new ArrayList<>();
    for (Supplier<CompletableFuture<Void>> drain : plan.drains()) {
      guarded("a server's drain", () -> drains.add(drain.get()));
    }
    published.countDown();
    for (MainRun run : plan.runs()) {
      guarded("interrupting main", run::interrupt);
    }
    for (MainRun run : plan.runs()) {
      for (Runnable callback : run.callbacks()) {
        callback(callback);
        Thread.interrupted(); // a callback may leave this thread interrupted; the rest of the stop is not
      }
    }
    List<MainRun> awaited = new ArrayList<>();
    for (MainRun run : plan.runs()) {
      if (run.decideWait()) {
        awaited.add(run);
      }
    }
    drains.forEach(StopSequence::awaitDrain);
    awaited.forEach(MainRun::awaitEnd);
    long deadline = System.nanoTime() + LAST_WRITES.toNanos();
    int status = plan.status();
    for (MainRun run : awaited) {
      if (run.failed(deadline - FOR_WRITING.toNanos())) {
        status = 1;
      }
    }
    // The start-up first: what it logs as it ends is to be written too. What is not in time is lost.
    if (over(plan.startUp(), deadline)) {
      over(StandardError.written(), deadline);
    }
    exit.accept(status);
  }

  /** Runs a stop callback registered after the stop was decided, on the calling thread, once the stop is published. */
  void late(Runnable callback) {
    boolean interrupted = false;
    while (!published()) {
      try {
        published.await();
      } catch (InterruptedException e) {
        interrupted = true;
      }
    }
    if (interrupted) {
      Thread.currentThread().interrupt();
    }
    callback(callback);
  }

  /** Whether {@code what}, which does not fail, is done by {@code deadline}, of {@link System#nanoTime()}; waits for it until then, whoever interrupts this thread. */
  static boolean over(CompletableFuture<?> what, long deadline) {
    while (true) {
      try {
        what.get(deadline - System.nanoTime(), TimeUnit.NANOSECONDS);
        return true;
      } catch (InterruptedException e) {
        // Of no meaning on the stop's own thread.
      } catch (TimeoutException | ExecutionException e) {
        return false;
      }
    }
  }

  /** Waits, without bound, for a drain. Its failure is taken as it is: {@code join} would wrap it in an exception that asks it for its text. */
  private static void awaitDrain(CompletableFuture<Void> drain) {
    Throwable failure = drain.handle((over, thrown) -> thrown).join();
    if (failure != null) {
      Failures.log("a server's drain failed", failure);
    }
  }

  private static void callback(Runnable callback) {
    guarded("a stop callback", callback);
  }

  private static void guarded(String what, Runnable step) {
    try {
      step.run();
    } catch (Throwable failure) {
      Failures.log(what + " failed", failure);
    }
  }
}
