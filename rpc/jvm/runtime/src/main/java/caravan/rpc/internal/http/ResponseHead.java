package caravan.rpc.internal.http;

import java.util.List;
import java.util.Objects;

/**
 * The final response head: the status (200 to 999; an interim {@code 1xx} head is never one) and
 * every header field in arrival order, repeated fields kept apart.
 *
 * @param status the status code
 * @param reason the reason phrase as received, possibly empty
 * @param fields the header fields in arrival order
 */
public record ResponseHead(int status, String reason, List<HttpField> fields) {
  /** Copies the fields and checks the status. */
  public ResponseHead {
    if (status < 200 || status > 999) {
      throw new IllegalArgumentException("not a final status: " + status);
    }
    Objects.requireNonNull(reason, "reason");
    fields = List.copyOf(fields);
  }

  /**
   * The values of every field named {@code name}, ignoring ASCII case, in arrival order.
   *
   * @param name a field name
   * @return the values, possibly none
   */
  public List<String> values(String name) {
    return HttpField.values(fields, name);
  }
}
