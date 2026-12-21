package caravan.rpc.internal.http;

import java.util.Iterator;
import java.util.LinkedHashSet;
import java.util.concurrent.Executor;
import java.util.concurrent.RejectedExecutionException;

/**
 * The bound on calls in flight. A call over the bound waits, first come first served, with its
 * deadline running; it is started when a running call's I/O ends, and a call that ended while
 * waiting (its deadline, an abort) is skipped. A slot is held until the I/O thread is done, so a
 * thread still in a name lookup after its call has ended counts against the bound. Nothing here
 * waits, and nothing runs a task or an outcome while the lock is held.
 */
final class Admission {
  private final int limit;
  private final Executor executor;
  private final LinkedHashSet<Call> waiting = new LinkedHashSet<>();
  private int running;

  Admission(int limit, Executor executor) {
    this.limit = limit;
    this.executor = executor;
  }

  /** Starts {@code call} now if a slot is free, otherwise queues it. */
  void submit(Call call) {
    boolean start;
    synchronized (this) {
      start = running < limit;
      if (start) {
        running++;
      } else {
        waiting.add(call);
      }
    }
    if (start) {
      launch(call);
    }
  }

  /** Gives back the slot of a call whose I/O has ended: the next live waiting call takes it. */
  void release() {
    Call next = null;
    synchronized (this) {
      Iterator<Call> it = waiting.iterator();
      while (it.hasNext()) {
        Call c = it.next();
        it.remove();
        if (c.isLive()) {
          next = c;
          break;
        }
      }
      if (next == null) {
        running--;
      }
    }
    if (next != null) {
      launch(next);
    }
  }

  /** Forgets a waiting call that has ended. */
  void forget(Call call) {
    synchronized (this) {
      waiting.remove(call);
    }
  }

  synchronized int waiting() {
    return waiting.size();
  }

  private void launch(Call call) {
    try {
      executor.execute(call);
    } catch (RejectedExecutionException e) {
      call.notStarted(e);
      release();
    }
  }
}
