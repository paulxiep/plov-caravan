package caravan.rpc.internal.server;

import java.lang.reflect.Method;
import java.util.concurrent.ScheduledThreadPoolExecutor;
import java.util.concurrent.ThreadFactory;
import java.util.concurrent.atomic.AtomicLong;

/**
 * The threads the servers use: one timer that closes a connection at its deadline, and where a
 * connection is served. Virtual threads are found once, by reflection (the artifacts are Java 17
 * bytecode); where there are none, platform threads. Every thread is a daemon and inherits no
 * thread-local values. Each listener bounds its connections and its workers; nothing is bounded here.
 */
final class ServerThreads {
  /** The name every server thread begins with. */
  static final String PREFIX = "caravan-rpc-server-";

  /** The one timer: it ends connections at their deadlines and does nothing else. */
  static final ScheduledThreadPoolExecutor TIMER = timer();

  /** A new virtual thread for each task, or null when the JVM has none. */
  private static final ThreadFactory VIRTUAL = virtual();

  private static final ThreadFactory PLATFORM = platform(PREFIX + "connection-");

  private ServerThreads() {}

  /** Whether connections run on virtual threads. */
  static boolean virtualConnections() {
    return VIRTUAL != null;
  }

  /** Starts {@code task} on a new connection thread: virtual where the JVM has them. */
  static void startConnection(Runnable task) {
    (VIRTUAL != null ? VIRTUAL : PLATFORM).newThread(task).start();
  }

  /** Starts {@code task} on a new platform daemon thread named {@code name}. */
  static Thread startPlatform(String name, Runnable task) {
    Thread t = new Thread(null, task, PREFIX + name, 0, false);
    t.setDaemon(true);
    t.setContextClassLoader(ServerThreads.class.getClassLoader());
    t.start();
    return t;
  }

  private static ScheduledThreadPoolExecutor timer() {
    ScheduledThreadPoolExecutor t = new ScheduledThreadPoolExecutor(1, platform(PREFIX + "timer"));
    t.setRemoveOnCancelPolicy(true);
    t.setExecuteExistingDelayedTasksAfterShutdownPolicy(false);
    return t;
  }

  private static ThreadFactory platform(String name) {
    AtomicLong count = new AtomicLong();
    boolean numbered = name.endsWith("-");
    ClassLoader loader = ServerThreads.class.getClassLoader();
    return r -> {
      Thread t = new Thread(null, r, numbered ? name + count.incrementAndGet() : name, 0, false);
      t.setDaemon(true);
      t.setContextClassLoader(loader);
      return t;
    };
  }

  /** {@code Thread.ofVirtual().name(PREFIX + "connection-", 1).inheritInheritableThreadLocals(false).factory()}, by reflection. */
  private static ThreadFactory virtual() {
    try {
      Object builder = Thread.class.getMethod("ofVirtual").invoke(null);
      Class<?> ofVirtual = Class.forName("java.lang.Thread$Builder$OfVirtual");
      Method name = ofVirtual.getMethod("name", String.class, long.class);
      Method inherit = ofVirtual.getMethod("inheritInheritableThreadLocals", boolean.class);
      builder = name.invoke(builder, PREFIX + "connection-", 1L);
      builder = inherit.invoke(builder, false);
      return (ThreadFactory) ofVirtual.getMethod("factory").invoke(builder);
    } catch (ReflectiveOperationException | RuntimeException e) {
      return null;
    }
  }
}
