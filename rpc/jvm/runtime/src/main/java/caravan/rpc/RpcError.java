package caravan.rpc;

import java.util.concurrent.CompletionException;
import java.util.concurrent.ExecutionException;

/**
 * The base of every error a call through Caravan gives. Every one is unchecked: a {@code
 * CompletionStage} cannot carry a checked exception, and Scala does not check them.
 */
public abstract class RpcError extends RuntimeException {
  private static final long serialVersionUID = 1L;

  protected RpcError(String message) {
    super(message);
  }

  protected RpcError(String message, Throwable cause) {
    super(message, cause);
  }

  /**
   * {@code failure} without the {@link CompletionException} and {@link ExecutionException} layers
   * that {@code join()}, {@code get()} and dependent stages wrap around a call's error: the error
   * itself, to match on. A layer with no cause is kept.
   */
  public static Throwable unwrap(Throwable failure) {
    Throwable current = failure;
    while ((current instanceof CompletionException || current instanceof ExecutionException) && current.getCause() != null) {
      current = current.getCause();
    }
    return current;
  }
}
