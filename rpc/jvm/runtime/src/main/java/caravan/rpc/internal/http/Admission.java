package caravan.rpc.internal.http;

import java.util.Map;
import java.util.concurrent.ConcurrentSkipListMap;
import java.util.concurrent.Executor;
import java.util.concurrent.RejectedExecutionException;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.concurrent.atomic.AtomicLong;

/**
 * The bound on calls in flight. A call over the bound waits with its deadline running, and waiting
 * calls are started in the order they came: no later call takes a free slot while one waits, also
 * not while one that got no thread waits to be tried again. (Two free slots are filled side by side,
 * so should only one of them get a thread, it need not be the earlier call's.) A call that ended while
 * waiting is skipped. A slot is held until the I/O thread is done. No lock is taken: a virtual
 * thread waiting for one could hold up the timer (see {@link Timer}).
 */
final class Admission {
  private static final long RETRY_MS = 50;

  private final int limit;
  private final Executor executor;
  private final ConcurrentSkipListMap<Long, Call> waiting = new ConcurrentSkipListMap<>();
  private final AtomicLong places = new AtomicLong();
  private final AtomicInteger running = new AtomicInteger();
  private final AtomicInteger moving = new AtomicInteger(); // taken from the queue and not yet started or put back
  private final AtomicBoolean retrying = new AtomicBoolean();

  Admission(int limit, Executor executor) {
    this.limit = limit;
    this.executor = executor;
  }

  /**
   * One attempt to start a call's I/O. Starting a virtual thread can throw after the thread was
   * queued, and it then runs all the same: whether this attempt runs or is withdrawn is decided once.
   */
  static final class Launch implements Runnable {
    final AtomicBoolean decided = new AtomicBoolean();
    final Call call;

    Launch(Call call) {
      this.call = call;
    }

    @Override
    public void run() {
      if (decided.compareAndSet(false, true)) {
        call.run();
      }
    }
  }

  /** Starts {@code call} if a slot is free, otherwise queues it. Throws when no thread could be had: the call then never runs. */
  void submit(Call call) {
    if (noneWaits() && acquire()) {
      Throwable failure = launch(call);
      if (failure != null) {
        release();
        throw new RejectedExecutionException(failure);
      }
      return;
    }
    long place = places.incrementAndGet();
    call.place = place;
    waiting.put(place, call);
    if (!call.isLive()) {
      waiting.remove(place);
    }
    startWaiting(); // a slot may have come free meanwhile
  }

  /** Gives back the slot of a call whose I/O has ended: the next live waiting call takes it. Never throws. */
  void release() {
    running.decrementAndGet();
    startWaiting();
  }

  /** Forgets a waiting call that has ended. */
  void forget(Call call) {
    waiting.remove(call.place);
  }

  int waiting() {
    return waiting.size();
  }

  /** False when the thread of an ended call has begun and gives the slot back itself. Otherwise it is back now. */
  boolean withdraw(Call call) {
    Launch launch = call.launch;
    if (launch == null) {
      return true; // its start failed, and gave the slot back
    }
    if (!launch.decided.compareAndSet(false, true)) {
      return false;
    }
    release();
    return true;
  }

  /** Whether no call waits, one being moved included. The queue is read twice: a call may be put back in between. */
  private boolean noneWaits() {
    return waiting.isEmpty() && moving.get() == 0 && waiting.isEmpty();
  }

  private boolean acquire() {
    int now;
    do {
      now = running.get();
      if (now >= limit) {
        return false;
      }
    } while (!running.compareAndSet(now, now + 1));
    return true;
  }

  /** Null when the call runs or will, otherwise why no thread could be had. */
  private Throwable launch(Call call) {
    Launch launch = new Launch(call);
    call.launch = launch; // before it can run
    try {
      executor.execute(launch);
      return null;
    } catch (RejectedExecutionException | OutOfMemoryError e) {
      if (!launch.decided.compareAndSet(false, true)) {
        return null;
      }
      call.launch = null;
      return e;
    }
  }

  /** Starts waiting calls while slots are free. One that gets no thread keeps its place, its deadline still running, and is tried again. */
  private void startWaiting() {
    while (!waiting.isEmpty() && !retrying.get() && acquire()) {
      moving.incrementAndGet();
      Move move = null;
      try {
        move = startNext();
      } finally {
        moving.decrementAndGet();
        if (move != Move.STARTED) {
          running.decrementAndGet();
        }
      }
      if (move == Move.NO_THREAD) {
        return;
      }
    }
  }

  private enum Move {
    STARTED,
    NONE_WAITS,
    NO_THREAD
  }

  /** Starts the live call that waits first, in the slot just taken, or puts it back. */
  private Move startNext() {
    Map.Entry<Long, Call> next;
    do {
      next = waiting.pollFirstEntry();
      if (next == null) {
        return Move.NONE_WAITS;
      }
    } while (!next.getValue().isLive());
    Call call = next.getValue();
    if (launch(call) == null) {
      return Move.STARTED;
    }
    retrying.set(true);
    waiting.put(next.getKey(), call);
    if (!call.isLive()) {
      waiting.remove(next.getKey());
    }
    try {
      IoThreads.HELPER.schedule(
          () -> {
            retrying.set(false);
            startWaiting();
          },
          RETRY_MS,
          TimeUnit.MILLISECONDS);
    } catch (OutOfMemoryError noHeap) {
      retrying.set(false); // the next release tries
    }
    return Move.NO_THREAD;
  }
}
