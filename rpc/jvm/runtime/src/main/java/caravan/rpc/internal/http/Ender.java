package caravan.rpc.internal.http;

/**
 * What the thread that ends a call does about the application's functions, any of which may block
 * or compute for as long as it likes. A thread of the call's own may run them itself; one that ends
 * other calls too hands them to other threads.
 */
public interface Ender {
  /** Functions of the application that a call's end sets off. */
  interface Functions {
    /** No functions. */
    Functions NONE =
        new Functions() {
          @Override
          public boolean any() {
            return false;
          }

          @Override
          public void run() {}
        };

    /**
     * Whether any still waits to be begun. While the JDK moves one from one future to another it can say
     * no for an instant, so whoever relies on a no asks twice.
     *
     * @return true while one does
     */
    boolean any();

    /** Runs, on this thread, those that no other thread has begun. */
    void run();
  }

  /** For a thread that has only this call to end: it runs everything itself, in the JDK's order. */
  Ender ALONE =
      new Ender() {
        @Override
        public boolean mayRun() {
          return true;
        }

        @Override
        public void handOn(Functions combined, Functions callbacks) {}
      };

  /**
   * Whether this thread may run the application's functions itself.
   *
   * @return false for a thread that must stay free
   */
  boolean mayRun();

  /**
   * Called once a future has its result and before any function attached to it has run. A thread
   * that must stay free has both kinds run elsewhere, and returns when none of {@code combined} is
   * left for it. Another returns at once and runs them; what it has not come to after a moment,
   * because an earlier one holds it, is begun elsewhere.
   *
   * @param combined those the JDK runs next, on whichever thread completed the future: what is
   *     attached to {@code allOf(future)}, {@code anyOf(future)}, {@code copy()} and the like. They
   *     cannot be intercepted, only begun by another thread first
   * @param callbacks those attached to the call's own future
   */
  void handOn(Functions combined, Functions callbacks);
}
