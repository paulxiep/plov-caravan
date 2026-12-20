package caravan.rpc.description;

import java.util.List;
import java.util.Objects;

/** An entry of {@code $defs}: a closed struct or a string enum ({@code wire/interface.md} §4). */
public sealed interface NamedType {
  /** A closed struct; its fields sorted by name, as the file holds them. */
  record Struct(List<Field> fields) implements NamedType {
    public Struct {
      fields = List.copyOf(fields);
    }
  }

  /** A string enum; its wire values sorted, as the file holds them. */
  record Enumeration(List<String> values) implements NamedType {
    public Enumeration {
      values = List.copyOf(values);
    }
  }

  /**
   * A struct field. {@code required} is false for an omittable field, whose type the format
   * requires to be nullable: absent then means null.
   */
  record Field(String name, Type schema, boolean required) {
    public Field {
      Objects.requireNonNull(name, "name");
      Objects.requireNonNull(schema, "schema");
    }
  }
}
