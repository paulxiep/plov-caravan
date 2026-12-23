package caravan.rpc.internal.http;

import java.lang.reflect.Method;
import java.util.concurrent.Executor;
import java.util.concurrent.RejectedExecutionException;
import java.util.concurrent.SynchronousQueue;
import java.util.concurrent.ThreadFactory;
import java.util.concurrent.ThreadPoolExecutor;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicLong;

/**
 * The threads every transport shares: one timer, and where blocking I/O and completions run. The
 * JVM's virtual threads are found once, at start, by reflection (the artifacts are Java 17
 * bytecode); where there are none, a pool of platform threads that grows as needed and lets idle
 * threads go after a minute. Every thread is a daemon and inherits no thread-local values.
 */
final class IoThreads {
  /** The name every thread of the transport begins with. */
  static final String PREFIX = "caravan-rpc-http-";

  /** The one timer thread: it decides an outcome at the deadline and hands its delivery on. */
  static final Timer TIMER = new Timer(PREFIX + "timer");

  /**
   * Does what may take milliseconds or fail when the machine is short of threads: starting a thread,
   * waking a virtual one, closing a socket (which wakes its reader). The timer and the
   * ending thread only start virtual ones, and none for 50 ms after one failed.
   */
  static final Timer HELPER = new Timer(PREFIX + "helper");

  private static volatile long noThreadUntil = System.nanoTime();

  /**
   * On the timer or the ending thread: starts {@code work} on a virtual thread. After a failure, which costs
   * milliseconds, none is tried for 50 ms. A start that failed may still run its work.
   */
  static void startVirtual(Runnable work) {
    if (System.nanoTime() - noThreadUntil < 0) {
      return;
    }
    try {
      VIRTUAL.execute(work);
    } catch (RejectedExecutionException | OutOfMemoryError e) {
      noThreadUntil = System.nanoTime() + TimeUnit.MILLISECONDS.toNanos(50);
    }
  }

  /** Platform threads for I/O and for completions, unbounded: calls in flight are bounded apart. */
  static final Executor PLATFORM = platform();

  /** A new virtual thread for each task, or null when the JVM has no virtual threads. */
  static final Executor VIRTUAL = virtual();

  private IoThreads() {}

  private static Executor platform() {
    return new ThreadPoolExecutor(0, Integer.MAX_VALUE, 60, TimeUnit.SECONDS, new SynchronousQueue<>(), factory(PREFIX + "io-"));
  }

  private static ThreadFactory factory(String name) {
    AtomicLong count = new AtomicLong();
    boolean numbered = name.endsWith("-");
    ClassLoader loader = IoThreads.class.getClassLoader();
    return r -> {
      Thread t = new Thread(null, r, numbered ? name + count.incrementAndGet() : name, 0, false);
      t.setDaemon(true);
      t.setContextClassLoader(loader);
      return t;
    };
  }

  /** {@code Thread.ofVirtual().name(PREFIX + "io-", 1).inheritInheritableThreadLocals(false).factory()}, by reflection. */
  private static Executor virtual() {
    try {
      Object builder = Thread.class.getMethod("ofVirtual").invoke(null);
      Class<?> ofVirtual = Class.forName("java.lang.Thread$Builder$OfVirtual");
      Method name = ofVirtual.getMethod("name", String.class, long.class);
      Method inherit = ofVirtual.getMethod("inheritInheritableThreadLocals", boolean.class);
      builder = name.invoke(builder, PREFIX + "io-", 1L);
      builder = inherit.invoke(builder, false);
      ThreadFactory factory = (ThreadFactory) ofVirtual.getMethod("factory").invoke(builder);
      return task -> factory.newThread(task).start();
    } catch (ReflectiveOperationException | RuntimeException e) {
      return null;
    }
  }
}
