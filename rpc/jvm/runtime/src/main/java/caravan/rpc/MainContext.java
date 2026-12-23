package caravan.rpc;

import caravan.rpc.internal.process.MainRun;
import java.util.Objects;

/**
 * What {@link Caravan#run(Main)} gives {@code main} ({@code wire/startup-v2.md} §9.2). Under {@code
 * main+serve:} the first stop signal begins the stop, in one order: every server begins its drain;
 * {@link #stopping()} becomes true; the thread running {@code main} is interrupted ({@link
 * Thread#interrupt()}); the {@link #onStop(Runnable) stop callbacks} run; the process decides, once,
 * whether to wait for {@code main}. Code that asks, sees the interrupt or runs in a callback
 * therefore finds the servers refusing new calls. Once drained the process exits {@code 0} whatever
 * {@code main} is doing, unless {@code main} asked to be waited for in time: before the stop, or
 * inside a stop callback. With no role there is no server and no stop: {@code main} is an ordinary
 * method, and the methods here do nothing.
 *
 * <p>Only a stop signal and {@code main}'s own end stop the process. Draining or closing the role's
 * server from code ({@link ServingHandle}) ends that server and is no stop: {@code main} goes on, no
 * callback runs, {@link #stopping()} stays false, and the next stop signal, which is the first, does
 * all of the above.
 *
 * <p>After a stop signal, a {@code main} that ends with its interruption (an {@link
 * InterruptedException}, a {@link java.nio.channels.ClosedByInterruptException}, an {@link
 * RpcInterruptedError}, or a failure one of them caused) has not failed. Any other failure is logged,
 * and makes the exit status {@code 1} when {@code main} is waited for. A clean-up that fails while the
 * interruption leaves a try-with-resources statement is such a failure, although Java only attaches it
 * to the interruption as {@linkplain Throwable#getSuppressed() suppressed}.
 * An exception that does not say in time what caused it, because its {@code getCause()} does not
 * return, is taken for a failure.
 *
 * <p>A context belongs to the one run it was given to: when that run's start-up fails, its callbacks
 * never run and what it asked for is forgotten, also when the application calls {@code run} again.
 */
public final class MainContext {
  private final MainRun run;

  /** For a run that serves, or null for one that does not. */
  MainContext(MainRun run) {
    this.run = run;
  }

  /**
   * Asks the process to wait for {@code main} to end before it exits after a stop signal. It is
   * honoured when made before the stop begins or inside a stop callback registered before it ({@link
   * #onStop(Runnable)}); made after the stop's decision, it changes nothing. A call from {@code main}
   * while it handles its interruption may come before or after that decision: a {@code main} that must
   * be waited for calls this beforehand, or from a stop callback. A second stop signal still ends the
   * process at once.
   */
  public void waitForMain() {
    if (run != null) {
      run.waitForMain();
    }
  }

  /**
   * Registers {@code callback}, run once when the process begins to stop (a stop signal, or {@code
   * main} ending), on the stop's own thread, after every server has begun its drain and {@code main}
   * is interrupted, and before the decision whether to wait for {@code main}, so a {@link
   * #waitForMain()} made inside it is honoured. Callbacks run in the order registered; one that throws
   * is logged and the stop goes on, and one that does not return holds the stop until a second signal, as
   * does an {@link Thread#interrupt()} that the thread's own class overrides and that does not return. Ending
   * the role's server from code runs none.
   *
   * <p>One registered after the stop began runs at once, on the calling thread, before this returns.
   * It cannot reverse a decision already made: a {@link #waitForMain()} inside it counts only when it
   * comes before that decision. With no role this does nothing.
   */
  public void onStop(Runnable callback) {
    Objects.requireNonNull(callback, "callback");
    if (run != null) {
      run.onStop(callback);
    }
  }

  /**
   * Whether the process is stopping: a stop signal arrived or {@code main} ended, and every server the
   * SDK stops with the process refuses new calls. A server drained or closed from code does not make
   * this true.
   */
  public boolean stopping() {
    return run != null && run.stopping();
  }
}
