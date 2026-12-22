package caravan.rpc.internal.server;

import java.util.LinkedHashSet;
import java.util.Objects;
import java.util.Set;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.Executor;

/**
 * The requests a server has admitted and not yet answered, and the wait for those there are at one
 * moment. A wait is for exactly the requests outstanding when it was asked for: one admitted later
 * never extends it, and waits that overlap end independently. It knows nothing of HTTP or of why a
 * request is admitted.
 */
final class InFlight {
  /** One admitted request, outstanding until {@link #release()}. */
  final class Request {
    private final CompletableFuture<Void> released = new CompletableFuture<>();

    private Request() {}

    /** The request is no longer outstanding. Only the first call counts. */
    void release() {
      synchronized (outstanding) {
        if (!outstanding.remove(this)) {
          return;
        }
      }
      released.complete(null);
    }
  }

  private final Executor waits;
  /** Guarded by itself. */
  private final Set<Request> outstanding = new LinkedHashSet<>();

  /**
   * @param waits runs the end of each wait, and with it whatever the waiter attached, so that none
   *     of it runs on the thread that released the last request
   */
  InFlight(Executor waits) {
    this.waits = Objects.requireNonNull(waits, "waits");
  }

  /** One more request is outstanding. */
  Request admit() {
    Request request = new Request();
    synchronized (outstanding) {
      outstanding.add(request);
    }
    return request;
  }

  /** How many requests are outstanding now. */
  int count() {
    synchronized (outstanding) {
      return outstanding.size();
    }
  }

  /**
   * The wait for the requests outstanding now.
   *
   * @return a future of the caller's own that completes, through the executor, when each of them is
   *     released; at once when there is none
   */
  CompletableFuture<Void> outstanding() {
    CompletableFuture<?>[] each;
    synchronized (outstanding) {
      each = outstanding.stream().map(request -> request.released).toArray(CompletableFuture<?>[]::new);
    }
    return CompletableFuture.allOf(each).thenRunAsync(() -> {}, waits);
  }
}
