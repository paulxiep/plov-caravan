package caravan.rpc.generator;

import caravan.rpc.description.Method;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.Map;
import java.util.Set;

/**
 * A nested-names rule kept only to compare the generator's against, claim order: names are
 * claimed in a fixed order (the interface's own name; {@code Provider} and {@code Blocking};
 * {@code <Method>Args} and {@code <Method>Input} for each method in the description's order; then
 * the declared errors and the named types), and a claimant whose name is taken appends {@code _}
 * until it is free. The generator does not use it.
 */
final class ClaimOrderNames {
  private ClaimOrderNames() {}

  static final NestedNames RULE = description -> {
    Set<String> taken = new HashSet<>();
    taken.add(description.name());
    String provider = claim(taken, "Provider");
    String blocking = claim(taken, "Blocking");
    Map<String, String> args = new LinkedHashMap<>();
    Map<String, String> input = new LinkedHashMap<>();
    for (Method method : description.methods()) {
      String part = JavaNames.pascal(method.name());
      args.put(method.name(), claim(taken, part + "Args"));
      input.put(method.name(), claim(taken, part + "Input"));
    }
    Map<String, String> types = new LinkedHashMap<>();
    for (String name : description.errors().keySet()) {
      types.put(name, claim(taken, name));
    }
    for (String name : description.types().keySet()) {
      types.put(name, claim(taken, name));
    }
    return new NestedNames.Assigned(provider, blocking, args, input, types);
  };

  private static String claim(Set<String> taken, String name) {
    String out = name;
    while (!taken.add(out)) {
      out += "_";
    }
    return out;
  }
}
