package caravan.rpc.internal.http;

import java.lang.reflect.Field;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;

/**
 * The first remote calls of a JVM, made together on virtual threads, more of them than there are carriers. Meanwhile
 * another thread holds the lock of the crew of ending threads, as that crew's own new thread does for a moment.
 */
public final class ReadyMain {
  private static final int CALLS = 20;

  public static void main(String[] args) throws Exception {
    if (IoThreads.VIRTUAL == null) {
      System.out.println("FACTS virtual=false");
      System.exit(0);
    }
    Field field = Deliveries.class.getDeclaredField("ENDING");
    field.setAccessible(true);
    Object crew = field.get(null);
    CountDownLatch held = new CountDownLatch(1);
    Thread holder = new Thread(() -> {
      synchronized (crew) {
        held.countDown();
        sleep(300);
      }
    });
    holder.start();
    held.await();
    CountDownLatch ready = new CountDownLatch(CALLS);
    for (int i = 0; i < CALLS; i++) {
      IoThreads.VIRTUAL.execute(() -> {
        Deliveries.ready();
        ready.countDown();
      });
    }
    boolean all = ready.await(10, TimeUnit.SECONDS);
    System.out.println("FACTS virtual=true ready=" + (CALLS - ready.getCount()) + " all=" + all);
    System.exit(0);
  }

  private static void sleep(long ms) {
    try {
      Thread.sleep(ms);
    } catch (InterruptedException e) {
      Thread.currentThread().interrupt();
    }
  }
}
