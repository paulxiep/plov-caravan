package caravan.rpc.description;

import java.util.Objects;

/** A description refused, with the one {@link Diagnostic} of its first fault. */
public final class DescriptionException extends RuntimeException {
  private static final long serialVersionUID = 1L;

  private final transient Diagnostic diagnostic;

  public DescriptionException(Diagnostic diagnostic) {
    super(Objects.requireNonNull(diagnostic, "diagnostic").message());
    this.diagnostic = diagnostic;
  }

  /** The fault: its rule, position, expected text and message. */
  public Diagnostic diagnostic() {
    return diagnostic;
  }

  /** The fault's rule. */
  public Rule rule() {
    return diagnostic.rule();
  }
}
