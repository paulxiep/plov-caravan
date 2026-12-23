package caravan.rpc.description;

import caravan.rpc.internal.json.JsonReader;

/** Diagnostics at byte offsets of a file. */
final class Faults {
  private Faults() {}

  /** The refusal of {@code bytes} under {@code rule}, at the line and column of {@code offset}. */
  static DescriptionException at(byte[] bytes, int offset, Rule rule, String expected, String message) {
    JsonReader.Position position = JsonReader.position(bytes, offset);
    return new DescriptionException(new Diagnostic(rule, position.line(), position.column(), expected, message));
  }
}
