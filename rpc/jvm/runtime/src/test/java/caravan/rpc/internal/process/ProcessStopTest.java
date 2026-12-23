package caravan.rpc.internal.process;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import caravan.rpc.internal.report.StandardError;
import java.util.ArrayList;
import java.util.Collections;
import java.util.List;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.CyclicBarrier;
import java.util.concurrent.TimeUnit;
import java.util.function.BiFunction;
import java.util.function.Supplier;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;

/**
 * The stop's decision and its order, in this JVM: no handler is installed (signals are handed to
 * {@link ProcessStop#signal} here) and the exit is written down, not made.
 */
class ProcessStopTest {
  private final List<String> events = Collections.synchronizedList(new ArrayList<>());
  private final CompletableFuture<Integer> exited = new CompletableFuture<>();
  private final ProcessStop stop = new ProcessStop(new ProcessStop.End() {
    @Override
    public void exit(int status) {
      events.add("exit " + status);
      exited.complete(status);
    }

    @Override
    public void halt(int status) {
      events.add("halt " + status);
    }
  });

  @BeforeEach
  void theStopsThreadStandsBy() {
    stop.standBy(ProcessStopTest::startDaemon);
  }

  /** The stop's thread, which would keep the tests' JVM where a test never stops. */
  private static void startDaemon(Thread thread) {
    thread.setDaemon(true);
    thread.start();
  }

  /** A thread that writes its interrupts down. */
  private Thread main(Runnable work) {
    return new Thread(work, "main-under-test") {
      @Override
      public void interrupt() {
        events.add("interrupt");
        super.interrupt();
      }
    };
  }

  private Supplier<CompletableFuture<Void>> drain(String name, CompletableFuture<Void> over) {
    return () -> {
      events.add("drain " + name);
      return over;
    };
  }

  private static CompletableFuture<Void> over() {
    return CompletableFuture.completedFuture(null);
  }

  /** A drain that ends when {@code end} does, and says when the stop waits for it: every decision is made then. */
  private static CompletableFuture<Void> awaited(CountDownLatch waiting, CountDownLatch end) {
    return new CompletableFuture<>() {
      @Override
      public <U> CompletableFuture<U> handle(BiFunction<? super Void, Throwable, ? extends U> then) {
        waiting.countDown();
        await(end);
        return over().handle(then);
      }
    };
  }

  private static void await(CountDownLatch latch) {
    try {
      assertTrue(latch.await(30, TimeUnit.SECONDS), "not reached within 30 s");
    } catch (InterruptedException e) {
      throw new AssertionError(e);
    }
  }

  private int exit() throws Exception {
    return exited.get(30, TimeUnit.SECONDS);
  }

  private static void untilWaiting(Thread thread) throws InterruptedException {
    long until = System.nanoTime() + TimeUnit.SECONDS.toNanos(30);
    while (thread.getState() != Thread.State.WAITING && System.nanoTime() < until) {
      Thread.sleep(1);
    }
    assertEquals(Thread.State.WAITING, thread.getState());
  }

  /** Runs {@code main} on a thread of its own: it waits until it is interrupted, and ends with that. */
  private Thread untilInterrupted(MainRun run) {
    CountDownLatch entered = new CountDownLatch(1);
    Thread thread = main(() -> {
      assertTrue(run.enter());
      entered.countDown();
      InterruptedException interruption = null;
      try {
        new CountDownLatch(1).await();
      } catch (InterruptedException e) {
        interruption = e;
      }
      assertTrue(run.ended(interruption));
    });
    thread.start();
    await(entered);
    return thread;
  }

  @Test
  void aSignalThatComesBeforeTheStopsThreadCannotStartIsStoppedOnTheCallers() throws Exception {
    ProcessStop one = new ProcessStop(new ProcessStop.End() {
      @Override
      public void exit(int status) {
        events.add("exit " + status + " on " + Thread.currentThread().getName());
      }

      @Override
      public void halt(int status) {
        events.add("halt " + status);
      }
    });
    one.join();
    one.signal("TERM", 15);
    assertFalse(one.standBy(thread -> {
      throw new InternalError("no thread");
    }), "the caller has the stop to run");
    one.awaitStop();
    assertEquals(List.of("exit 0 on " + Thread.currentThread().getName()), events);
  }

  // ----- a stop's order -----

  @Test
  void aSignalsStopKeepsItsOrderWhateverFailsInIt() throws Exception {
    ServerHold broken = stop.join();
    ServerHold role = stop.join();
    MainRun run = role.besideMain();
    broken.serving(() -> {
      events.add("drain broken stopping=" + run.stopping());
      throw new IllegalStateException("cannot drain");
    });
    role.serving(() -> {
      events.add("drain role stopping=" + run.stopping());
      return over();
    });
    run.onStop(() -> {
      events.add("callback 1 stopping=" + run.stopping());
      Thread.currentThread().interrupt();
      throw new IllegalStateException("callback failed");
    });
    run.onStop(() -> {
      events.add("callback 2 interrupted=" + Thread.currentThread().isInterrupted());
      run.waitForMain();
    });
    untilInterrupted(run);
    stop.signal("TERM", 15);
    assertEquals(0, exit());
    assertEquals(List.of("drain broken stopping=false", "drain role stopping=false", "interrupt", "callback 1 stopping=true", "callback 2 interrupted=false",
        "exit 0"), events);
  }

  @Test
  void aStopIsNotSeenWhileAServerHasStillToBeginItsDrain() throws Exception {
    CountDownLatch draining = new CountDownLatch(1);
    CountDownLatch begin = new CountDownLatch(1);
    ServerHold role = stop.join();
    MainRun run = role.besideMain();
    role.serving(() -> {
      draining.countDown();
      await(begin);
      events.add("drain role");
      return over();
    });
    stop.signal("TERM", 15);
    await(draining);
    assertFalse(run.stopping());
    Thread late = new Thread(() -> run.onStop(() -> events.add("late stopping=" + run.stopping())));
    late.start();
    untilWaiting(late);
    assertEquals(List.of(), events);
    begin.countDown();
    late.join(30_000);
    exit();
    assertTrue(events.indexOf("drain role") < events.indexOf("late stopping=true"), events.toString());
  }

  @Test
  void aCallbackRegisteredAfterTheDecisionRunsInlineAndDecidesNothing() throws Exception {
    CountDownLatch waiting = new CountDownLatch(1);
    CountDownLatch end = new CountDownLatch(1);
    ServerHold role = stop.join();
    MainRun run = role.besideMain();
    role.serving(drain("role", awaited(waiting, end)));
    stop.signal("TERM", 15);
    await(waiting);
    run.onStop(() -> {
      events.add("late on " + Thread.currentThread().getName());
      run.waitForMain();
    });
    assertEquals(List.of("drain role", "late on " + Thread.currentThread().getName()), events);
    end.countDown();
    // main has not ended, and is not waited for.
    assertEquals(0, exit());
  }

  @Test
  void theStartUpOfAServerEndedFromCodeHasABoundedTimeToEnd() throws Exception {
    ServerHold role = stop.join();
    role.serving(drain("role", over()));
    long start = System.nanoTime();
    role.endProcess();
    assertEquals(0, exit());
    long ms = TimeUnit.NANOSECONDS.toMillis(System.nanoTime() - start);
    System.out.println("LAST-WRITES gave up after " + ms + " ms with a hook that does not return (1000 ms in all; bound 2000 ms)");
    assertTrue(ms >= 900 && ms < 2000, ms + " ms");
  }

  // ----- what main's end means -----

  @Test
  void aMainThatIsWaitedForAndFailsMakesTheStatusOne() throws Exception {
    ServerHold role = stop.join();
    MainRun run = role.besideMain();
    role.serving(drain("role", over()));
    assertTrue(run.enter());
    run.waitForMain();
    stop.signal("TERM", 15);
    assertTrue(run.ended(new IllegalStateException("main failed")));
    assertEquals(1, exit());
  }

  @Test
  void anInterruptionThatNoStopMadeIsAFailureOfMain() throws Exception {
    ServerHold role = stop.join();
    MainRun run = role.besideMain();
    role.serving(drain("role", over()));
    assertTrue(run.enter());
    assertTrue(run.ended(new InterruptedException("the application's own")));
    assertEquals(1, exit());
  }

  @Test
  void signalsAreCountedApartFromTheStopMainBegan() throws Exception {
    CountDownLatch waiting = new CountDownLatch(1);
    CountDownLatch end = new CountDownLatch(1);
    ServerHold role = stop.join();
    MainRun run = role.besideMain();
    role.serving(drain("role", awaited(waiting, end)));
    assertTrue(run.enter());
    assertTrue(run.ended(new IllegalStateException("main failed")));
    await(waiting);
    stop.signal("TERM", 15);
    assertEquals(List.of("drain role"), events, "the first signal changes nothing");
    stop.signal("INT", 2);
    assertEquals(List.of("drain role", "halt 130"), events);
    end.countDown();
    assertEquals(1, exit(), "the status main's end reserved");
  }

  @Test
  void mainIsNotEnteredOnceAStopHasBegun() throws Exception {
    ServerHold role = stop.join();
    MainRun run = role.besideMain();
    role.serving(drain("role", over()));
    stop.signal("TERM", 15);
    assertFalse(run.enter());
    assertTrue(run.ended(null));
    assertEquals(0, exit());
  }

  // ----- a server ended from code -----

  @Test
  void theEndOfTheServerBesideMainStopsNothing() throws Exception {
    ServerHold role = stop.join();
    MainRun run = role.besideMain();
    role.serving(drain("role", over()));
    run.onStop(() -> events.add("callback"));
    role.end();
    role.release();
    assertFalse(role.abandon(), "a hook that failed after its server's end from code failed the start");
    assertFalse(run.stopping());
    assertEquals(List.of(), events);
    Thread main = untilInterrupted(run);
    stop.signal("TERM", 15);
    main.join(30_000);
    assertEquals(0, exit());
    assertEquals(List.of("interrupt", "callback", "exit 0"), events, "the server that has ended is drained no more");
  }

  @Test
  void theEndOfTheOnlyServerDecidesTheStopAndItsHooksFailureIsWrittenFirst() throws Exception {
    ServerHold role = stop.join();
    role.serving(drain("role", over()));
    role.endProcess();
    assertFalse(role.abandon(), "the hook's failure came first");
    assertFalse(exited.isDone(), "the process ended with the hook's failure still to be written");
    events.add("logged");
    role.startUpOver();
    assertEquals(0, exit());
    assertTrue(events.indexOf("logged") < events.indexOf("exit 0"), events.toString());
  }

  // ----- a start-up that fails, and several runs -----

  @Test
  void aServerWhoseStartUpFailedFirstIsOutOfEveryLaterStopWithItsMain() throws Exception {
    ServerHold other = stop.join();
    other.serving(drain("other", over()));
    ServerHold role = stop.join();
    MainRun first = role.besideMain();
    role.serving(drain("role", over()));
    assertTrue(first.enter());
    first.onStop(() -> events.add("callback of the first run"));
    first.waitForMain();
    assertTrue(role.abandon());
    role.endProcess();
    role.end();
    assertTrue(role.abandon(), "the end of a server whose start-up had failed changed that");
    first.interrupt();
    assertTrue(Thread.currentThread().isInterrupted());
    assertFalse(first.ended(null));
    assertFalse(Thread.currentThread().isInterrupted(), "the caller of run was left interrupted");
    // The same thread runs the application again.
    ServerHold again = stop.join();
    MainRun second = again.besideMain();
    again.serving(drain("again", over()));
    assertTrue(second.enter());
    first.interrupt();
    assertFalse(Thread.currentThread().isInterrupted(), "the second main was interrupted for the first");
    second.onStop(() -> events.add("callback of the second run"));
    stop.signal("TERM", 15);
    // The second main, this thread, has not ended, and only the first had asked to be waited for.
    assertEquals(0, exited.orTimeout(30, TimeUnit.SECONDS).join());
    assertTrue(Thread.interrupted(), "the stop interrupts the second main");
    assertFalse(first.stopping());
    assertEquals(List.of("drain other", "drain again", "callback of the second run", "exit 0"), events);
  }

  @Test
  void aStartUpThatFailsAfterTheStopChangesNothing() throws Exception {
    ServerHold role = stop.join();
    role.serving(drain("role", over()));
    stop.signal("INT", 2);
    assertFalse(role.abandon());
    role.release();
    assertEquals(0, exit());
    assertEquals(List.of("drain role", "exit 0"), events);
  }

  @Test
  void theEndOfOneMainStopsTheOthersToo() throws Exception {
    ServerHold one = stop.join();
    MainRun ending = one.besideMain();
    one.serving(drain("one", over()));
    ServerHold two = stop.join();
    MainRun running = two.besideMain();
    two.serving(drain("two", over()));
    running.waitForMain();
    Thread main = untilInterrupted(running);
    assertTrue(ending.enter());
    assertTrue(ending.ended(null));
    main.join(30_000);
    assertEquals(0, exit(), "the interruption of the other main is no failure");
    assertEquals(List.of("drain one", "drain two", "interrupt", "exit 0"), events);
  }

  // ----- exceptions that do not answer -----

  /** Whether a stop has been decided: no server joins any more. */
  private boolean decided() {
    try {
      stop.join();
      return false;
    } catch (IllegalStateException refused) {
      return true;
    }
  }

  /**
   * An exception of the application that writes down each question it is asked, and whether that came
   * under the lock or before the stop's decision. The questions named by {@code silent} are answered
   * when {@link #answer} is opened, and not before.
   */
  private final class Asked extends IllegalStateException {
    private static final long serialVersionUID = 1L;
    private final transient List<String> silent;

    Asked(String... silent) {
      super("the application's own");
      this.silent = List.of(silent);
    }

    private void ask(String question) {
      if (Thread.holdsLock(stop)) {
        events.add(question + " under the lock");
      } else if (!decided()) {
        events.add(question + " before the decision");
      }
      asked.countDown();
      if (silent.contains(question)) {
        await(answer);
      }
    }

    @Override
    public Throwable getCause() {
      ask("cause");
      return null;
    }

    @Override
    public String getMessage() {
      ask("message");
      return super.getMessage();
    }
  }

  private final CountDownLatch asked = new CountDownLatch(1);
  private final CountDownLatch answer = new CountDownLatch(1);

  @AfterEach
  void everyExceptionAnswersInTheEnd() throws Exception {
    answer.countDown();
    StandardError.written().get(30, TimeUnit.SECONDS);
  }

  /** The exit's status, which comes within the time the stop has in all once there is nothing to wait for; {@code start} is before that. */
  private int exitInTime(String what, long start) throws Exception {
    int status = exit();
    long ms = TimeUnit.NANOSECONDS.toMillis(System.nanoTime() - start);
    System.out.println("SILENT " + what + ": exit " + status + " after " + ms + " ms (1000 ms in all; bound 2500 ms)");
    assertTrue(ms < 2500, "took " + ms + " ms");
    return status;
  }

  @Test
  void aMainThatThrewHasDecidedTheStopWhateverItsExceptionDoes() throws Exception {
    CountDownLatch waiting = new CountDownLatch(1);
    CountDownLatch end = new CountDownLatch(1);
    ServerHold role = stop.join();
    MainRun run = role.besideMain();
    role.serving(drain("role", awaited(waiting, end)));
    Thread main = main(() -> {
      assertTrue(run.enter());
      assertTrue(run.ended(new Asked("cause")));
    });
    main.start();
    await(asked);
    // The first signal, with the exception still silent: main was first.
    stop.signal("TERM", 15);
    end.countDown();
    await(waiting);
    assertEquals(1, exit(), "a signal after main threw made a success of it: " + events);
    assertEquals(List.of("drain role", "exit 1"), events);
  }

  @Test
  void aMainThatIsWaitedForAndDoesNotSayWhyItEndedHasFailedInTime() throws Exception {
    ServerHold role = stop.join();
    MainRun run = role.besideMain();
    role.serving(drain("role", over()));
    run.waitForMain();
    CountDownLatch entered = new CountDownLatch(1);
    Thread main = new Thread(() -> {
      assertTrue(run.enter());
      entered.countDown();
      try {
        new CountDownLatch(1).await();
      } catch (InterruptedException e) {
        run.ended(new Asked("cause"));
      }
    });
    main.start();
    await(entered);
    long start = System.nanoTime();
    stop.signal("TERM", 15);
    assertEquals(1, exitInTime("cause of a main waited for", start));
  }

  @Test
  void aStepWhoseFailureDoesNotSayWhatItIsHoldsUpNoOther() throws Exception {
    ServerHold throwing = stop.join();
    ServerHold failing = stop.join();
    ServerHold role = stop.join();
    MainRun run = role.besideMain();
    throwing.serving(() -> {
      throw new Asked("message");
    });
    failing.serving(() -> CompletableFuture.failedFuture(new Asked("message")));
    role.serving(drain("role", over()));
    run.onStop(() -> {
      throw new Asked("message");
    });
    run.onStop(() -> events.add("next callback"));
    long start = System.nanoTime();
    stop.signal("TERM", 15);
    assertEquals(0, exitInTime("message of two drains and a callback", start));
    assertEquals(List.of("drain role", "next callback", "exit 0"), events);
  }

  // ----- no server once a stop is decided -----

  @Test
  void noServerJoinsOnceAStopIsDecidedAndOneBeforeIsDrained() throws Exception {
    CountDownLatch waiting = new CountDownLatch(1);
    CountDownLatch end = new CountDownLatch(1);
    ServerHold role = stop.join();
    role.serving(drain("role", awaited(waiting, end)));
    ServerHold starting = stop.join();
    stop.signal("TERM", 15);
    await(waiting);
    IllegalStateException refused = assertThrows(IllegalStateException.class, stop::join);
    assertTrue(refused.getMessage().contains("the process is stopping"), refused.getMessage());
    starting.serving(drain("starting", over()));
    assertEquals(List.of("drain role", "drain starting"), events);
    end.countDown();
    assertEquals(0, exit());
  }

  @Test
  void aStartThatRacesTheDecisionIsDrainedOrRefused() throws Exception {
    int refused = 0;
    int times = 300;
    for (int i = 0; i < times; i++) {
      CompletableFuture<Integer> ended = new CompletableFuture<>();
      ProcessStop one = new ProcessStop(new ProcessStop.End() {
        @Override
        public void exit(int status) {
          ended.complete(status);
        }

        @Override
        public void halt(int status) {
          ended.completeExceptionally(new AssertionError("halt " + status));
        }
      });
      one.standBy(ProcessStopTest::startDaemon);
      one.join().serving(ProcessStopTest::over);
      CyclicBarrier together = new CyclicBarrier(2);
      CountDownLatch drained = new CountDownLatch(1);
      CompletableFuture<Boolean> joined = CompletableFuture.supplyAsync(() -> {
        try {
          together.await(30, TimeUnit.SECONDS);
          one.join().serving(() -> {
            drained.countDown();
            return over();
          });
          return true;
        } catch (IllegalStateException stopping) {
          return false;
        } catch (Exception e) {
          throw new AssertionError(e);
        }
      });
      together.await(30, TimeUnit.SECONDS);
      one.signal("TERM", 15);
      if (joined.get(30, TimeUnit.SECONDS)) {
        await(drained);
      } else {
        refused++;
      }
      assertEquals(0, ended.get(30, TimeUnit.SECONDS));
    }
    System.out.println("RACE " + refused + " of " + times + " starts refused, the others drained");
  }
}
