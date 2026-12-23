package caravan.rpc.internal.http;

import java.util.concurrent.atomic.AtomicReference;
import java.util.function.Consumer;

/**
 * Work that several threads may be asked to do and exactly one does. Whoever takes it empties it,
 * so the others hold nothing of the call. The work is told what the thread that took it may do.
 */
final class Delivery {
  private final AtomicReference<Consumer<Ender>> pending;
  final long since = System.nanoTime();

  Delivery(Consumer<Ender> work) {
    pending = new AtomicReference<>(work);
  }

  boolean isTaken() {
    return pending.get() == null;
  }

  /** Does the work, if nobody has. */
  void run(Ender thread) {
    Consumer<Ender> work = pending.getAndSet(null);
    if (work != null) {
      work.accept(thread);
    }
  }
}
