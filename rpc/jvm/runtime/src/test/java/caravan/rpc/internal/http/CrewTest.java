package caravan.rpc.internal.http;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.function.Consumer;
import org.junit.jupiter.api.BeforeAll;
import org.junit.jupiter.api.Test;

/**
 * The threads that run callbacks: they show that they are exhausted however few the machine lets
 * them be, lose nothing meanwhile and recover; they grow at once to 64 and then one by one; and one
 * thread can make other deliveries from inside one that must wait.
 */
class CrewTest {
  /** Long enough that the crew adds no second thread in a test. */
  private static final long NEVER_MS = 600_000;

  @BeforeAll
  static void theHelperRuns() {
    Deliveries.ready();
  }

  private static void await(CountDownLatch latch) {
    try {
      assertTrue(latch.await(20, TimeUnit.SECONDS), "not after 20 s");
    } catch (InterruptedException e) {
      throw new AssertionError(e);
    }
  }

  /** Starts threads until {@code most} have been started, then throws as the JVM does when it has no more. */
  private static final class Machine implements Consumer<Thread> {
    final AtomicInteger started = new AtomicInteger();
    final AtomicInteger refusals = new AtomicInteger();
    final List<Long> times = new CopyOnWriteArrayList<>();
    volatile int most;

    Machine(int most) {
      this.most = most;
    }

    @Override
    public void accept(Thread t) {
      if (started.get() >= most) {
        refusals.incrementAndGet();
        throw new OutOfMemoryError("unable to create native thread (thrown by the test)");
      }
      times.add(System.nanoTime());
      started.incrementAndGet();
      t.start();
    }
  }

  @Test
  void fiveHeldThreadsAndNoMoreToBeHadShowAsExhaustionAndPass() throws Exception {
    Machine machine = new Machine(5);
    Crew crew = new Crew("test-few", 0, 0, 0, Deliveries.OWN_THREAD, machine);
    CountDownLatch release = new CountDownLatch(1);
    CountDownLatch holding = new CountDownLatch(5);
    for (int i = 0; i < 5; i++) {
      crew.add(
          new Delivery(
              thread -> {
                holding.countDown();
                await(release);
              }));
    }
    await(holding);
    assertFalse(crew.isStarved(0), "nothing waits");
    assertFalse(crew.isHeld(0), "nothing waits");

    List<AtomicInteger> runs = new ArrayList<>();
    Delivery first = null;
    for (int i = 0; i < 20; i++) {
      AtomicInteger n = new AtomicInteger();
      runs.add(n);
      Delivery d = new Delivery(thread -> n.incrementAndGet());
      first = first == null ? d : first;
      crew.add(d);
    }
    long waited = TimeUnit.MILLISECONDS.toNanos(150);
    boolean starved = false;
    boolean held = false;
    long from = System.nanoTime();
    while (!(starved && held)) {
      assertTrue(System.nanoTime() - from < TimeUnit.SECONDS.toNanos(10), "exhausted for 10 s: starved " + starved + ", held " + held);
      starved = crew.isStarved(waited);
      held = crew.isHeld(waited);
      long since = System.nanoTime() - first.since;
      assertTrue(!(starved || held) || since >= waited, "said to have waited 150 ms after " + since + " ns");
      Thread.sleep(1);
    }
    assertTrue(machine.refusals.get() > 0);
    assertEquals(5, machine.started.get());
    assertEquals(20, crew.waiting());
    assertFalse(crew.isStarved(TimeUnit.HOURS.toNanos(1)), "nothing has waited an hour");

    release.countDown();
    Until.holds("what waited has run", () -> runs.stream().allMatch(n -> n.get() > 0));
    assertFalse(crew.isStarved(0), "after the release");
    assertFalse(crew.isHeld(0), "after the release");
    assertEquals(0, crew.waiting());
    assertEquals(5, machine.started.get());

    machine.most = Integer.MAX_VALUE;
    CountDownLatch again = new CountDownLatch(1);
    CountDownLatch eight = new CountDownLatch(8);
    for (int i = 0; i < 8; i++) {
      crew.add(
          new Delivery(
              thread -> {
                eight.countDown();
                await(again);
              }));
    }
    await(eight); // more at once than the five there were
    assertFalse(crew.isStarved(0), "threads can be had again");
    again.countDown();
    for (AtomicInteger n : runs) {
      assertEquals(1, n.get(), "each delivery is made once");
    }
  }

  /** Held threads alone are no exhaustion: the crew is only slow to add one here, and could. */
  @Test
  void oneHeldThreadIsNoExhaustionWhileMoreCanBeHad() throws Exception {
    Crew crew = new Crew("test-more", 0, NEVER_MS, 0, Deliveries.OWN_THREAD);
    CountDownLatch holding = new CountDownLatch(1);
    CountDownLatch release = new CountDownLatch(1);
    CountDownLatch second = new CountDownLatch(1);
    crew.add(
        new Delivery(
            thread -> {
              holding.countDown();
              await(release);
            }));
    await(holding);
    crew.add(new Delivery(thread -> second.countDown()));
    Until.holds("the second has waited", () -> crew.firstHasWaited(TimeUnit.MILLISECONDS.toNanos(20)));
    assertFalse(crew.isStarved(0));
    assertFalse(crew.isHeld(0));
    release.countDown();
    await(second);
  }

  @Test
  void aThreadThatWaitsMakesOtherDeliveriesUntilItNeedNot() throws Exception {
    Crew crew = new Crew("test-serve", 0, NEVER_MS, 0, Deliveries.OWN_THREAD);
    List<String> order = new CopyOnWriteArrayList<>();
    List<Thread> threads = new CopyOnWriteArrayList<>();
    AtomicBoolean over = new AtomicBoolean();
    CountDownLatch added = new CountDownLatch(1);
    CountDownLatch all = new CountDownLatch(1);
    crew.add(
        new Delivery(
            thread -> {
              order.add("outer begins");
              threads.add(Thread.currentThread());
              await(added);
              crew.serveUntil(over::get);
              order.add("outer goes on");
            }));
    crew.add(
        new Delivery(
            thread -> {
              order.add("second");
              threads.add(Thread.currentThread());
            }));
    crew.add(
        new Delivery(
            thread -> {
              order.add("third");
              threads.add(Thread.currentThread());
              over.set(true);
            }));
    crew.add(
        new Delivery(
            thread -> {
              order.add("fourth");
              threads.add(Thread.currentThread());
              all.countDown();
            }));
    added.countDown();
    await(all);
    assertEquals(List.of("outer begins", "second", "third", "outer goes on", "fourth"), order);
    assertEquals(1, threads.stream().distinct().count(), "one thread made them all");
  }

  /** With nothing else to do, the condition is looked at again and again. */
  @Test
  void aThreadThatWaitsReturnsPromptlyOnceItNeedNot() throws Exception {
    Crew crew = new Crew("test-prompt", 0, NEVER_MS, 0, Deliveries.OWN_THREAD);
    AtomicBoolean over = new AtomicBoolean();
    CountDownLatch serving = new CountDownLatch(1);
    CountDownLatch returned = new CountDownLatch(1);
    crew.add(
        new Delivery(
            thread -> {
              crew.serveUntil(
                  () -> {
                    serving.countDown();
                    return over.get();
                  });
              returned.countDown();
            }));
    await(serving);
    assertFalse(returned.await(30, TimeUnit.MILLISECONDS), "it returned before it could");
    long from = System.nanoTime();
    over.set(true);
    await(returned);
    long ms = TimeUnit.NANOSECONDS.toMillis(System.nanoTime() - from);
    assertTrue(ms < 200, "it returned after " + ms + " ms");
  }

  /** Each delivery waits for something that never comes, so each is made inside the one before it. */
  @Test
  void aThreadGivesUpWaitingAtTheDeepest() {
    Crew crew = new Crew("test-deep", 0, NEVER_MS, 16L << 20, Deliveries.OWN_THREAD);
    AtomicInteger made = new AtomicInteger();
    AtomicInteger gaveUpAt = new AtomicInteger();
    AtomicBoolean over = new AtomicBoolean();
    CountDownLatch outermostReturned = new CountDownLatch(1);
    crew.add(new Delivery(new Nested(crew, made, gaveUpAt, over, outermostReturned)));
    await(outermostReturned);
    assertEquals(Crew.DEEPEST + 1, gaveUpAt.get(), "the delivery inside the most that may be open");
  }

  /** Adds one more like itself, then waits for {@code over}, which only one that could not wait sets. */
  private record Nested(Crew crew, AtomicInteger made, AtomicInteger gaveUpAt, AtomicBoolean over, CountDownLatch outermostReturned)
      implements Consumer<Ender> {
    @Override
    public void accept(Ender thread) {
      if (over.get()) {
        return;
      }
      int number = made.incrementAndGet();
      crew.add(new Delivery(this));
      crew.serveUntil(over::get);
      if (!over.get()) {
        gaveUpAt.set(number);
        over.set(true);
      }
      if (number == 1) {
        outermostReturned.countDown();
      }
    }
  }

  @Test
  void theCrewGrowsAtOnceTo64AndThenByOneEvery20Ms() throws Exception {
    Machine machine = new Machine(Integer.MAX_VALUE);
    Crew crew = new Crew("test-grow", 0, 0, 0, Deliveries.OWN_THREAD, machine);
    CountDownLatch release = new CountDownLatch(1);
    CountDownLatch holding = new CountDownLatch(70);
    long from = System.nanoTime();
    for (int i = 0; i < 70; i++) {
      crew.add(
          new Delivery(
              thread -> {
                holding.countDown();
                await(release);
              }));
    }
    await(holding);
    release.countDown();
    assertEquals(70, machine.started.get());
    long at64 = TimeUnit.NANOSECONDS.toMillis(machine.times.get(63) - from);
    assertTrue(at64 < 200, "64 threads after " + at64 + " ms");
    for (int beyond = 1; beyond <= 6; beyond++) {
      long after = machine.times.get(63 + beyond) - from;
      assertTrue(after >= TimeUnit.MILLISECONDS.toNanos(20L * beyond), "thread " + (64 + beyond) + " after " + after + " ns");
    }
  }

  @Test
  void whateverADeliveryThrowsItsThreadGoesOnAsItWas() {
    Crew crew = new Crew("test-throws", 1, NEVER_MS, 0, Deliveries.OWN_THREAD);
    crew.begin();
    List<Thread> threads = new CopyOnWriteArrayList<>();
    List<Throwable> thrown = List.of(new IllegalStateException("thrown by the test"), new AssertionError("thrown by the test"),
        new OutOfMemoryError("thrown by the test"));
    ClassLoader own = Crew.class.getClassLoader();
    List<ClassLoader> loaders = new CopyOnWriteArrayList<>();
    AtomicBoolean interrupted = new AtomicBoolean();
    for (Throwable t : thrown) {
      crew.add(
          new Delivery(
              thread -> {
                threads.add(Thread.currentThread());
                loaders.add(Thread.currentThread().getContextClassLoader());
                interrupted.compareAndSet(false, Thread.currentThread().isInterrupted());
                Thread.currentThread().setContextClassLoader(null);
                Thread.currentThread().interrupt();
                CrewTest.<RuntimeException>rethrow(t);
              }));
    }
    CountDownLatch last = new CountDownLatch(1);
    crew.add(
        new Delivery(
            thread -> {
              threads.add(Thread.currentThread());
              loaders.add(Thread.currentThread().getContextClassLoader());
              interrupted.compareAndSet(false, Thread.currentThread().isInterrupted());
              last.countDown();
            }));
    await(last);
    assertEquals(4, threads.size());
    assertEquals(1, threads.stream().distinct().count(), "one thread made them all");
    for (ClassLoader loader : loaders) {
      assertSame(own, loader, "a delivery's class loader stayed on the thread");
    }
    assertFalse(interrupted.get(), "a delivery's interrupt stayed on the thread");
  }

  @SuppressWarnings("unchecked")
  private static <T extends Throwable> void rethrow(Throwable t) throws T {
    throw (T) t;
  }
}
