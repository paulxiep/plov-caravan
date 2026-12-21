package caravan.rpc.internal.http;

import java.util.ArrayList;
import java.util.List;
import java.util.Objects;

/**
 * One header field as written or received: its name as written and its value with the optional
 * white space around it removed. Each byte of a received field is one {@code char} (ISO-8859-1),
 * so nothing is lost or repaired.
 *
 * @param name the field's name
 * @param value the field's value
 */
public record HttpField(String name, String value) {
  /** Checks that neither part is null. */
  public HttpField {
    Objects.requireNonNull(name, "name");
    Objects.requireNonNull(value, "value");
  }

  /**
   * Whether this field's name is {@code other}, ignoring ASCII case.
   *
   * @param other a field name
   * @return whether the names are equal ignoring ASCII case
   */
  public boolean is(String other) {
    return HttpSyntax.asciiEqualsIgnoreCase(name, other);
  }

  /**
   * The values of every field named {@code name} (ignoring ASCII case), in arrival order.
   *
   * @param fields header fields in order
   * @param name the name to look for
   * @return the values, possibly none
   */
  public static List<String> values(List<HttpField> fields, String name) {
    List<String> out = new ArrayList<>();
    for (HttpField f : fields) {
      if (f.is(name)) {
        out.add(f.value);
      }
    }
    return out;
  }
}
