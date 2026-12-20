package caravan.rpc;

import java.util.Objects;

/**
 * A logical failure a provider answered with: its code, its message as sent, and its details. A
 * caller receives this generic form for a code the method does not declare, or whose details do
 * not fit the declaration ({@code wire/interface.md} §6); a declared error is a subclass, so code
 * that catches this catches those too.
 */
public class RpcRemoteError extends RpcError {
  private static final long serialVersionUID = 1L;

  private final String code;
  private final transient Object details;

  /**
   * The generic remote error.
   *
   * @param code the error's code on the wire, not empty
   * @param message the wire message, kept as sent
   * @param details the details, or {@code null} for none
   */
  public RpcRemoteError(String code, String message, Object details) {
    super(Objects.requireNonNull(message, "message"));
    this.code = Objects.requireNonNull(code, "code");
    if (code.isEmpty()) {
      throw new IllegalArgumentException("an error code is not empty");
    }
    this.details = details;
  }

  /** The error's code on the wire. */
  public String code() {
    return code;
  }

  /** The details, or {@code null} when there are none. A declared error narrows the type. */
  public Object details() {
    return details;
  }
}
