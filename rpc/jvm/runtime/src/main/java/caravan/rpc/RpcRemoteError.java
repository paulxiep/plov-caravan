package caravan.rpc;

import java.util.Objects;

/**
 * A logical failure a provider answered with: its code, its message as sent, and its details. A
 * caller receives this generic form for a code the method does not declare, or whose details do
 * not fit the declaration ({@code wire/interface.md} §6); a declared error is a subclass, so code
 * that catches this catches those too.
 *
 * <p>A provider throws it to answer a logical error that is not declared, its details a {@link
 * caravan.rpc.json.JsonValue} or {@code null}. It can be made with an empty code. The code in a
 * wire response is never empty: served over the wire, an error of this class or any subclass with
 * an empty code (or half of a surrogate pair in its code or message) has broken the wire's
 * contract, and its caller receives {@code 500 internal} instead ({@code wire/wire-v2.md} §3). A
 * caller in the same process receives the provider's exception itself, as it was thrown, empty
 * code included.
 */
public class RpcRemoteError extends RpcError {
  private static final long serialVersionUID = 1L;

  private final String code;
  private final transient Object details;

  /**
   * The generic remote error.
   *
   * @param code the error's code on the wire
   * @param message the wire message, kept as sent
   * @param details the details, or {@code null} for none
   */
  public RpcRemoteError(String code, String message, Object details) {
    super(Objects.requireNonNull(message, "message"));
    this.code = Objects.requireNonNull(code, "code");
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
