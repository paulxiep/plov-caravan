package caravan.rpc;

import java.util.Objects;

/**
 * The call did not complete as the wire states, and it is never sent again: no connection, a
 * deadline passed, a redirect, a status other than {@code 200}, {@code 400}, {@code 401}, {@code
 * 404} and {@code 413}, or a {@code 200} answer whose headers, envelope or result break the
 * contract ({@code wire/wire-v2.md} §5).
 *
 * <p>{@link #requestWritten()} says whether the request had been written when the call failed. If
 * it had (a lost reply, a deadline or a cancel after the write), the provider may have run, and the
 * caller cannot know: the outcome is unknown. If it had not (a refused connection, a failed name
 * lookup, a certificate refused), the provider did not run.
 *
 * <p>{@link #overloaded()} says that this process had no capacity for the call, so nothing was sent:
 * the callbacks of ended calls wait for threads faster than they finish, or no thread could be had.
 * It says nothing about the provider. The SDK does not try again; a caller that does should wait first.
 */
public class RpcTransportError extends RpcError {
  private static final long serialVersionUID = 1L;

  private final int status;
  private final String code;
  private final boolean requestWritten;
  private final boolean timedOut;
  private final boolean overloaded;

  /**
   * @param status the HTTP status, or {@code 0} when no response head arrived
   * @param code the answer's error code when it carried a valid error envelope, otherwise empty
   * @param requestWritten whether the request had been written
   * @param timedOut whether the call's deadline ended it
   */
  public RpcTransportError(String message, int status, String code, boolean requestWritten, boolean timedOut, Throwable cause) {
    this(message, status, code, requestWritten, timedOut, false, cause);
  }

  /**
   * @param status the HTTP status, or {@code 0} when no response head arrived
   * @param code the answer's error code when it carried a valid error envelope, otherwise empty
   * @param requestWritten whether the request had been written
   * @param timedOut whether the call's deadline ended it
   * @param overloaded whether this process refused the call for want of capacity
   * @throws IllegalArgumentException if {@code overloaded} is said of a call that was sent, answered or
   *     timed out: a refused one has status {@code 0}, an empty code, nothing written and no timeout
   */
  public RpcTransportError(
      String message, int status, String code, boolean requestWritten, boolean timedOut, boolean overloaded, Throwable cause) {
    super(Objects.requireNonNull(message, "message"), cause);
    if (overloaded && (status != 0 || !code.isEmpty() || requestWritten || timedOut)) {
      throw new IllegalArgumentException("an overloaded call was never sent: it has no status, no code, nothing written and no timeout");
    }
    this.status = status;
    this.code = Objects.requireNonNull(code, "code");
    this.requestWritten = requestWritten;
    this.timedOut = timedOut;
    this.overloaded = overloaded;
  }

  /** The HTTP status, or {@code 0} when no response head arrived. */
  public int status() {
    return status;
  }

  /** The answer's error code; empty unless the answer carried a valid error envelope. */
  public String code() {
    return code;
  }

  /** Whether the request had been written: if so, the provider may have run. */
  public boolean requestWritten() {
    return requestWritten;
  }

  /** Whether the call's deadline ended it before a complete answer arrived. */
  public boolean timedOut() {
    return timedOut;
  }

  /**
   * Whether this process refused the call because it has no thread to spare. If so, nothing was sent:
   * the status is {@code 0}, the code empty, and neither {@link #requestWritten()} nor {@link #timedOut()} is
   * true.
   */
  public boolean overloaded() {
    return overloaded;
  }
}
