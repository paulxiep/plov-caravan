package caravan.rpc;

/**
 * Runs after the listener has bound its socket and before it is ready ({@code wire/startup-v2.md}
 * §9.1): health answers {@code 503}, and calls {@code 503} after authentication, until it returns.
 * It may block, for instance until the application's own start-up is done. Under {@code main+serve:}
 * it runs on a thread of its own beside {@code main}.
 *
 * <p>A process that stops, by a signal or because {@code main} has ended, does not wait for it.
 */
@FunctionalInterface
public interface BeforeReady {
  /**
   * @param handle the server, bound: its address and port are known
   * @throws Exception to abandon serving: the listener closes and, once its port is free again and the
   *     stop signals are given back when nothing else needs them, the failure is what serving throws
   *     (under {@code main+serve:} once {@code main}, which is interrupted, has ended). After the
   *     process began to stop, or after the server of a process role was drained or closed from code,
   *     it is logged and changes nothing
   */
  void beforeReady(ServingHandle handle) throws Exception;
}
