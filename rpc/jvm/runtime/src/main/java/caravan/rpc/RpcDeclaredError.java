package caravan.rpc;

/**
 * The base of an error a description declares. A generated subclass fixes its wire code in {@code
 * CODE} and, when the error declares details, takes them in its constructor and narrows {@link
 * #details()} to their type:
 *
 * <pre>{@code
 * throw new Billing.CardDeclined("insufficient funds", new Billing.Decline("funds"));
 * }</pre>
 */
public abstract class RpcDeclaredError extends RpcRemoteError {
  private static final long serialVersionUID = 1L;

  protected RpcDeclaredError(String code, String message, Object details) {
    super(code, message, details);
  }
}
