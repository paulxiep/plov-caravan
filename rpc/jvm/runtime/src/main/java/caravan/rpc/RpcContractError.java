package caravan.rpc;

import java.util.Objects;

/**
 * A call the contract refuses, or one refused before it is sent or run (status {@code 0}): an
 * argument that does not fit, a callee this process cannot reach. {@link #code()} names the
 * refusal ({@code bad-argument}, {@code no-provider}, …).
 */
public class RpcContractError extends RpcError {
  private static final long serialVersionUID = 1L;

  private final int status;
  private final String code;

  public RpcContractError(int status, String code, String message) {
    super(Objects.requireNonNull(message, "message"));
    this.status = status;
    this.code = Objects.requireNonNull(code, "code");
  }

  /** The HTTP status, or {@code 0} when nothing was sent. */
  public int status() {
    return status;
  }

  /** The refusal's code; empty when the answer carried none. */
  public String code() {
    return code;
  }
}
