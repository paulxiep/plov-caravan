package caravan.rpc;

/**
 * A thread waiting in a generated blocking view was interrupted. The call's future has been
 * cancelled (which closes a remote call's connection) and the thread's interrupt status is set
 * again.
 *
 * <p>{@link #requestWritten()} says, as {@link RpcTransportError#requestWritten()} does, whether
 * the provider may have received the call. A {@code CompletableFuture} cancelled by the author
 * cannot say this: its failure is the JDK's {@code CancellationException}.
 */
public class RpcInterruptedError extends RpcError {
  private static final long serialVersionUID = 1L;

  private final boolean requestWritten;

  /**
   * @param requestWritten whether the request may have reached the provider when the call was
   *     cancelled
   */
  public RpcInterruptedError(String message, InterruptedException cause, boolean requestWritten) {
    super(message, cause);
    this.requestWritten = requestWritten;
  }

  /**
   * Whether the request may have reached the provider: false only when a remote call was cancelled
   * before its request was being written (waiting for a slot, looking up the peer, connecting, or in
   * the TLS handshake), so the provider did not run; true otherwise, a call to a provider in this
   * process included, and when the transport had not yet said.
   */
  public boolean requestWritten() {
    return requestWritten;
  }
}
