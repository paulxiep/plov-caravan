package caravan.rpc.internal.http;

/**
 * Receives an exchange's one outcome. See {@link Transport} for the thread it is called on. It
 * is called exactly once for each exchange {@link Transport#start} returned. Whatever it throws
 * goes to the calling thread's uncaught-exception handler; the exchange is over either way.
 */
@FunctionalInterface
public interface OutcomeListener {
  /**
   * Called once with the exchange's outcome.
   *
   * @param outcome how the exchange ended; a {@link Outcome.Reply}'s body array is the
   *     listener's own
   */
  void onOutcome(Outcome outcome);

  /**
   * The same, for a listener that runs the application's functions: it is told what the calling
   * thread may do about them.
   *
   * @param outcome how the exchange ended
   * @param thread the calling thread
   */
  default void onOutcome(Outcome outcome, Ender thread) {
    onOutcome(outcome);
  }
}
