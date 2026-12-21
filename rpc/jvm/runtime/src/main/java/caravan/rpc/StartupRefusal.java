package caravan.rpc;

import java.util.List;
import java.util.Objects;
import java.util.TreeSet;

/**
 * The start-up contract refused the settings or the wagons ({@code wire/startup-v2.md} §4.3,
 * §11): {@link #code()} is the refusal's code and {@link #names()} the settings or interfaces it
 * names, sorted and without repeats, never a value. {@link #line()} is the refusal as a process
 * writes it to standard error. It is not an {@link RpcError}: no call was made. Building a client
 * throws it when the caller checks fail.
 */
public class StartupRefusal extends RuntimeException {
  private static final long serialVersionUID = 1L;

  private final String code;
  private final String[] names;

  /**
   * @param code the refusal's code
   * @param names the settings or interfaces it names, in any order: they are sorted, and a name
   *     given twice is kept once
   */
  public StartupRefusal(String code, List<String> names) {
    this(Objects.requireNonNull(code, "code"), new TreeSet<>(names).toArray(new String[0]));
  }

  private StartupRefusal(String code, String[] sorted) {
    super("caravan-rpc: refused: " + code + ": " + String.join(",", sorted));
    this.code = code;
    this.names = sorted;
  }

  /** The refusal's code, such as {@code peers-invalid}. */
  public String code() {
    return code;
  }

  /** The settings or interfaces the refusal names, sorted, without repeats. */
  public List<String> names() {
    return List.of(names);
  }

  /** {@code caravan-rpc: refused: <code>: <name>[,<name>…]}. */
  public String line() {
    return getMessage();
  }
}
