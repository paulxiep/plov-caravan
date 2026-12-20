package caravan.rpc.description;

import java.util.Objects;

/**
 * A type of the format ({@code wire/interface.md} §4): a scalar, a list, a map with string keys,
 * or a reference to a named type, each nullable or not. A reference stays a name and is never
 * expanded, so a type that holds itself is an ordinary value.
 */
public sealed interface Type {
  /** Whether the type also allows {@code null}. */
  boolean nullable();

  /** {@code boolean}, {@code integer}, {@code number}, {@code string} or {@code bytes}. */
  record Scalar(ScalarKind kind, boolean nullable) implements Type {
    public Scalar {
      Objects.requireNonNull(kind, "kind");
    }
  }

  /** A list of {@code items}. */
  record ListOf(Type items, boolean nullable) implements Type {
    public ListOf {
      Objects.requireNonNull(items, "items");
    }
  }

  /** A map from string keys to {@code values}. */
  record MapOf(Type values, boolean nullable) implements Type {
    public MapOf {
      Objects.requireNonNull(values, "values");
    }
  }

  /** A reference to the named type {@code name}, a struct or an enum of {@code $defs}. */
  record Ref(String name, boolean nullable) implements Type {
    public Ref {
      Objects.requireNonNull(name, "name");
    }
  }
}
