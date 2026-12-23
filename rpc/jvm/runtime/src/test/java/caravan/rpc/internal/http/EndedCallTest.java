package caravan.rpc.internal.http;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.lang.ref.WeakReference;
import java.net.InetAddress;
import java.net.URI;
import java.util.List;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicReference;
import org.junit.jupiter.api.Test;

/**
 * What an ended exchange keeps while its name lookup, which cannot be interrupted, still runs: not
 * the listener, which holds the caller's future and all that is attached to it, nor the request body.
 */
class EndedCallTest {
  /** The listener and the body of one exchange, seen without keeping them, and how it ended. */
  private record Traces(WeakReference<OutcomeListener> listener, WeakReference<byte[]> body, Exchange exchange, AtomicReference<Outcome> outcome) {}

  /** Apart, so that no frame of the test keeps the listener or the body. */
  private static Traces start(HttpTransport transport, long ms) {
    AtomicReference<Outcome> outcome = new AtomicReference<>();
    byte[] body = new byte[1 << 20];
    OutcomeListener listener = outcome::set;
    Request request =
        new Request(URI.create("http://held.test:9"), "/x", List.of(), body, System.nanoTime() + TimeUnit.MILLISECONDS.toNanos(ms), null);
    return new Traces(new WeakReference<>(listener), new WeakReference<>(body), transport.start(request, listener), outcome);
  }

  @Test
  void anEndedExchangeLetsGoOfItsListenerAndBodyDuringTheLookup() throws Exception {
    for (HttpTransport.Threads threads : HttpTransport.Threads.values()) {
      for (boolean abort : new boolean[] {false, true}) {
        String which = threads + (abort ? ", aborted" : ", at its deadline");
        CountDownLatch looking = new CountDownLatch(1);
        CountDownLatch found = new CountDownLatch(1);
        NameResolver held =
            host -> {
              looking.countDown();
              try {
                found.await();
              } catch (InterruptedException e) {
                throw new AssertionError(e);
              }
              return InetAddress.getLoopbackAddress();
            };
        HttpTransport transport = new HttpTransport(HttpTransport.Settings.defaults().withThreads(threads).withResolver(held));
        try {
          Traces traces = start(transport, abort ? 60_000 : 300);
          assertTrue(looking.await(10, TimeUnit.SECONDS), which + ": no lookup");
          if (abort) {
            assertTrue(traces.exchange().abort(), which);
          }
          Until.holds(which + ": it ended", () -> traces.outcome().get() != null);
          assertEquals(Stage.LOOKUP, traces.outcome().get().stage(), which);
          awaitCleared(which + ": the listener", traces.listener());
          awaitCleared(which + ": the body", traces.body());
          assertEquals(1, transport.inFlight(), which + ": the lookup still runs");
        } finally {
          found.countDown();
        }
        Until.holds(which + ": the thread is done", () -> transport.inFlight() == 0);
      }
    }
  }

  private static void awaitCleared(String what, WeakReference<?> ref) throws InterruptedException {
    Until.holds(
        what + " is let go",
        () -> {
          System.gc();
          return ref.get() == null;
        });
  }
}
