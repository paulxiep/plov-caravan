package caravan.rpc;

/**
 * The provider refused the caller's credential: HTTP {@code 401}. {@link #code()} is the answer's
 * code when it carried a valid error envelope, and empty otherwise; it is never made up.
 */
public class RpcAuthError extends RpcContractError {
  private static final long serialVersionUID = 1L;

  public RpcAuthError(int status, String code, String message) {
    super(status, code, message);
  }
}
