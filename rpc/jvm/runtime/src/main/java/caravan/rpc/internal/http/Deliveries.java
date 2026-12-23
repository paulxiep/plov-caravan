package caravan.rpc.internal.http;

import java.util.concurrent.TimeUnit;
import java.util.concurrent.locks.ReentrantLock;
import java.util.function.BooleanSupplier;

/**
 * How a call that its own I/O thread did not end is ended, and where the application's functions
 * run then. A call is ended on a virtual thread, or on the ending thread when that has not begun
 * after 20 ms, cannot be started, or there are none.
 *
 * <p>The ending thread hands on all that the application attached, so it ends every call in time
 * however many functions block and however few threads the machine has left. A function attached in the
 * very instant a call ends can still come to it; another ending thread is then added after 20 ms.
 * What the application attached to a call goes to the callback threads. What the JDK would run on the
 * ending thread (see {@link Ender#handOn}) goes to the combined threads: until one of them has begun it, the ending thread
 * cannot leave that call's completion, and ends other calls from inside it.
 *
 * <p>These threads are shared by every transport of the JVM, and so is the overload they show.
 */
final class Deliveries {
  /** The callbacks that may wait for a thread before new calls are refused, once the first has waited a second. */
  static final int MOST_WAITING = 10_000;

  private static final long WAITED_NANOS = TimeUnit.SECONDS.toNanos(1);
  private static final long HELD_NANOS = TimeUnit.MILLISECONDS.toNanos(100);
  private static final long PATIENCE_MS = 20;
  private static final long ENDING_STACK_BYTES = 16L << 20; // reserved, not used, unless calls nest deep

  /** For a thread of the call's own: it may run everything, and has help when something holds it. */
  static final Ender OWN_THREAD =
      new Ender() {
        @Override
        public boolean mayRun() {
          return true;
        }

        @Override
        public void handOn(Functions combined, Functions callbacks) {
          if (combined.any()) {
            helpLater(combined, callbacks);
          }
        }
      };

  /** For the ending thread. */
  private static final Ender STAYS_FREE =
      new Ender() {
        @Override
        public boolean mayRun() {
          return false;
        }

        @Override
        public void handOn(Functions combined, Functions callbacks) {
          if (callbacks.any()) {
            Delivery d = new Delivery(thread -> callbacks.run());
            if (IoThreads.VIRTUAL != null) {
              virtualFirst(CALLBACKS, d, () -> {});
            } else {
              CALLBACKS.add(d);
            }
          }
          if (combined.any()) {
            runCombined(combined);
            ENDING.serveUntil(seenTwice(() -> !combined.any()));
          }
        }
      };

  private static final Crew CALLBACKS = new Crew("callback", 0, 0, 0, OWN_THREAD);
  private static final Crew COMBINED = new Crew("combined", 1, PATIENCE_MS, 0, OWN_THREAD);
  /** One thread. More are added when a call has waited 20 ms for it. */
  private static final Crew ENDING = new Crew("ending", 1, PATIENCE_MS, ENDING_STACK_BYTES, STAYS_FREE);

  private static final ReentrantLock BEGINNING = new ReentrantLock();
  private static volatile boolean begun;

  private Deliveries() {}

  /**
   * Has the threads that ending a call needs, so that it never waits for a new one. Throws what the
   * JVM throws when it cannot start them; the next call tries again. The first calls may come together
   * on virtual threads: those that wait here park, so that the one that begins has a carrier to go on.
   */
  static void ready() {
    if (begun) {
      return;
    }
    BEGINNING.lock();
    try {
      if (!begun) {
        IoThreads.TIMER.begin();
        IoThreads.HELPER.begin();
        ENDING.begin();
        COMBINED.begin();
        begun = true;
      }
    } finally {
      BEGINNING.unlock();
    }
  }

  /**
   * Why no new call can be taken now, or null. Read when a call is made, so it sheds load and is no
   * limit on memory: the calls open at that moment still end, and their callbacks still queue.
   */
  static String overload() {
    int waiting = CALLBACKS.waiting();
    if ((waiting >= MOST_WAITING && CALLBACKS.firstHasWaited(WAITED_NANOS)) || CALLBACKS.isStarved(WAITED_NANOS)) {
      return "the callbacks of " + waiting + " ended calls are waiting for a thread";
    }
    if (COMBINED.isHeld(HELD_NANOS)) {
      return "functions attached to combined futures hold every thread that can run them, and more are waiting";
    }
    if (ENDING.isHeld(HELD_NANOS)) {
      return "ended calls are waiting for a thread";
    }
    return null;
  }

  /**
   * On the timer: has the call ended by {@code d}, and its socket closed by {@code close}, which
   * works once. Whoever ends the call closes first; the helper does when none has begun after 20 ms.
   */
  static void end(boolean virtual, Delivery d, Runnable close) {
    IoThreads.HELPER.schedule(close, PATIENCE_MS, TimeUnit.MILLISECONDS);
    if (virtual) {
      virtualFirst(ENDING, d, close);
    } else {
      ENDING.add(d);
    }
  }

  /** On a platform thread of a call that found its deadline passed: has the call ended elsewhere. */
  static void end(Delivery d) {
    ENDING.add(d);
  }

  /** On a virtual thread, or by {@code otherwise} when that has not begun after 20 ms. */
  private static void virtualFirst(Crew otherwise, Delivery d, Runnable before) {
    IoThreads.startVirtual( // should it fail, the others are on their way
        () -> {
          before.run();
          d.run(OWN_THREAD);
        });
    IoThreads.TIMER.schedule(
        () -> {
          if (!d.isTaken()) {
            otherwise.add(d);
          }
        },
        PATIENCE_MS,
        TimeUnit.MILLISECONDS);
  }

  /**
   * Whether {@code over} held at two looks, with a delivery or a few milliseconds between. While the JDK
   * moves a function from one future to another, no count shows it for an instant.
   */
  private static BooleanSupplier seenTwice(BooleanSupplier over) {
    boolean[] seen = new boolean[1];
    return () -> {
      boolean before = seen[0];
      seen[0] = over.getAsBoolean();
      return before && seen[0];
    };
  }

  private static void runCombined(Ender.Functions combined) {
    COMBINED.add(
        new Delivery(
            thread -> {
              thread.handOn(combined, Ender.Functions.NONE); // help, should the first of them hold this thread
              combined.run();
            }));
  }

  /** What has not been begun after 20 ms, because an earlier function holds its thread, is begun by others. */
  private static void helpLater(Ender.Functions combined, Ender.Functions callbacks) {
    IoThreads.TIMER.schedule(
        () -> {
          for (int i = 0; i < 2 && combined.any(); i++) { // two, so that many functions that block all begin soon
            runCombined(combined);
          }
          if (callbacks.any()) {
            CALLBACKS.add(new Delivery(thread -> callbacks.run()));
          }
        },
        PATIENCE_MS,
        TimeUnit.MILLISECONDS);
  }
}
