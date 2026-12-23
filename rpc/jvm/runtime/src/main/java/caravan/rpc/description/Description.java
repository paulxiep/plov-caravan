package caravan.rpc.description;

import java.util.Collections;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;

/**
 * An interface description ({@code wire/interface.md} §3): the interface's name and version, its
 * methods, its declared errors and its named types. A description read from a file holds
 * everything in the order of the accepted form: methods sorted by name, errors and named types
 * sorted by name.
 */
public record Description(
    String name, String version, List<Method> methods, Map<String, DeclaredError> errors, Map<String, NamedType> types) {
  /** The format's identity, the value of {@code "format"}. */
  public static final String FORMAT = "build.caravanserai.interface";

  /** The format's version, the value of {@code "schemaVersion"}. */
  public static final String SCHEMA_VERSION = "0.1.0";

  public Description {
    Objects.requireNonNull(name, "name");
    Objects.requireNonNull(version, "version");
    methods = List.copyOf(methods);
    errors = Collections.unmodifiableMap(new LinkedHashMap<>(errors));
    types = Collections.unmodifiableMap(new LinkedHashMap<>(types));
  }

  /** {@code <name>@<version>}, which a caller sends as {@code X-Caravan-Rpc-Interface} ({@code wire/interface.md} §8). */
  public String identity() {
    return name + "@" + version;
  }
}
