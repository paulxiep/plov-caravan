package caravan.rpc.generator;

import caravan.rpc.description.Description;
import caravan.rpc.description.Method;
import java.util.LinkedHashMap;
import java.util.Map;
import java.util.Objects;

/**
 * The Java names of the types nested in a generated interface: the generator's helpers ({@code
 * Provider}, {@code Blocking}, and {@code <Method>Args} and {@code <Method>Input} for each method)
 * and the description's declared errors and named types, which share one scope.
 */
interface NestedNames {
  /** The names for {@code description}. */
  Assigned assign(Description description);

  /** The names found for one description. */
  final class Assigned {
    private final String provider;
    private final String blocking;
    private final Map<String, String> args;
    private final Map<String, String> input;
    private final Map<String, String> types;

    Assigned(String provider, String blocking, Map<String, String> args, Map<String, String> input, Map<String, String> types) {
      this.provider = provider;
      this.blocking = blocking;
      this.args = new LinkedHashMap<>(args);
      this.input = new LinkedHashMap<>(input);
      this.types = new LinkedHashMap<>(types);
    }

    String provider() {
      return provider;
    }

    String blocking() {
      return blocking;
    }

    /** The {@code <Method>Args} of the method whose wire name is {@code method}. */
    String args(String method) {
      return Objects.requireNonNull(args.get(method), method);
    }

    /** The {@code <Method>Input} of the method whose wire name is {@code method}. */
    String input(String method) {
      return Objects.requireNonNull(input.get(method), method);
    }

    /** The Java name of the declared error or named type {@code name}. */
    String type(String name) {
      return Objects.requireNonNull(types.get(name), name);
    }

    /** Every nested name, helpers first. */
    Map<String, String> all() {
      Map<String, String> out = new LinkedHashMap<>();
      out.put("helper Provider", provider);
      out.put("helper Blocking", blocking);
      args.forEach((m, n) -> out.put("helper " + m + " args", n));
      input.forEach((m, n) -> out.put("helper " + m + " input", n));
      types.forEach((t, n) -> out.put(t, n));
      return out;
    }
  }

  /**
   * The plain names a declared error or named type may not keep: the helpers {@code Provider} and
   * {@code Blocking}; {@code WAGON}, the handle's field, which a Scala compiler reading the Java
   * source takes for the same member as a nested type of that name (both are statics of the
   * interface's companion); and {@code EnumDesc}, a member type of {@code java.lang.Enum}, by which
   * a Scala compiler reading the Java source types the constants of a nested enum of that name.
   */
  java.util.Set<String> TAKEN = java.util.Set.of("Provider", "Blocking", "WAGON", "EnumDesc");

  /**
   * The rule the generator uses. The names of {@link #TAKEN}, the interface's own name, and every
   * name ending in {@code Args} or {@code Input} are reserved for the generator. A declared error
   * or named type with a reserved name always takes a trailing
   * {@code _} (two when it is the interface's own name), whether or not any method claims that
   * name today; the helpers always keep their plain names, except the one helper that may equal
   * the interface's own name (Java refuses a nested type named like its enclosing one), which
   * takes one {@code _}. So adding a method in a minor version never changes which type an existing
   * name denotes.
   *
   * <p>No two names meet. Helpers are pairwise distinct ({@code <Method>Args} and {@code
   * <Method>Input} by the format's camelCase-collision rule; an {@code Args} name never equals an
   * {@code Input} one; neither equals {@code Provider} or {@code Blocking}). A plain description
   * name is not reserved, while every plain helper is; plain names hold no {@code _}. A helper with
   * {@code _} is the interface's name and {@code _}, which no description name with one {@code _}
   * can be, since that one would be the interface's own name and takes two.
   */
  NestedNames RESERVED = description -> {
    String self = description.name();
    Map<String, String> args = new LinkedHashMap<>();
    Map<String, String> input = new LinkedHashMap<>();
    for (Method method : description.methods()) {
      String part = JavaNames.pascal(method.name());
      args.put(method.name(), helper(part + "Args", self));
      input.put(method.name(), helper(part + "Input", self));
    }
    Map<String, String> types = new LinkedHashMap<>();
    for (String name : description.errors().keySet()) {
      types.put(name, described(name, self));
    }
    for (String name : description.types().keySet()) {
      types.put(name, described(name, self));
    }
    return new Assigned(helper("Provider", self), helper("Blocking", self), args, input, types);
  };

  private static String helper(String name, String self) {
    return name.equals(self) ? name + "_" : name;
  }

  private static String described(String name, String self) {
    if (name.equals(self)) {
      return name + "__";
    }
    boolean reserved = TAKEN.contains(name) || name.endsWith("Args") || name.endsWith("Input");
    return reserved ? name + "_" : name;
  }
}
