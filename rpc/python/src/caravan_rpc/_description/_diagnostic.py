"""The one diagnostic a reader returns for a refused description (``wire/interface.md`` §13)."""

from __future__ import annotations

# Step 1: the bytes as a JSON text.
UTF8 = "utf8"
BOM = "bom"
JSON_SYNTAX = "json-syntax"
DUPLICATE_KEY = "duplicate-key"
LONE_SURROGATE = "lone-surrogate"
DUPLICATE_ENTRY = "duplicate-entry"

# Step 2: the byte form.
LINE_ENDING = "line-ending"
FINAL_NEWLINE = "final-newline"
INDENTATION = "indentation"
LAYOUT = "layout"
STRING_ESCAPE = "string-escape"
NUMBER_SPELLING = "number-spelling"
KEY_ORDER = "key-order"
LIST_ORDER = "list-order"
PAIR_ORDER = "pair-order"
EMPTY_MEMBER = "empty-member"
VOID_RESULT = "void-result"

# Step 3: the structure.
MEMBER_TYPE = "member-type"
MISSING_MEMBER = "missing-member"
UNKNOWN_MEMBER = "unknown-member"
FORMAT_VALUE = "format-value"
NAME_PATTERN = "name-pattern"
VERSION_GRAMMAR = "version-grammar"
TYPE_SHAPE = "type-shape"
INLINE_NAMED_TYPE = "inline-named-type"
NAMED_TYPE_SHAPE = "named-type-shape"
NULLABLE_DETAILS = "nullable-details"

# Step 4: the meaning.
DANGLING_REFERENCE = "dangling-reference"
DANGLING_ERROR = "dangling-error"
UNUSED_TYPE = "unused-type"
UNUSED_ERROR = "unused-error"
DUPLICATE_NAME = "duplicate-name"
CAMEL_COLLISION = "camel-collision"
UNKNOWN_REQUIRED = "unknown-required"
OMITTABLE_NOT_NULLABLE = "omittable-not-nullable"
REQUIRED_CYCLE = "required-cycle"
DEFAULT_INVALID = "default-invalid"

STEP_1_RULES = (UTF8, BOM, JSON_SYNTAX, DUPLICATE_KEY, LONE_SURROGATE, DUPLICATE_ENTRY)
STEP_2_RULES = (
    LINE_ENDING,
    FINAL_NEWLINE,
    INDENTATION,
    LAYOUT,
    STRING_ESCAPE,
    NUMBER_SPELLING,
    KEY_ORDER,
    LIST_ORDER,
    PAIR_ORDER,
    EMPTY_MEMBER,
    VOID_RESULT,
)
STEP_3_RULES = (
    MEMBER_TYPE,
    MISSING_MEMBER,
    UNKNOWN_MEMBER,
    FORMAT_VALUE,
    NAME_PATTERN,
    VERSION_GRAMMAR,
    TYPE_SHAPE,
    INLINE_NAMED_TYPE,
    NAMED_TYPE_SHAPE,
    NULLABLE_DETAILS,
)
STEP_4_RULES = (
    DANGLING_REFERENCE,
    DANGLING_ERROR,
    UNUSED_TYPE,
    UNUSED_ERROR,
    DUPLICATE_NAME,
    CAMEL_COLLISION,
    UNKNOWN_REQUIRED,
    OMITTABLE_NOT_NULLABLE,
    REQUIRED_CYCLE,
    DEFAULT_INVALID,
)
RULES = STEP_1_RULES + STEP_2_RULES + STEP_3_RULES + STEP_4_RULES

# The byte-form rules a formatter repairs; ``bom`` is the one step-1 rule it repairs.
FORMATTABLE_RULES = frozenset((BOM,) + STEP_2_RULES)


class Diagnostic(ValueError):
    """Why a description file is refused, and where.

    ``rule`` is one of the names of ``wire/interface.md`` §13. ``line`` and
    ``column`` count from 1; a column counts UTF-8 bytes, not characters.
    ``expected`` is the text the accepted form has at that place (or the
    rule's fixed text), and ``message`` says how to produce the accepted form.
    """

    def __init__(self, rule: str, line: int, column: int, expected: str, message: str) -> None:
        super().__init__(f"{line}:{column}: {rule}: {message}")
        self.rule = rule
        self.line = line
        self.column = column
        self.expected = expected
        self.message = message

    @property
    def formattable(self) -> bool:
        """Whether the format command turns the file into the accepted form (if this is its only kind of fault)."""
        return self.rule in FORMATTABLE_RULES

    def __repr__(self) -> str:
        return (
            f"Diagnostic(rule={self.rule!r}, line={self.line}, column={self.column}, "
            f"expected={self.expected!r}, message={self.message!r})"
        )


def position(data: bytes, offset: int) -> tuple[int, int]:
    """Line and column (UTF-8 bytes, both from 1) of ``offset``; ``len(data)`` is the end of the file."""
    line = data.count(b"\n", 0, offset) + 1
    column = offset - (data.rfind(b"\n", 0, offset) + 1) + 1
    return line, column


def at(data: bytes, offset: int, rule: str, expected: str, message: str) -> Diagnostic:
    """A diagnostic at a byte offset of ``data``."""
    line, column = position(data, offset)
    return Diagnostic(rule, line, column, expected, message)
