package caravan.rpc.internal.process;

/**
 * Whether a thread is inside a run that serves: it runs that run's {@code main} or its before-ready
 * hook. Such a run needs the thread back, for {@code main}'s clean-up and its outcome or for the
 * server to become ready, and a second one there would keep it until the process ends: so that one is
 * refused.
 */
public final class RunThread {
  /** Set on a thread while it is inside. */
  private static final ThreadLocal<Boolean> INSIDE = new ThreadLocal<>();

  private RunThread() {}

  /** The {@code main} of a run, or its before-ready hook. */
  @FunctionalInterface
  public interface Body {
    void run() throws Exception;
  }

  /** Runs {@code body}, a part of a run that serves, on the calling thread, which is inside that run meanwhile. */
  public static void inside(Body body) throws Exception {
    INSIDE.set(true);
    try {
      body.run();
    } finally {
      INSIDE.remove();
    }
  }

  /**
   * The calling thread is about to begin a run that serves.
   *
   * @throws IllegalStateException when it is inside one already
   */
  public static void requireOutside() {
    if (INSIDE.get() != null) {
      throw new IllegalStateException("caravan-rpc: run was called under a role that serves, inside another run that serves: on the thread of its main or of its"
          + " before-ready hook, which that run needs back. Start the second run on a thread of its own");
    }
  }
}
