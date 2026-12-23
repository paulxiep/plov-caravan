package caravan.rpc.internal.http;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertInstanceOf;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.net.InetAddress;
import java.net.URI;
import java.net.UnknownHostException;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Queue;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.ConcurrentLinkedQueue;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.Executor;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.RejectedExecutionException;
import java.util.concurrent.Semaphore;
import java.util.concurrent.ThreadLocalRandom;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.concurrent.atomic.AtomicInteger;
import org.junit.jupiter.api.BeforeAll;
import org.junit.jupiter.api.Test;

/**
 * The bound on calls in flight when threads cannot be started: waiting calls keep their order, a
 * start that throws and runs all the same counts once, and no slot is lost or made up. Each call's
 * I/O here is its name lookup, which the test holds as long as it likes and then fails.
 */
class AdmissionTest {
  @BeforeAll
  static void theHelperRuns() {
    Deliveries.ready();
  }

  /** Records each call that runs by its host's name, and holds those it was told to until they are let go. */
  private static final class Lookups implements NameResolver {
    final List<String> ran = new CopyOnWriteArrayList<>();
    final Map<String, CountDownLatch> holds = new ConcurrentHashMap<>();

    void hold(String host) {
      holds.put(host, new CountDownLatch(1));
    }

    void letGo(String host) {
      holds.get(host).countDown();
    }

    @Override
    public InetAddress resolve(String host) throws UnknownHostException {
      ran.add(host);
      CountDownLatch hold = holds.get(host);
      if (hold != null) {
        await(hold);
      }
      throw new UnknownHostException(host);
    }
  }

  private static void await(CountDownLatch latch) {
    try {
      assertTrue(latch.await(20, TimeUnit.SECONDS), "not after 20 s");
    } catch (InterruptedException e) {
      throw new AssertionError(e);
    }
  }

  private static HttpTransport transport(int bound, NameResolver lookups, Executor executor) {
    HttpTransport.Settings settings = HttpTransport.Settings.defaults().withMaxInFlight(bound).withResolver(lookups);
    return new HttpTransport(settings.withThreads(HttpTransport.Threads.PLATFORM), executor);
  }

  private static Request request(String host) {
    URI peer = URI.create("http://" + host + ":9");
    return new Request(peer, "/x", List.of(), new byte[0], System.nanoTime() + TimeUnit.SECONDS.toNanos(60), null);
  }

  /** A call given to the bound itself, without a deadline's timer. */
  private static Call call(HttpTransport transport, String host) {
    Request request = request(host);
    return new Call(transport, PeerAddress.parse(request.peer()), new byte[0], request, outcome -> {});
  }

  private static Thread start(Runnable work) {
    Thread t = new Thread(work, "admission-test-io");
    t.setDaemon(true);
    t.start();
    return t;
  }

  /** That {@code slots} calls can run at once, and not one more. */
  private static void assertFree(HttpTransport transport, Lookups lookups, int slots) throws InterruptedException {
    for (int i = 0; i <= slots; i++) {
      lookups.hold("probe" + i);
    }
    for (int i = 0; i < slots; i++) {
      transport.admission().submit(call(transport, "probe" + i));
    }
    for (int i = 0; i < slots; i++) {
      String host = "probe" + i;
      Until.holds("a slot is free for " + host, () -> lookups.ran.contains(host));
    }
    transport.admission().submit(call(transport, "probe" + slots));
    assertEquals(1, transport.waiting(), "more than " + slots + " slots");
    for (int i = 0; i <= slots; i++) {
      lookups.letGo("probe" + i);
    }
    Until.holds("the last one runs", () -> lookups.ran.contains("probe" + slots) && transport.inFlight() == 0);
  }

  /** The helper is held meanwhile, so the refused call is not tried again before the later one has come. */
  @Test
  void aCallWhoseStartFailedOnceRunsBeforeALaterOne() throws Exception {
    Lookups lookups = new Lookups();
    AtomicBoolean refuse = new AtomicBoolean();
    List<Thread> io = new CopyOnWriteArrayList<>();
    HttpTransport transport =
        transport(
            1,
            lookups,
            work -> {
              if (refuse.getAndSet(false)) {
                throw new RejectedExecutionException("thrown by the test");
              }
              io.add(start(work));
            });
    lookups.hold("a");
    transport.admission().submit(call(transport, "a"));
    transport.admission().submit(call(transport, "b"));
    assertEquals(1, transport.waiting());
    CountDownLatch helperHeld = new CountDownLatch(1);
    CountDownLatch letHelperGo = new CountDownLatch(1);
    IoThreads.HELPER.schedule(
        () -> {
          helperHeld.countDown();
          await(letHelperGo);
        },
        0,
        TimeUnit.NANOSECONDS);
    try {
      await(helperHeld);
      refuse.set(true);
      lookups.letGo("a");
      io.get(0).join(); // it gave its slot back, and could not start the next
      assertEquals(false, refuse.get(), "a start was refused");
      assertEquals(1, transport.waiting(), "the refused call waits again");
      transport.admission().submit(call(transport, "c"));
    } finally {
      letHelperGo.countDown();
    }
    Until.holds("all three have run", () -> lookups.ran.size() == 3);
    assertEquals(List.of("a", "b", "c"), lookups.ran);
  }

  /** The first start queues the work and throws; the call is started again and both pieces of work are run. */
  @Test
  void aStartThatThrewAfterQueueingTheWorkRunsTheCallOnce() throws Exception {
    Lookups lookups = new Lookups();
    AtomicInteger throwing = new AtomicInteger();
    Queue<Runnable> queued = new ConcurrentLinkedQueue<>();
    HttpTransport transport =
        transport(
            1,
            lookups,
            work -> {
              if (throwing.get() > 0) {
                throwing.decrementAndGet();
                queued.add(work);
                throw new OutOfMemoryError("thrown by the test");
              }
              start(work);
            });
    lookups.hold("a");
    lookups.hold("b");
    transport.admission().submit(call(transport, "a"));
    transport.admission().submit(call(transport, "b"));
    throwing.set(1);
    lookups.letGo("a");
    Until.holds("the second call runs", () -> lookups.ran.contains("b"));
    assertEquals(1, queued.size(), "a start threw");
    queued.remove().run(); // would run the call again, on this thread
    transport.admission().submit(call(transport, "c"));
    assertEquals(1, transport.waiting(), "the second call holds the one slot");
    assertEquals(List.of("a", "b"), lookups.ran);
    lookups.letGo("b");
    Until.holds("the third call runs", () -> lookups.ran.size() == 3 && transport.inFlight() == 0);
    assertEquals(List.of("a", "b", "c"), lookups.ran);

    // At the call itself the refusal stands: the work that was queued does nothing when it runs.
    throwing.set(1);
    assertThrows(RejectedExecutionException.class, () -> transport.admission().submit(call(transport, "d")));
    queued.remove().run();
    assertEquals(3, lookups.ran.size(), "a refused call ran");
    assertFree(transport, lookups, 1);
  }

  @Test
  void aStartThatThrewAfterTheWorkBeganIsNoRefusal() throws Exception {
    Lookups lookups = new Lookups();
    AtomicBoolean throwing = new AtomicBoolean(true);
    HttpTransport transport =
        transport(
            1,
            lookups,
            work -> {
              start(work);
              if (throwing.getAndSet(false)) {
                awaitBegun(work);
                throw new OutOfMemoryError("thrown by the test");
              }
            });
    lookups.hold("a");
    transport.admission().submit(call(transport, "a"));
    transport.admission().submit(call(transport, "b"));
    assertEquals(1, transport.waiting(), "the first call holds the one slot");
    lookups.letGo("a");
    Until.holds("both have run", () -> lookups.ran.size() == 2 && transport.inFlight() == 0);
    assertEquals(List.of("a", "b"), lookups.ran);
    assertFree(transport, lookups, 1);
  }

  private static void awaitBegun(Runnable launch) {
    while (!((Admission.Launch) launch).decided.get()) {
      Thread.onSpinWait();
    }
  }

  @Test
  void aCallRefusedAtOnceLeavesItsSlotFree() throws Exception {
    for (Throwable failure : List.of(new OutOfMemoryError("thrown by the test"), new RejectedExecutionException("thrown by the test"))) {
      Lookups lookups = new Lookups();
      AtomicBoolean throwing = new AtomicBoolean(true);
      HttpTransport transport =
          transport(
              2,
              lookups,
              work -> {
                if (throwing.get()) {
                  AdmissionTest.<RuntimeException>rethrow(failure);
                }
                start(work);
              });
      for (int i = 0; i < 5; i++) {
        RejectedExecutionException refusal =
            assertThrows(RejectedExecutionException.class, () -> transport.admission().submit(call(transport, "refused")));
        assertEquals(failure, refusal.getCause());
      }
      assertEquals(0, transport.waiting());
      throwing.set(false);
      assertFree(transport, lookups, 2);
      assertEquals(false, lookups.ran.contains("refused"));
    }
  }

  @SuppressWarnings("unchecked")
  private static <T extends Throwable> void rethrow(Throwable t) throws T {
    throw (T) t;
  }

  /** One call of the crowd: how often it ran and how it ended. */
  private static final class Counted {
    final AtomicInteger runs = new AtomicInteger();
    final AtomicInteger outcomes = new AtomicInteger();
    volatile Outcome outcome;
  }

  /**
   * Four threads start calls for three seconds while one start in fifty fails in one of three ways,
   * and abort some. Few enough are open that some find no other waiting and some do.
   */
  @Test
  void noSlotIsLostOrMadeUpWhileStartsFailAtRandom() throws Exception {
    int bound = 4;
    Map<String, Counted> calls = new ConcurrentHashMap<>();
    AtomicInteger running = new AtomicInteger();
    AtomicInteger mostRunning = new AtomicInteger();
    AtomicInteger failedStarts = new AtomicInteger();
    AtomicBoolean failing = new AtomicBoolean(true);
    Lookups probes = new Lookups();
    NameResolver lookups =
        host -> {
          Counted c = calls.get(host);
          if (c == null) {
            return probes.resolve(host);
          }
          c.runs.incrementAndGet();
          mostRunning.accumulateAndGet(running.incrementAndGet(), Math::max);
          try {
            if (ThreadLocalRandom.current().nextInt(4) == 0) {
              Thread.sleep(1);
            }
          } catch (InterruptedException e) {
            throw new AssertionError(e);
          } finally {
            running.decrementAndGet();
          }
          throw new UnknownHostException(host);
        };
    ExecutorService threads =
        Executors.newCachedThreadPool(
            r -> {
              Thread t = new Thread(r, "admission-test-io");
              t.setDaemon(true);
              return t;
            });
    HttpTransport transport =
        transport(
            bound,
            lookups,
            work -> {
              int way = failing.get() ? ThreadLocalRandom.current().nextInt(150) : 3;
              if (way >= 3) {
                threads.execute(work);
                return;
              }
              failedStarts.incrementAndGet();
              if (way > 0) {
                threads.execute(work);
              }
              if (way > 1) {
                awaitBegun(work);
              }
              throw new RejectedExecutionException("thrown by the test");
            });
    Semaphore open = new Semaphore(6);
    AtomicInteger numbers = new AtomicInteger();
    long until = System.nanoTime() + TimeUnit.SECONDS.toNanos(3);
    List<Thread> starters = new ArrayList<>();
    for (int i = 0; i < 4; i++) {
      starters.add(
          start(
              () -> {
                while (System.nanoTime() - until < 0) {
                  open.acquireUninterruptibly();
                  String host = "call" + numbers.incrementAndGet();
                  Counted c = new Counted();
                  calls.put(host, c);
                  Exchange exchange =
                      transport.start(
                          request(host),
                          outcome -> {
                            c.outcome = outcome;
                            if (c.outcomes.getAndIncrement() == 0) {
                              open.release();
                            }
                          });
                  if (ThreadLocalRandom.current().nextInt(10) == 0) {
                    exchange.abort();
                  }
                }
              }));
    }
    for (Thread t : starters) {
      t.join();
    }
    failing.set(false);
    Until.holds("every call has ended", () -> open.availablePermits() == 6 && transport.inFlight() == 0 && transport.waiting() == 0);
    int refused = 0;
    int aborted = 0;
    int ran = 0;
    for (Map.Entry<String, Counted> e : calls.entrySet()) {
      Counted c = e.getValue();
      assertEquals(1, c.outcomes.get(), e.getKey() + " outcomes");
      if (c.outcome instanceof Outcome.Refused) {
        refused++;
        assertEquals(0, c.runs.get(), e.getKey() + " was refused and ran");
      } else if (c.outcome instanceof Outcome.Aborted) {
        aborted++;
        assertTrue(c.runs.get() <= 1, e.getKey() + " ran " + c.runs.get() + " times");
      } else {
        ran++;
        assertInstanceOf(Outcome.NotSent.class, c.outcome, e.getKey());
        assertEquals(1, c.runs.get(), e.getKey() + " runs");
      }
    }
    System.out.println("ADMISSION calls " + calls.size() + ": ran " + ran + ", refused " + refused + ", aborted " + aborted + "; failed starts "
        + failedStarts + ", most at once " + mostRunning);
    assertTrue(ran > 0 && refused > 0 && aborted > 0, "ran " + ran + ", refused " + refused + ", aborted " + aborted);
    assertTrue(failedStarts.get() > refused, "every failed start ended its call");
    assertEquals(bound, mostRunning.get(), "the most that ran at once");
    assertFree(transport, probes, bound);
    threads.shutdown();
  }
}
