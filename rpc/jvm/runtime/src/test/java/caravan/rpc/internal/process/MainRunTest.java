package caravan.rpc.internal.process;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

import caravan.rpc.internal.report.StandardError;
import java.io.ByteArrayOutputStream;
import java.io.PrintStream;
import java.nio.charset.StandardCharsets;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;
import org.junit.jupiter.api.Test;

/** The thread running {@code main} is interrupted at most once, and never after {@code main} has ended; whether it failed is settled once. */
class MainRunTest {
  /** A thread whose {@code interrupt()} waits before it interrupts, counting its calls. */
  private static final class Held extends Thread {
    final CountDownLatch asked = new CountDownLatch(1);
    final CountDownLatch release = new CountDownLatch(1);
    final AtomicInteger calls = new AtomicInteger();

    Held(Runnable work) {
      super(work, "main-under-test");
    }

    @Override
    public void interrupt() {
      calls.incrementAndGet();
      asked.countDown();
      try {
        assertTrue(release.await(30, TimeUnit.SECONDS));
      } catch (InterruptedException e) {
        throw new AssertionError(e);
      }
      super.interrupt();
    }
  }

  /** A run whose {@code main} the calling thread is about to run. */
  private static MainRun entered() {
    MainRun run = new MainRun(null);
    assertTrue(run.enter());
    return run;
  }

  @Test
  void anInterruptOnItsWayIsDeliveredAndClearedBeforeMainIsLeft() throws Exception {
    CompletableFuture<MainRun> entered = new CompletableFuture<>();
    CountDownLatch end = new CountDownLatch(1);
    CompletableFuture<Boolean> interruptedAfter = new CompletableFuture<>();
    Held main = new Held(() -> {
      MainRun run = entered();
      entered.complete(run);
      try {
        assertTrue(end.await(30, TimeUnit.SECONDS));
      } catch (InterruptedException e) {
        interruptedAfter.completeExceptionally(e);
        return;
      }
      run.leave();
      interruptedAfter.complete(Thread.currentThread().isInterrupted());
    });
    main.start();
    MainRun run = entered.get(30, TimeUnit.SECONDS);
    Thread interrupter = new Thread(run::interrupt);
    interrupter.start();
    assertTrue(main.asked.await(30, TimeUnit.SECONDS));
    end.countDown();
    // main has ended and leave() waits: its thread is parked with the interrupt still to come.
    long until = System.nanoTime() + TimeUnit.SECONDS.toNanos(30);
    while (main.getState() != Thread.State.WAITING && System.nanoTime() < until) {
      Thread.sleep(1);
    }
    assertEquals(Thread.State.WAITING, main.getState());
    assertFalse(interruptedAfter.isDone(), "main was left with an interrupt on its way");
    main.release.countDown();
    assertFalse(interruptedAfter.get(30, TimeUnit.SECONDS), "the interrupt reached what follows main");
    interrupter.join(30_000);
    run.interrupt();
    assertEquals(1, main.calls.get(), "interrupted again after its end");
  }

  @Test
  void aMainThatHasEndedIsNotInterrupted() {
    MainRun run = entered();
    run.leave();
    run.interrupt();
    assertFalse(Thread.interrupted());
  }

  @Test
  void anInterruptMeantForOneRunNeverReachesTheNextOnItsThread() {
    MainRun first = entered();
    first.leave();
    MainRun second = entered();
    first.interrupt();
    assertFalse(Thread.interrupted(), "the second main was interrupted for the first");
    second.interrupt();
    assertTrue(Thread.currentThread().isInterrupted());
    second.leave();
    assertFalse(Thread.interrupted());
  }

  @Test
  void aMainWhoseServerFailedToStartIsNotEntered() {
    MainRun run = new MainRun(null);
    run.abandoned();
    assertFalse(run.enter());
    run.interrupt();
    assertFalse(Thread.interrupted());
  }

  @Test
  void theApplicationsOwnInterruptIsKept() {
    MainRun run = entered();
    Thread.currentThread().interrupt();
    run.leave();
    assertTrue(Thread.interrupted());
  }

  // ----- the outcome -----

  /** What an interrupted {@code main} threw, which says what caused it once {@code answer} is opened. */
  private static final class Silent extends IllegalStateException {
    private static final long serialVersionUID = 1L;
    private final transient CountDownLatch asked = new CountDownLatch(1);
    private final transient CountDownLatch answer = new CountDownLatch(1);

    @Override
    public synchronized Throwable getCause() {
      asked.countDown();
      try {
        assertTrue(answer.await(30, TimeUnit.SECONDS));
      } catch (InterruptedException e) {
        throw new AssertionError(e);
      }
      return new InterruptedException();
    }
  }

  @Test
  void anExceptionThatDoesNotAnswerInTimeIsAFailureAndOneRecord() throws Exception {
    PrintStream original = System.err;
    ByteArrayOutputStream log = new ByteArrayOutputStream();
    System.setErr(new PrintStream(log, true, StandardCharsets.UTF_8));
    Silent silent = new Silent();
    try {
      MainRun run = new MainRun(null);
      Thread main = new Thread(() -> run.examined(silent));
      main.start();
      run.awaitEnd();
      assertTrue(silent.asked.await(30, TimeUnit.SECONDS));
      assertTrue(run.failed(System.nanoTime()), "no answer is a failure");
      silent.answer.countDown();
      main.join(30_000);
      assertTrue(run.failed(System.nanoTime()), "an answer that came too late changed the outcome");
      StandardError.written().get(30, TimeUnit.SECONDS);
      assertEquals("caravan-rpc: main failed: " + Silent.class.getName() + System.lineSeparator(), log.toString(StandardCharsets.UTF_8));
    } finally {
      silent.answer.countDown();
      System.setErr(original);
    }
  }

  @Test
  void anInterruptionThatAnswersInTimeIsNoFailure() throws Exception {
    Silent silent = new Silent();
    MainRun run = new MainRun(null);
    Thread main = new Thread(() -> run.examined(silent));
    main.start();
    assertTrue(silent.asked.await(30, TimeUnit.SECONDS));
    silent.answer.countDown();
    assertFalse(run.failed(System.nanoTime() + TimeUnit.SECONDS.toNanos(30)));
    main.join(30_000);
  }
}
