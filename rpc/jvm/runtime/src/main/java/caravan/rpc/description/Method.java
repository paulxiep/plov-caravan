package caravan.rpc.description;

import java.util.List;
import java.util.Objects;
import java.util.Optional;

/**
 * A method ({@code wire/interface.md} §3): its parameters in declared order, its result (empty
 * for a method that returns nothing, whose wire result is {@code null}), and the names of the
 * declared errors it may answer with, sorted.
 */
public record Method(String name, List<Param> params, Optional<Type> result, List<String> errors) {
  public Method {
    Objects.requireNonNull(name, "name");
    params = List.copyOf(params);
    Objects.requireNonNull(result, "result");
    errors = List.copyOf(errors);
  }
}
