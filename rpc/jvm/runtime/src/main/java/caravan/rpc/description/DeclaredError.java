package caravan.rpc.description;

import java.util.Objects;
import java.util.Optional;

/** A declared error ({@code wire/interface.md} §3, §6): with a details type that is not nullable, or without one. */
public record DeclaredError(Optional<Type> details) {
  public DeclaredError {
    Objects.requireNonNull(details, "details");
  }

  /** An error declared without details. */
  public static DeclaredError withoutDetails() {
    return new DeclaredError(Optional.empty());
  }
}
