package caravan.rpc.internal.report;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.lang.ref.WeakReference;
import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.Semaphore;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.stream.Collectors;
import java.util.stream.IntStream;
import org.junit.jupiter.api.Test;

/**
 * The reports' queue: what was queued before {@link ReportQueue#written()} was asked is written when
 * its future is done, and what finds the queue full is lost, counted and told in its place.
 */
class ReportQueueTest {
  private static final int MOST = ReportQueue.MOST_WAITING;
  private static final int KEPT = ReportQueue.KEPT_PLACES;

  private final List<String> ran = new CopyOnWriteArrayList<>();
  private final ReportQueue queue = new ReportQueue(lost -> ran.add("lost " + lost));
  /** One permit for each report of {@link #stepped} that may go on. */
  private final Semaphore steps = new Semaphore(0);

  private Runnable report(String name) {
    return () -> ran.add(name);
  }

  /** Queues a report that waits for a step, and waits until it is the one being made: it takes no place any more. */
  private void stuck(String name) throws InterruptedException {
    CountDownLatch running = new CountDownLatch(1);
    queue.execute(stepped(name, running));
    assertTrue(running.await(10, TimeUnit.SECONDS));
  }

  private Runnable stepped(String name, CountDownLatch running) {
    return () -> {
      running.countDown();
      steps.acquireUninterruptibly();
      ran.add(name);
    };
  }

  /** Queues a report that holds on to some state, and nothing else does. */
  private WeakReference<Object> stateful(int number) {
    Object state = new byte[64];
    queue.execute(() -> ran.add("r" + number + (state == null ? " without its state" : "")));
    return new WeakReference<>(state);
  }

  private static List<String> names(String prefix, int count) {
    return IntStream.range(0, count).mapToObj(i -> prefix + i).collect(Collectors.toList());
  }

  private void await(CompletableFuture<Void> written) throws Exception {
    written.get(10, TimeUnit.SECONDS);
  }

  @Test
  void writtenIsDoneOnceTheReportsQueuedBeforeItHaveRun() throws Exception {
    stuck("first");
    queue.execute(report("second"));
    CompletableFuture<Void> written = queue.written();
    assertFalse(written.isDone(), "asked behind a held report, without waiting for it");
    steps.release();
    await(written);
    assertEquals(List.of("first", "second"), ran);
  }

  @Test
  void writtenIsDoneWhenNothingWasQueued() throws Exception {
    await(new ReportQueue(lost -> {}).written());
  }

  @Test
  void writtenWaitsForTheReportBeingMade() throws Exception {
    stuck("only");
    CompletableFuture<Void> written = queue.written();
    assertFalse(written.isDone(), "the report was still being made");
    steps.release();
    await(written);
    assertEquals(List.of("only"), ran);
  }

  @Test
  void aFloodKeepsItsFirstReportsInOrderAndSaysHowManyWereLost() throws Exception {
    int flood = 10_000;
    stuck("first");
    List<WeakReference<Object>> held = new ArrayList<>();
    long start = System.nanoTime();
    for (int i = 0; i < flood; i++) {
      held.add(stateful(i));
    }
    long ms = TimeUnit.NANOSECONDS.toMillis(System.nanoTime() - start);
    System.out.println("FLOOD " + flood + " reports given to a stuck queue in " + ms + " ms (bound 5000 ms)");
    assertTrue(ms < 5000, "a caller was held: " + ms + " ms");
    CompletableFuture<Void> written = queue.written();
    assertFalse(written.isDone());
    long until = System.nanoTime() + TimeUnit.SECONDS.toNanos(20);
    long retained;
    do {
      System.gc();
      retained = held.stream().filter(one -> one.get() != null).count();
    } while (retained > MOST && System.nanoTime() < until);
    System.out.println("FLOOD retains " + retained + " reports (bound " + MOST + ")");
    assertEquals(MOST, retained, "what the queue holds on to");
    assertEquals(List.of(), ran);
    steps.release();
    await(written);
    List<String> expected = new ArrayList<>(List.of("first"));
    expected.addAll(names("r", MOST));
    expected.add("lost " + (flood - MOST));
    assertEquals(expected, ran);
  }

  @Test
  void aReportLostAfterWrittenWasAskedDoesNotHoldItAndIsStillCounted() throws Exception {
    stuck("first");
    names("r", MOST + 1).forEach(name -> queue.execute(report(name)));
    CompletableFuture<Void> written = queue.written();
    queue.execute(report("late"));
    assertFalse(written.isDone());
    steps.release();
    await(written);
    assertEquals("lost 2", ran.get(ran.size() - 1));
    queue.execute(report("after"));
    await(queue.written());
    assertEquals("after", ran.get(ran.size() - 1));
  }

  @Test
  void keptReportsHavePlacesThatAFloodDoesNotTake() throws Exception {
    stuck("first");
    names("r", MOST + 5).forEach(name -> queue.execute(report(name)));
    queue.executeKept(report("k0"));
    queue.execute(report("lost between"));
    names("more", KEPT + 2).forEach(name -> queue.executeKept(report(name)));
    CompletableFuture<Void> written = queue.written();
    steps.release();
    await(written);
    List<String> expected = new ArrayList<>(List.of("first"));
    expected.addAll(names("r", MOST));
    expected.addAll(List.of("lost 5", "k0", "lost 1"));
    expected.addAll(names("more", KEPT - 1));
    expected.add("lost 3");
    assertEquals(expected, ran);
  }

  @Test
  void twoOverflowsAreToldEachInItsPlace() throws Exception {
    stuck("first");
    CountDownLatch second = new CountDownLatch(1);
    queue.execute(stepped("second", second));
    names("r", MOST - 1).forEach(name -> queue.execute(report(name)));
    names("lost", 5).forEach(name -> queue.execute(report(name)));
    steps.release();
    assertTrue(second.await(10, TimeUnit.SECONDS)); // one place is free
    queue.execute(report("between"));
    names("lost again", 3).forEach(name -> queue.execute(report(name)));
    CompletableFuture<Void> written = queue.written();
    steps.release();
    await(written);
    List<String> expected = new ArrayList<>(List.of("first", "second"));
    expected.addAll(names("r", MOST - 1));
    expected.addAll(List.of("lost 5", "between", "lost 3"));
    assertEquals(expected, ran);
  }

  @Test
  void aReportWithNoThreadToMakeItIsLostAndTheNextTriesAgain() throws Exception {
    AtomicBoolean threads = new AtomicBoolean();
    ReportQueue starved = new ReportQueue(lost -> ran.add("lost " + lost), thread -> {
      if (!threads.get()) {
        throw new OutOfMemoryError("unable to create native thread");
      }
      thread.start();
    });
    starved.execute(report("no thread"));
    starved.executeKept(report("no thread either"));
    assertTrue(starved.written().isDone(), "waits for what will never run");
    threads.set(true);
    starved.execute(report("next"));
    await(starved.written());
    assertEquals(List.of("next"), ran);
  }

  @Test
  void aReportThatFailsHoldsUpNothing() throws Exception {
    queue.execute(() -> {
      Thread.currentThread().interrupt();
      throw new AssertionError("a report failed");
    });
    queue.execute(report("next"));
    await(queue.written());
    assertEquals(List.of("next"), ran);
  }

  @Test
  void itsThreadIsADaemonOfItsOwnThatGoesWhenIdle() throws Exception {
    CompletableFuture<Thread> made = new CompletableFuture<>();
    queue.execute(() -> made.complete(Thread.currentThread()));
    Thread thread = made.get(10, TimeUnit.SECONDS);
    assertTrue(thread.isDaemon());
    assertEquals("caravan-rpc-reporter", thread.getName());
    thread.join(20_000);
    assertFalse(thread.isAlive(), "it stays with nothing to do");
    queue.execute(report("again"));
    await(queue.written());
    assertEquals(List.of("again"), ran);
  }
}
