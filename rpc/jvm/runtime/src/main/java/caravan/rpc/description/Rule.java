package caravan.rpc.description;

/**
 * Every way a description can be refused, by its stable rule name ({@code wire/interface.md}
 * §13), with the step that checks it and whether the formatter repairs it.
 */
public enum Rule {
  // Step 1: the bytes as a JSON text.
  UTF8("utf8", 1),
  BOM("bom", 1),
  JSON_SYNTAX("json-syntax", 1),
  DUPLICATE_KEY("duplicate-key", 1),
  LONE_SURROGATE("lone-surrogate", 1),
  DUPLICATE_ENTRY("duplicate-entry", 1),
  // Step 2: the byte form.
  LINE_ENDING("line-ending", 2),
  FINAL_NEWLINE("final-newline", 2),
  INDENTATION("indentation", 2),
  LAYOUT("layout", 2),
  STRING_ESCAPE("string-escape", 2),
  NUMBER_SPELLING("number-spelling", 2),
  KEY_ORDER("key-order", 2),
  LIST_ORDER("list-order", 2),
  PAIR_ORDER("pair-order", 2),
  EMPTY_MEMBER("empty-member", 2),
  VOID_RESULT("void-result", 2),
  // Step 3: the structure.
  MEMBER_TYPE("member-type", 3),
  MISSING_MEMBER("missing-member", 3),
  UNKNOWN_MEMBER("unknown-member", 3),
  FORMAT_VALUE("format-value", 3),
  NAME_PATTERN("name-pattern", 3),
  VERSION_GRAMMAR("version-grammar", 3),
  TYPE_SHAPE("type-shape", 3),
  INLINE_NAMED_TYPE("inline-named-type", 3),
  NAMED_TYPE_SHAPE("named-type-shape", 3),
  NULLABLE_DETAILS("nullable-details", 3),
  // Step 4: the meaning.
  DANGLING_REFERENCE("dangling-reference", 4),
  DANGLING_ERROR("dangling-error", 4),
  UNUSED_TYPE("unused-type", 4),
  UNUSED_ERROR("unused-error", 4),
  DUPLICATE_NAME("duplicate-name", 4),
  CAMEL_COLLISION("camel-collision", 4),
  UNKNOWN_REQUIRED("unknown-required", 4),
  OMITTABLE_NOT_NULLABLE("omittable-not-nullable", 4),
  REQUIRED_CYCLE("required-cycle", 4),
  DEFAULT_INVALID("default-invalid", 4);

  private final String ruleName;
  private final int step;

  Rule(String ruleName, int step) {
    this.ruleName = ruleName;
    this.step = step;
  }

  /** The rule's name as the format and the shared vectors write it, such as {@code json-syntax}. */
  public String ruleName() {
    return ruleName;
  }

  /** The reading step that checks the rule, 1 to 4. */
  public int step() {
    return step;
  }

  /** Whether the formatter repairs a fault of this rule (when the file has no fault of another kind): {@code bom} and every step-2 rule. */
  public boolean formattable() {
    return this == BOM || step == 2;
  }

  /** The rule called {@code ruleName}. */
  public static Rule named(String ruleName) {
    for (Rule rule : values()) {
      if (rule.ruleName.equals(ruleName)) {
        return rule;
      }
    }
    throw new IllegalArgumentException("no rule is called " + ruleName);
  }
}
