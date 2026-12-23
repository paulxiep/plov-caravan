package caravan.rpc;

import java.util.concurrent.CompletableFuture;

/**
 * A standalone server the SDK started ({@code wire/startup-v2.md} §9.1): its bound address, whether
 * it serves, and how to stop it from code. While it serves, its interfaces are this process's own
 * (§8), so a client of them calls the provider here; that ends when the server has drained or been
 * closed.
 *
 * <p>{@link #drain()} and {@link #close()} end this server. What else that ends depends on how it was
 * started:
 *
 * <ul>
 *   <li>The server that {@link Caravan#run(Main)} started under {@code serve:} is all the process does,
 *       so the process ends too, with {@code 0}. That is decided before the call returns: nothing that
 *       fails afterwards, a before-ready hook that drains its server and then throws included, changes
 *       the status.
 *   <li>The server that {@code run} started under {@code main+serve:} ends, and nothing else. {@code
 *       main} goes on, no stop callback runs, and the SDK keeps the stop signals, so the next one still
 *       interrupts {@code main} ({@link MainContext}). How {@code main} ends decides the exit status. A
 *       before-ready hook that throws after its server was drained or closed is logged and changes
 *       nothing.
 *   <li>A server started in code ({@link Caravan#serve(ServeOptions)}) is the application's, whatever the
 *       process's role: the process goes on. When no other server and no {@code main} beside one needs
 *       the stop signals, they go back to the handlers they had before.
 * </ul>
 *
 * <p>The futures of {@link #drain()} and {@link #closed()} complete once all of that is done: the port
 * is free, the interfaces are given back, and so are the signal handlers when they were to be. A
 * handler the application installs after that stays. Each call gives a future of the caller's own: what
 * one caller attached to it holds up, when it completes, neither another caller nor the end of the
 * process. What is attached once it has completed runs at once on the thread that attaches it, as with
 * any {@code CompletableFuture}: a stop callback that does so and never returns holds the stop.
 */
public interface ServingHandle {
  /** The bound address as {@code host:port}, an IPv6 host in brackets: {@code 0.0.0.0:8080}. */
  String address();

  /** The bound port, the real one when port 0 was asked for. */
  int port();

  /** Whether calls are served now: health answers {@code 200}. */
  boolean ready();

  /** Whether a drain has begun: health and new calls answer {@code 503}. */
  boolean draining();

  /**
   * Begins the drain, if it has not begun: nothing new is admitted, calls in flight are answered, a
   * provider still running included, then the listener closes. The future completes as that of {@link
   * #closed()} does. The server {@code run} started under {@code serve:} then ends the
   * process with {@code 0}; otherwise the process goes on.
   */
  CompletableFuture<Void> drain();

  /**
   * Completes when the server has ended, by a drain or by {@link #close()}, and has given back all it
   * held.
   */
  CompletableFuture<Void> closed();

  /**
   * Closes the listener at once, calls in flight included; neither this nor {@link #closed()} waits for
   * their providers. The server {@code run} started under {@code serve:} then ends the
   * process with {@code 0}; otherwise the process goes on.
   */
  void close();
}
