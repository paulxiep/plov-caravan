package caravan.rpc.internal.process;

import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CountDownLatch;

/**
 * One run of the application's {@code main} beside a role's server, and all the state that is that
 * run's own: its thread and interruption, its stop callbacks, whether the process waits for it, how it
 * ended. What is asked of one run never reaches another, and a run whose server failed to start is out
 * of every stop, with all it registered.
 *
 * <p><b>The interruption.</b> The SDK interrupts the thread at most once and only from {@link
 * #enter()} to {@link #ended(Throwable)}: an interrupt on its way when {@code main} ends is
 * delivered, and cleared, before {@link #ended(Throwable)} returns, so none reaches what the thread
 * does next. An application can override {@link Thread#interrupt()}, so it is called with no lock
 * held.
 *
 * <p><b>The outcome.</b> Whether {@code main} failed is settled once, and a failure is one record. It
 * takes a question to the exception, which is the application's and may never answer, only where a stop
 * begun elsewhere interrupted {@code main}: {@code main}'s own thread asks it, and a stop that has
 * waited long enough settles it as a failure without an answer.
 */
public final class MainRun {
  private final ProcessStop process;
  private final CountDownLatch delivered = new CountDownLatch(1);
  /** Done when {@code main} has ended, or was not entered: with what is still to be asked whether it is a failure, or null. */
  private final CompletableFuture<Throwable> end = new CompletableFuture<>();
  /** Whether {@code main} failed, once that is settled and the failure's record is queued. */
  private final CompletableFuture<Boolean> outcome = new CompletableFuture<>();
  // Guarded by this, which is taken after the process's lock where both are.
  private final List<Runnable> callbacks = new ArrayList<>();
  /** The thread running {@code main}, once it does. */
  private Thread thread;
  private boolean interrupted;
  private boolean left;
  private boolean waitForMain;
  private boolean waitDecided;
  private boolean abandoned;
  /** The stop this run takes part in, once one is decided. */
  private StopSequence stop;

  MainRun(ProcessStop process) {
    this.process = process;
  }

  // ----- main's thread -----

  /**
   * The calling thread is about to run {@code main}. When false it must not: a stop has begun, or the
   * server's start-up has failed.
   */
  public synchronized boolean enter() {
    if (stop != null || abandoned) {
      return false;
    }
    thread = Thread.currentThread();
    return true;
  }

  /** Interrupts {@code main}, unless it was already interrupted from here, is not running or has ended. */
  public void interrupt() {
    synchronized (this) {
      if (thread == null || interrupted || left) {
        return;
      }
      interrupted = true;
    }
    try {
      thread.interrupt();
    } finally {
      delivered.countDown();
    }
  }

  /**
   * {@code main} has ended, with {@code thrown} or null, or was not entered; called on its thread. It
   * decides the stop, unless a stop or the failed start-up was first.
   *
   * @return true when the process is ending; false when the start-up failure stands
   */
  public boolean ended(Throwable thrown) {
    return process.mainEnded(this, thrown);
  }

  /** {@code main} is left; called on its thread. An interrupt that did not come from here stays as it is. */
  void leave() {
    boolean clear;
    synchronized (this) {
      left = true;
      clear = interrupted;
    }
    if (clear) {
      awaitDelivery();
      Thread.interrupted();
    }
  }

  /** Waits for an interrupt that is on its way; on the thread it interrupts, which may take the interrupt status with it. */
  private void awaitDelivery() {
    while (delivered.getCount() > 0) {
      try {
        delivered.await();
      } catch (InterruptedException e) {
        // The interrupt awaited here, whose call has not returned yet.
      }
    }
  }

  // ----- how main ended -----

  /** {@code main} has ended, with {@code failure}, whatever that is, or without one when null. */
  void settled(Throwable failure) {
    settle(failure != null, () -> Failures.log("main failed", failure));
    end.complete(null);
  }

  /**
   * {@code main} has thrown after a stop begun elsewhere had come to it, and has failed unless that is
   * the interruption. Asks {@code thrown}, on the calling thread, for as long as it takes to answer.
   */
  void examined(Throwable thrown) {
    end.complete(thrown);
    settle(!Failures.interruption(thrown), () -> Failures.log("main failed", thrown));
  }

  /** The first to come settles the outcome, and {@code record} is made of a failure before anyone can see it. */
  private synchronized void settle(boolean failed, Runnable record) {
    if (outcome.isDone()) {
      return;
    }
    try {
      if (failed) {
        record.run();
      }
    } finally {
      outcome.complete(failed);
    }
  }

  /** Waits, without bound, until {@code main} has ended or was not entered. */
  void awaitEnd() {
    end.join();
  }

  /**
   * Whether {@code main}, which {@linkplain #awaitEnd() has ended}, failed. An exception that has not
   * said by {@code deadline}, of {@link System#nanoTime()}, whether it is the interruption is a failure.
   */
  boolean failed(long deadline) {
    if (!StopSequence.over(outcome, deadline)) {
      Throwable silent = end.join();
      settle(true, () -> Failures.logUnasked("main failed", silent));
    }
    return outcome.join();
  }

  /**
   * Waits, without bound, until the run is over: {@code main} has ended, or was not entered, and what
   * that leads to is done, as after {@link #ended(Throwable)}.
   */
  public void awaitOver() {
    outcome.join();
  }

  // ----- what main asks of the stop -----

  /**
   * {@code main} asks the process to wait for it when it stops. It counts when made before the stop's
   * decision, which is taken once the {@link #onStop(Runnable) stop callbacks} registered before the
   * stop have run; later it changes nothing.
   */
  public synchronized void waitForMain() {
    if (!waitDecided) {
      waitForMain = true;
    }
  }

  /**
   * Registers {@code callback}, run once on the stop's own thread when the process stops, every drain
   * begun and {@code main} interrupted, before the decision whether to wait for {@code main}. One
   * registered after the stop began runs before this returns, on the calling thread, every drain
   * begun; it takes back nothing decided already.
   */
  public void onStop(Runnable callback) {
    StopSequence begun;
    synchronized (this) {
      begun = stop;
      if (begun == null) {
        callbacks.add(callback);
        return;
      }
    }
    begun.late(callback);
  }

  /** Whether the process stops and every server has begun its drain. */
  public boolean stopping() {
    StopSequence begun;
    synchronized (this) {
      begun = stop;
    }
    return begun != null && begun.published();
  }

  // ----- the process's decisions, under its lock -----

  /** This run takes part in {@code decided}: a callback registered from now on is late. */
  synchronized void stopDecided(StopSequence decided) {
    stop = decided;
  }

  /** The server's start-up failed first: {@code main} is not entered any more, and no stop comes to this run. */
  synchronized void abandoned() {
    abandoned = true;
  }

  // ----- the stop's steps -----

  /** The callbacks registered before the stop was decided, in order. */
  synchronized List<Runnable> callbacks() {
    return List.copyOf(callbacks);
  }

  /** Decides whether the process waits for {@code main}: asked once. */
  synchronized boolean decideWait() {
    waitDecided = true;
    return waitForMain;
  }
}
