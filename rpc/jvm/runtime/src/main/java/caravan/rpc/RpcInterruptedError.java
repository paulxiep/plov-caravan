package caravan.rpc;

/**
 * A thread waiting in a generated blocking view was interrupted. The call's future has been
 * cancelled and the thread's interrupt status is set again.
 */
public class RpcInterruptedError extends RpcError {
  private static final long serialVersionUID = 1L;

  public RpcInterruptedError(String message, InterruptedException cause) {
    super(message, cause);
  }
}
