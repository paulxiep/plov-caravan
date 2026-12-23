package caravan.rpc.internal.http;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertInstanceOf;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.util.List;
import java.util.concurrent.Executor;
import java.util.concurrent.RejectedExecutionException;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.concurrent.atomic.AtomicInteger;
import org.junit.jupiter.api.Test;

/**
 * Exchanges whose I/O thread cannot be started: one that needs a thread at once is refused before
 * {@code start} returns and nothing is sent, one whose thread ran although starting it threw is
 * made once, and one that waited for a slot is tried again until its deadline ends it on time.
 */
class ThreadStartTest {
  private static final FaultPeer.Script ANSWERS =
      c -> {
        c.request();
        c.send("HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\n{}");
        c.drain(5000);
      };

  /** Leaves exchange 1 without an answer, until it is aborted. */
  private static final FaultPeer.Script ANSWERS_ALL_BUT_THE_FIRST =
      c -> {
        if (c.request().callId() != 1) {
          c.send("HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\n{}");
        }
        c.drain(10_000);
      };

  /** The threads of the exchanges of one test: each start fails while {@code failing}. */
  private static final class Starts implements Executor {
    final AtomicInteger failures = new AtomicInteger();
    volatile boolean failing;

    @Override
    public void execute(Runnable work) {
      if (failing) {
        failures.incrementAndGet();
        throw new OutOfMemoryError("unable to create native thread (thrown by the test)");
      }
      run(work);
    }

    static void run(Runnable work) {
      Thread t = new Thread(work, "thread-start-test-io");
      t.setDaemon(true);
      t.start();
    }
  }

  private static HttpTransport transport(int bound, Executor executor) {
    return new HttpTransport(HttpTransport.Settings.defaults().withMaxInFlight(bound), executor);
  }

  private static Request request(FaultPeer peer, long id, long ms, AtomicInteger attempts) {
    return new Request(
        peer.uri(),
        "/x",
        List.of(new HttpField(FaultPeer.CALL_ID, Long.toString(id))),
        Env.SMALL,
        System.nanoTime() + TimeUnit.MILLISECONDS.toNanos(ms),
        address -> attempts.incrementAndGet());
  }

  @Test
  void anExchangeThatGetsNoThreadIsRefusedBeforeStartReturns() throws Exception {
    List<Throwable> failures = List.of(new OutOfMemoryError("thrown by the test"), new RejectedExecutionException("thrown by the test"));
    try (FaultPeer peer = FaultPeer.start(ANSWERS)) {
      for (Throwable failure : failures) {
        HttpTransport transport =
            transport(
                1,
                work -> {
                  if (failure instanceof Error e) {
                    throw e;
                  }
                  throw (RuntimeException) failure;
                });
        AtomicInteger attempts = new AtomicInteger();
        Recorder recorder = Recorder.plain();
        Exchange exchange = transport.start(request(peer, 1, 100, attempts), recorder);
        assertTrue(recorder.arrived(), "no outcome when start returned");
        Outcome.Refused refused = assertInstanceOf(Outcome.Refused.class, recorder.outcome());
        assertEquals(Stage.QUEUED, refused.stage());
        assertTrue(refused.cause() == failure || refused.cause().getCause() == failure, "the cause is " + refused.cause());
        assertEquals(Thread.currentThread().getName(), recorder.thread());
        assertEquals(false, exchange.abort(), "it had ended");
        Thread.sleep(200); // past its deadline, which must end nothing a second time
        assertEquals(1, recorder.calls());
        assertEquals(0, attempts.get());
        assertEquals(0, transport.waiting());
      }
      assertEquals(0, peer.accepted());
    }
  }

  /** The start throws once the work has begun, or at once, when either may come first. */
  @Test
  void anExchangeWhoseStartThrewAndRanIsMadeOnce() throws Exception {
    try (FaultPeer peer = FaultPeer.start(ANSWERS)) {
      AtomicBoolean waitForIt = new AtomicBoolean();
      HttpTransport transport =
          transport(
              1,
              work -> {
                Starts.run(work);
                while (waitForIt.get() && !((Admission.Launch) work).decided.get()) {
                  Thread.onSpinWait();
                }
                throw new OutOfMemoryError("thrown by the test");
              });
      int made = 0;
      int refused = 0;
      for (int id = 1; id <= 300; id++) {
        waitForIt.set(id % 3 == 0);
        AtomicInteger attempts = new AtomicInteger();
        Recorder recorder = Recorder.plain();
        transport.start(request(peer, id, 10_000, attempts), recorder);
        Outcome outcome = recorder.await(9_000);
        Until.holds("the slot is free", () -> transport.inFlight() == 0);
        assertEquals(1, recorder.calls());
        if (outcome instanceof Outcome.Refused) {
          assertEquals(false, waitForIt.get(), "refused although it had begun");
          refused++;
          assertEquals(0, attempts.get());
          assertEquals(0, peer.lines(id));
        } else {
          assertInstanceOf(Outcome.Reply.class, outcome);
          made++;
          assertEquals(1, attempts.get());
          assertEquals(1, peer.lines(id));
        }
      }
      System.out.println("THREAD START threw 300 times: made " + made + ", refused " + refused);
      assertTrue(made >= 100);
      assertEquals(made, peer.accepted());
    }
  }

  @Test
  void aWaitingExchangeThatGetsNoThreadIsTriedAgain() throws Exception {
    Starts starts = new Starts();
    try (FaultPeer peer = FaultPeer.start(ANSWERS_ALL_BUT_THE_FIRST)) {
      HttpTransport transport = transport(1, starts);
      Recorder first = Recorder.plain();
      Recorder second = Recorder.plain();
      AtomicInteger attempts = new AtomicInteger();
      Exchange holding = transport.start(request(peer, 1, 10_000, new AtomicInteger()), first);
      transport.start(request(peer, 2, 10_000, attempts), second);
      assertEquals(1, transport.waiting());
      Until.holds("the first one was sent", () -> peer.lines(1) == 1);
      starts.failing = true;
      holding.abort();
      Until.holds("a start failed twice", () -> starts.failures.get() >= 2);
      assertEquals(false, second.arrived());
      assertEquals(0, attempts.get());
      starts.failing = false;
      assertInstanceOf(Outcome.Reply.class, second.await(5_000));
      assertEquals(1, attempts.get());
      assertEquals(1, peer.lines(2));
      assertEquals(1, second.calls());
    }
  }

  @Test
  void aWaitingExchangeThatNeverGetsAThreadEndsAtItsDeadline() throws Exception {
    Starts starts = new Starts();
    try (FaultPeer peer = FaultPeer.start(ANSWERS_ALL_BUT_THE_FIRST)) {
      HttpTransport transport = transport(1, starts);
      Exchange holding = transport.start(request(peer, 1, 10_000, new AtomicInteger()), Recorder.plain());
      Recorder waiting = Recorder.plain();
      AtomicInteger attempts = new AtomicInteger();
      Request request = request(peer, 2, 400, attempts);
      transport.start(request, waiting);
      starts.failing = true;
      holding.abort();
      Outcome outcome = waiting.await(5_000);
      long lateMs = TimeUnit.NANOSECONDS.toMillis(waiting.at() - request.deadlineNanos());
      assertEquals(new Outcome.Expired(Stage.QUEUED, null), outcome);
      assertTrue(waiting.at() - request.deadlineNanos() >= 0, "before its deadline");
      System.out.println("THREAD START never: ended " + lateMs + " ms after its deadline");
      assertTrue(lateMs < 200, lateMs + " ms after its deadline");
      assertTrue(starts.failures.get() >= 2, "starts that failed: " + starts.failures);
      Until.holds("nothing waits", () -> transport.waiting() == 0);
      starts.failing = false;
      Recorder next = Recorder.plain();
      transport.start(request(peer, 3, 5_000, new AtomicInteger()), next);
      assertInstanceOf(Outcome.Reply.class, next.await(5_000), "the slot was free");
      assertEquals(1, waiting.calls());
      assertEquals(0, attempts.get());
      assertEquals(0, peer.lines(2));
    }
  }
}
