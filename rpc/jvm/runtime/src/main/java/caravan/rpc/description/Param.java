package caravan.rpc.description;

import caravan.rpc.json.JsonValue;
import java.util.Objects;
import java.util.Optional;

/**
 * A parameter ({@code wire/interface.md} §3, §4). It is optional when it has a default, which a
 * caller may then leave out and the provider applies; {@code null} is a default too, and differs
 * from no default.
 */
public record Param(String name, Type schema, Optional<JsonValue> defaultValue) {
  public Param {
    Objects.requireNonNull(name, "name");
    Objects.requireNonNull(schema, "schema");
    Objects.requireNonNull(defaultValue, "defaultValue");
  }

  /** Whether a caller may leave the parameter out. */
  public boolean hasDefault() {
    return defaultValue.isPresent();
  }
}
