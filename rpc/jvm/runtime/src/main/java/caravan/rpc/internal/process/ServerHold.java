package caravan.rpc.internal.process;

import java.util.concurrent.CompletableFuture;
import java.util.function.Supplier;

/**
 * One standalone server's part in the process's stop, from before it binds until its start-up fails
 * ({@link #abandon()}), it is closed ({@link #release()}) or the process ends. Until then the SDK's
 * handlers have the stop signals, and a stop drains it.
 */
public final class ServerHold {
  private final ProcessStop process;
  /** Done once the server's start-up is over, whatever became of it. */
  final CompletableFuture<Void> startUp = new CompletableFuture<>();
  // Guarded by the process.
  /** Null until the server is bound. */
  Supplier<CompletableFuture<Void>> drain;
  /** The run whose {@code main} goes beside this server, or null. */
  MainRun run;
  /** Code asked for the server's end, which ends nothing else. */
  boolean endAsked;

  ServerHold(ProcessStop process) {
    this.process = process;
  }

  /**
   * A run of {@code main} beside this server: called before the server binds, so that the run holds
   * the signals too, until {@code main} has ended or this server's start-up has failed.
   */
  public MainRun besideMain() {
    return process.besideMain(this);
  }

  /**
   * The server is bound. A stop begins {@code drain} and waits for it. When a stop has begun already the
   * drain is begun here.
   */
  public void serving(Supplier<CompletableFuture<Void>> drain) {
    process.serving(this, drain);
  }

  /**
   * The server is about to be drained or closed from code, and it is all the process does: that decides
   * the stop, unless a stop or the failed start-up was first.
   */
  public void endProcess() {
    process.endProcess(this);
  }

  /**
   * The server beside {@code main} is about to be drained or closed from code: it alone ends, and what
   * its start-up does from now on is no failure of the start.
   */
  public void end() {
    process.end(this);
  }

  /**
   * The server's start-up has failed: the decision between that and what else could have ended it.
   * When true, the failure was first: the server, and the {@code main} beside it, take no part in any
   * stop from now on, and whoever started the server is to close it and report the failure. When
   * false, a stop was first, or code had asked for this server's end; the failure changes nothing.
   */
  public boolean abandon() {
    return process.abandon(this);
  }

  /** The start-up is over: the server is ready, or its failure is dealt with, and logged if it is only logged. */
  public void startUpOver() {
    startUp.complete(null);
  }

  /**
   * The server is closed, or was never bound: gives the hold back. When nothing holds the signals any
   * more, the handlers that were there before are put back when this returns. Once a stop has begun
   * this does nothing: the process ends.
   */
  public void release() {
    process.release(this);
  }
}
