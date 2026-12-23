package caravan.rpc.internal.http;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.lang.ref.WeakReference;
import java.util.ArrayList;
import java.util.Collections;
import java.util.List;
import java.util.Random;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.concurrent.atomic.AtomicLong;
import org.junit.jupiter.api.Test;

/**
 * The timer that decides every deadline: a due task runs in time however many tasks are put in
 * beside it, tasks run in the order of their times, a cancelled one is let go, and nothing a task
 * throws ends the thread.
 */
class TimerTest {
  private static final int CROWD = 300_000;
  private static final Runnable NOTHING = () -> {};

  private static void crowd(Timer timer, int count) {
    for (int i = 0; i < count; i++) {
      timer.schedule(NOTHING, 30, TimeUnit.SECONDS);
    }
  }

  private static void await(CountDownLatch latch) {
    try {
      assertTrue(latch.await(20, TimeUnit.SECONDS), "not after 20 s");
    } catch (InterruptedException e) {
      throw new AssertionError(e);
    }
  }

  /** A timer that took every new task over before it looked for a due one would have none left by then. */
  @Test
  void aDueTaskRunsBeforeACrowdOfLaterOnesIsTakenOver() {
    Timer timer = new Timer("timer-test-crowd");
    crowd(timer, CROWD);
    AtomicBoolean crowdStillWaited = new AtomicBoolean();
    CountDownLatch ran = new CountDownLatch(1);
    timer.schedule(
        () -> {
          crowdStillWaited.set(timer.hasNew());
          ran.countDown();
        },
        0,
        TimeUnit.NANOSECONDS);
    timer.begin();
    await(ran);
    assertTrue(crowdStillWaited.get(), "the timer took the whole crowd over before it ran a due task");
  }

  /**
   * The same when the crowd comes after the due tasks. There are more of those than the timer runs
   * without looking at the new ones; the first holds it until the crowd is there.
   */
  @Test
  void tasksThatWereDueFirstRunBeforeACrowdIsTakenOver() {
    Timer timer = new Timer("timer-test-due-first");
    CountDownLatch held = new CountDownLatch(1);
    CountDownLatch crowdIsThere = new CountDownLatch(1);
    timer.schedule(
        () -> {
          held.countDown();
          await(crowdIsThere);
        },
        0,
        TimeUnit.NANOSECONDS);
    for (int i = 0; i < 1000; i++) {
      timer.schedule(NOTHING, 0, TimeUnit.NANOSECONDS);
    }
    AtomicBoolean crowdStillWaited = new AtomicBoolean();
    CountDownLatch ran = new CountDownLatch(1);
    timer.schedule(
        () -> {
          crowdStillWaited.set(timer.hasNew());
          ran.countDown();
        },
        0,
        TimeUnit.NANOSECONDS);
    timer.begin();
    await(held);
    crowd(timer, CROWD);
    crowdIsThere.countDown();
    await(ran);
    assertTrue(crowdStillWaited.get(), "the timer took the whole crowd over before it ran the tasks due first");
  }

  /**
   * The same by the clock: 600,000 tasks are there at once, and three threads add more until the
   * due one has run, or until there are 400,000 of theirs.
   */
  @Test
  void aDueTaskRunsInTimeWhileOthersKeepAdding() throws Exception {
    Timer timer = new Timer("timer-test-adding");
    CountDownLatch held = new CountDownLatch(1);
    CountDownLatch crowdIsThere = new CountDownLatch(1);
    timer.schedule(
        () -> {
          held.countDown();
          await(crowdIsThere);
        },
        0,
        TimeUnit.NANOSECONDS);
    timer.begin();
    await(held);
    crowd(timer, 2 * CROWD);
    AtomicInteger left = new AtomicInteger(400_000);
    CountDownLatch ran = new CountDownLatch(1);
    List<Thread> adding = new ArrayList<>();
    for (int i = 0; i < 3; i++) {
      Thread t =
          new Thread(
              () -> {
                while (ran.getCount() > 0 && left.getAndDecrement() > 0) {
                  timer.schedule(NOTHING, 30, TimeUnit.SECONDS);
                }
              },
              "timer-test-adds");
      t.start();
      adding.add(t);
    }
    AtomicLong late = new AtomicLong();
    long at = System.nanoTime() + TimeUnit.MILLISECONDS.toNanos(10);
    timer.schedule(
        () -> {
          late.set(System.nanoTime() - at);
          ran.countDown();
        },
        10,
        TimeUnit.MILLISECONDS);
    crowdIsThere.countDown();
    await(ran);
    for (Thread t : adding) {
      t.join();
    }
    long ms = TimeUnit.NANOSECONDS.toMillis(late.get());
    System.out.println("TIMER a due task beside a crowd ran " + ms + " ms late");
    assertTrue(ms < 200, "the task ran " + ms + " ms late");
  }

  @Test
  void tasksRunInTheOrderOfTheirTimesAndThenAsGiven() {
    Timer timer = new Timer("timer-test-order");
    int each = 5;
    List<Integer> delays = new ArrayList<>();
    for (int i = 0; i < 20 * each; i++) {
      delays.add(i / each);
    }
    Collections.shuffle(delays, new Random(11));
    List<Integer> ran = new ArrayList<>(); // by the timer thread alone, read after the latch
    List<Integer> expected = new ArrayList<>();
    CountDownLatch all = new CountDownLatch(delays.size());
    for (int i = 0; i < delays.size(); i++) {
      int task = i;
      timer.schedule(
          () -> {
            ran.add(task);
            all.countDown();
          },
          100 + 20L * delays.get(i),
          TimeUnit.MILLISECONDS);
    }
    for (int delay = 0; delay < 20; delay++) {
      for (int i = 0; i < delays.size(); i++) {
        if (delays.get(i) == delay) {
          expected.add(i);
        }
      }
    }
    timer.begin();
    await(all);
    assertEquals(expected, ran);
  }

  @Test
  void aCancelledTaskNeverRunsAndIsLetGo() throws Exception {
    Timer timer = new Timer("timer-test-cancel");
    AtomicInteger runs = new AtomicInteger();
    timer.begin();
    // One the timer has taken over, due in half a minute, and one that would come due in the test.
    List<WeakReference<?>> held = new ArrayList<>();
    List<Timer.Task> tasks = new ArrayList<>();
    for (long ms : new long[] {30_000, 150}) {
      give(timer, ms, runs, held, tasks);
    }
    Until.holds("both are taken over", () -> !timer.hasNew());
    tasks.forEach(Timer.Task::cancel);
    awaitCleared("the work of a cancelled task", held.get(0));
    awaitCleared("the work of a cancelled task", held.get(2));
    tasks.clear();
    CountDownLatch later = new CountDownLatch(1);
    timer.schedule(later::countDown, 250, TimeUnit.MILLISECONDS);
    await(later);
    assertEquals(0, runs.get(), "a cancelled task ran");
    awaitCleared("a cancelled task, after the timer woke", held.get(1));
    awaitCleared("a cancelled task, after the timer woke", held.get(3));
  }

  /** Apart, so that no frame of the test keeps the work or the task. */
  private static void give(Timer timer, long ms, AtomicInteger runs, List<WeakReference<?>> held, List<Timer.Task> tasks) {
    Runnable work = countingWork(runs);
    Timer.Task task = timer.schedule(work, ms, TimeUnit.MILLISECONDS);
    held.add(new WeakReference<>(work));
    held.add(new WeakReference<>(task));
    tasks.add(task);
  }

  private static Runnable countingWork(AtomicInteger runs) {
    byte[] large = new byte[1024];
    return () -> runs.addAndGet(large.length);
  }

  private static void awaitCleared(String what, WeakReference<?> ref) throws InterruptedException {
    Until.holds(
        what + " is let go",
        () -> {
          System.gc();
          return ref.get() == null;
        });
    assertNull(ref.get());
  }

  @Test
  void aTaskCancelledBeforeTheTimerBeganNeverRuns() {
    Timer timer = new Timer("timer-test-cancel-first");
    AtomicBoolean ran = new AtomicBoolean();
    timer.schedule(() -> ran.set(true), 0, TimeUnit.NANOSECONDS).cancel();
    CountDownLatch next = new CountDownLatch(1);
    timer.schedule(next::countDown, 0, TimeUnit.NANOSECONDS);
    timer.begin();
    await(next);
    assertFalse(ran.get(), "a cancelled task ran");
  }

  @Test
  void whateverATaskThrowsTheNextOnesRun() {
    Timer timer = new Timer("timer-test-throws");
    List<String> ran = new CopyOnWriteArrayList<>();
    CountDownLatch last = new CountDownLatch(1);
    AtomicBoolean noHeap = new AtomicBoolean(true);
    timer.schedule(
        () -> {
          ran.add("exception");
          throw new IllegalStateException("thrown by the test");
        },
        0,
        TimeUnit.NANOSECONDS);
    timer.schedule(
        () -> {
          ran.add("error");
          throw new AssertionError("thrown by the test");
        },
        0,
        TimeUnit.NANOSECONDS);
    timer.schedule(
        () -> {
          ran.add("no heap");
          if (noHeap.getAndSet(false)) {
            throw new OutOfMemoryError("thrown by the test");
          }
        },
        0,
        TimeUnit.NANOSECONDS);
    timer.schedule(
        () -> {
          ran.add("last");
          last.countDown();
        },
        0,
        TimeUnit.NANOSECONDS);
    timer.begin();
    await(last);
    assertEquals(List.of("exception", "error", "no heap", "no heap", "last"), ran);
  }

  @Test
  void beginningTwiceStartsOneThread() {
    Timer timer = new Timer("timer-test-twice");
    timer.begin();
    timer.begin();
    long threads = Thread.getAllStackTraces().keySet().stream().filter(t -> t.getName().equals("timer-test-twice")).count();
    assertEquals(1, threads);
  }
}
