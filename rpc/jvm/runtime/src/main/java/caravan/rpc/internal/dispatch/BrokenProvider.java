package caravan.rpc.internal.dispatch;

/**
 * A provider broke its contract in a way the runtime finds before any result or error exists: its
 * method returned null instead of a stage, or its stage refused the completion callback. A caller
 * in the same process receives this exception; a dispatcher answers it {@code 500 internal} with
 * {@link #breach()} as the message, and reports it ({@code wire/wire-v2.md}).
 */
public final class BrokenProvider extends IllegalStateException {
  private static final long serialVersionUID = 1L;

  private final String breach;

  /**
   * @param what the interface and method, as {@code Billing.charge}
   * @param breach what the provider did, as a wire message says it
   * @param cause what was thrown, or null
   */
  public BrokenProvider(String what, String breach, Throwable cause) {
    super("caravan-rpc: " + what + ": " + breach, cause);
    this.breach = breach;
  }

  /** What the provider did, without the method's name: the message of the {@code 500 internal} answer. */
  public String breach() {
    return breach;
  }
}
