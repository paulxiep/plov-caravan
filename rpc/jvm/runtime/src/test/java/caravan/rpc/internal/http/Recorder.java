package caravan.rpc.internal.http;

import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;

/**
 * A listener that records the outcome, when it came (on the monotonic clock), on which thread and
 * how often; and, when asked to hold, blocks inside the listener until the test releases it, as
 * an author's callback that blocks would.
 */
final class Recorder implements OutcomeListener {
  private final boolean hold;
  private final CountDownLatch arrived = new CountDownLatch(1);
  private final CountDownLatch release = new CountDownLatch(1);
  private final AtomicInteger calls = new AtomicInteger();
  private volatile Outcome outcome;
  private volatile long at;
  private volatile String thread = "";
  private volatile boolean leftListener;

  private Recorder(boolean hold) {
    this.hold = hold;
  }

  static Recorder plain() {
    return new Recorder(false);
  }

  /** A recorder whose listener blocks until {@link #release()}. */
  static Recorder holding() {
    return new Recorder(true);
  }

  @Override
  public void onOutcome(Outcome o) {
    at = System.nanoTime();
    thread = Thread.currentThread().getName();
    outcome = o;
    calls.incrementAndGet();
    arrived.countDown();
    if (hold) {
      try {
        release.await(20, TimeUnit.SECONDS);
      } catch (InterruptedException e) {
        Thread.currentThread().interrupt();
      }
    }
    leftListener = true;
  }

  /** The outcome, waiting up to {@code ms} for it; fails when none came. */
  Outcome await(long ms) throws InterruptedException {
    if (!arrived.await(ms, TimeUnit.MILLISECONDS)) {
      throw new AssertionError("no outcome within " + ms + " ms");
    }
    return outcome;
  }

  boolean arrived() {
    return arrived.getCount() == 0;
  }

  Outcome outcome() {
    return outcome;
  }

  long at() {
    return at;
  }

  String thread() {
    return thread;
  }

  int calls() {
    return calls.get();
  }

  boolean stillHeld() {
    return arrived() && !leftListener;
  }

  void release() {
    release.countDown();
  }
}
