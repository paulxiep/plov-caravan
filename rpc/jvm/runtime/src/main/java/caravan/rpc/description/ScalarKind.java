package caravan.rpc.description;

/** The scalar types of the format ({@code wire/interface.md} §4). */
public enum ScalarKind {
  /** {@code {"type": "boolean"}}. */
  BOOLEAN("boolean"),
  /** {@code {"type": "integer"}}: a whole number within ±(2^53−1). */
  INTEGER("integer"),
  /** {@code {"type": "number"}}: a finite IEEE-754 double. */
  NUMBER("number"),
  /** {@code {"type": "string"}}. */
  STRING("string"),
  /** {@code {"contentEncoding": "base64", "type": "string"}}: padded standard base64 on the wire. */
  BYTES("string");

  private final String jsonType;

  ScalarKind(String jsonType) {
    this.jsonType = jsonType;
  }

  /** The value of the type's {@code "type"} member: {@code "string"} for bytes. */
  public String jsonType() {
    return jsonType;
  }
}
