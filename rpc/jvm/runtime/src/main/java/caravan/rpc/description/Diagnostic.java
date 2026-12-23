package caravan.rpc.description;

import caravan.rpc.internal.json.JsonStrings;
import java.util.Objects;

/**
 * Why a description is refused, and where ({@code wire/interface.md} §12, §13). {@code line} and
 * {@code column} count from 1, the column in UTF-8 bytes; {@code expected} is the text the
 * accepted form has there, or the rule's fixed text; {@code message} says how to produce the
 * accepted form. For steps 1 and 2 the rule, line, column and expected text are binding; for
 * steps 3 and 4 only the rule.
 */
public record Diagnostic(Rule rule, int line, int column, String expected, String message) {
  public Diagnostic {
    Objects.requireNonNull(rule, "rule");
    Objects.requireNonNull(expected, "expected");
    Objects.requireNonNull(message, "message");
  }

  /** Whether the formatter repairs this fault, when the file has no fault of another kind. */
  public boolean formattable() {
    return rule.formattable();
  }

  /** {@code <file>:<line>:<column>: <rule>: <message> (expected "<text>")}, as the conformance kit writes it. */
  public String spell(String file) {
    return file + ":" + line + ":" + column + ": " + rule.ruleName() + ": " + message + " (expected " + JsonStrings.quote(expected) + ")";
  }
}
