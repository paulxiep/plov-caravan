package caravan.rpc;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertTrue;

import fixtures.conformance.Conformance;
import java.time.Duration;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;
import org.junit.jupiter.api.Test;

/**
 * An attempt observer that misbehaves. One that throws fails its call at once with nothing sent,
 * whatever it throws and whatever the exception's {@code getMessage()} does. One that has not
 * returned when its call ends keeps the call's slot until it does.
 */
class AttemptObserverTest {
  private static final byte[] ANSWER = RawPeer.ok200("{\"ok\":true,\"result\":null}");

  private static CompletableFuture<Void> ping(Caravan rpc, RawPeer peer, long timeoutMs, AttemptObserver observer) {
    return rpc.client(Conformance.WAGON,
        ClientOptions.defaults().withUrl(peer.url()).withToken("t").withTimeout(Duration.ofMillis(timeoutMs)).withAttemptObserver(observer))
        .ping(CallContext.background(), Conformance.PingArgs.of());
  }

  /** Throws {@code failure} as it is, checked or not, as Kotlin and Scala do. */
  @SuppressWarnings("unchecked")
  private static <E extends Throwable> void raise(Throwable failure) throws E {
    throw (E) failure;
  }

  private static void failsAtOnce(Throwable thrown) throws Exception {
    try (RawPeer peer = new RawPeer(RawPeer.reply(ANSWER))) {
      long start = System.nanoTime();
      RpcTransportError error;
      try {
        ping(Caravan.inProcess(), peer, 5000, address -> AttemptObserverTest.<RuntimeException>raise(thrown)).get(10, TimeUnit.SECONDS);
        throw new AssertionError("the call did not fail");
      } catch (ExecutionException e) {
        error = (RpcTransportError) RpcError.unwrap(e);
      }
      long ms = TimeUnit.NANOSECONDS.toMillis(System.nanoTime() - start);
      assertTrue(ms < 1000, "failed after " + ms + " ms of 5000");
      assertFalse(error.requestWritten());
      assertFalse(error.timedOut());
      assertEquals(0, error.status());
      assertSame(thrown, error.getCause() == thrown ? thrown : error.getCause().getCause());
      assertEquals(0, peer.accepted.get());
    }
  }

  @Test
  void aCheckedExceptionFailsTheCallAtOnce() throws Exception {
    failsAtOnce(new Exception("checked"));
  }

  @Test
  void anExceptionWhoseMessageBlocksFailsTheCallAtOnce() throws Exception {
    CountDownLatch release = new CountDownLatch(1);
    try {
      failsAtOnce(new IllegalStateException() {
        private static final long serialVersionUID = 1L;

        @Override
        public String getMessage() {
          try {
            release.await(20, TimeUnit.SECONDS);
          } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
          }
          return "late";
        }
      });
    } finally {
      release.countDown();
    }
  }

  @Test
  void anExceptionWhoseMessageThrowsFailsTheCallAtOnce() throws Exception {
    failsAtOnce(new IllegalStateException() {
      private static final long serialVersionUID = 1L;

      @Override
      public String getMessage() {
        throw new UnsupportedOperationException("no message");
      }
    });
  }

  @Test
  void anObserverStillRunningKeepsItsSlot() throws Exception {
    CountDownLatch release = new CountDownLatch(1);
    CountDownLatch entered = new CountDownLatch(1);
    AtomicInteger attempts = new AtomicInteger();
    try (RawPeer peer = new RawPeer(RawPeer.reply(ANSWER))) {
      Caravan rpc = Caravan.inProcess().maxCallsInFlight(1);
      CompletableFuture<Void> first = ping(rpc, peer, 300, address -> {
        entered.countDown();
        try {
          release.await(20, TimeUnit.SECONDS);
        } catch (InterruptedException e) {
          Thread.currentThread().interrupt();
        }
      });
      assertTrue(entered.await(5, TimeUnit.SECONDS));
      RpcTransportError ended = failure(first);
      assertTrue(ended.timedOut());
      assertFalse(ended.requestWritten(), ended.getMessage());
      CompletableFuture<Void> waiting = ping(rpc, peer, 20_000, address -> attempts.incrementAndGet());
      RpcTransportError expired = failure(ping(rpc, peer, 2000, address -> attempts.incrementAndGet()));
      assertTrue(expired.timedOut());
      assertFalse(expired.requestWritten(), expired.getMessage());
      assertEquals(0, attempts.get(), "a call was attempted while the first one's observer ran");
      assertFalse(waiting.isDone());
      release.countDown();
      waiting.get(5, TimeUnit.SECONDS);
      assertEquals(1, attempts.get());
      assertEquals(1, peer.accepted.get(), "the first call connected although it had ended");
    } finally {
      release.countDown();
    }
  }

  private static RpcTransportError failure(CompletableFuture<?> call) throws Exception {
    try {
      call.get(10, TimeUnit.SECONDS);
    } catch (ExecutionException e) {
      return (RpcTransportError) RpcError.unwrap(e);
    }
    throw new AssertionError("the call did not fail");
  }
}
