package description

import (
	"fmt"
	"strconv"
)

// Rule names, as wire/interface.md lists them. A Diagnostic's Rule is one of
// these; the names are stable.
const (
	// Step 1: the bytes as a JSON text.
	RuleUTF8           = "utf8"
	RuleBOM            = "bom"
	RuleJSONSyntax     = "json-syntax"
	RuleDuplicateKey   = "duplicate-key"
	RuleLoneSurrogate  = "lone-surrogate"
	RuleDuplicateEntry = "duplicate-entry"

	// Step 2: the byte form.
	RuleLineEnding     = "line-ending"
	RuleFinalNewline   = "final-newline"
	RuleIndentation    = "indentation"
	RuleLayout         = "layout"
	RuleStringEscape   = "string-escape"
	RuleNumberSpelling = "number-spelling"
	RuleKeyOrder       = "key-order"
	RuleListOrder      = "list-order"
	RulePairOrder      = "pair-order"
	RuleEmptyMember    = "empty-member"
	RuleVoidResult     = "void-result"

	// Step 3: the structure.
	RuleMemberType      = "member-type"
	RuleMissingMember   = "missing-member"
	RuleUnknownMember   = "unknown-member"
	RuleFormatValue     = "format-value"
	RuleNamePattern     = "name-pattern"
	RuleVersionGrammar  = "version-grammar"
	RuleTypeShape       = "type-shape"
	RuleInlineNamed     = "inline-named-type"
	RuleNamedTypeShape  = "named-type-shape"
	RuleNullableDetails = "nullable-details"

	// Step 4: the meaning.
	RuleDanglingReference = "dangling-reference"
	RuleDanglingError     = "dangling-error"
	RuleUnusedType        = "unused-type"
	RuleUnusedError       = "unused-error"
	RuleDuplicateName     = "duplicate-name"
	RuleCamelCollision    = "camel-collision"
	RuleUnknownRequired   = "unknown-required"
	RuleOmittableNullable = "omittable-not-nullable"
	RuleRequiredCycle     = "required-cycle"
	RuleDefaultInvalid    = "default-invalid"
)

// Diagnostic is the one fault a reader reports for a file it refuses.
type Diagnostic struct {
	// Rule is the rule name from wire/interface.md.
	Rule string
	// Line and Column locate the fault, both from 1. Lines end at each LF;
	// columns count UTF-8 bytes. The end of the file is the position just
	// after its last byte.
	Line, Column int
	// Offset is the same position as a 0-based byte offset into the input.
	Offset int
	// Expected is the text expected at that place: for a byte-form rule, what
	// the accepted form has there; otherwise the fixed text of the rule.
	Expected string
	// Message says what is wrong and how to produce the accepted form.
	Message string
}

// Error writes the diagnostic on one line: "line:column: rule: message
// (expected "...")".
func (d *Diagnostic) Error() string {
	return fmt.Sprintf("%d:%d: %s: %s (expected %s)", d.Line, d.Column, d.Rule, d.Message, strconv.Quote(d.Expected))
}

// Formattable reports whether Format can rewrite a file refused with this
// diagnostic into the accepted bytes, provided the file has no fault of
// another kind: the byte-order mark and every byte-form rule.
func (d *Diagnostic) Formattable() bool {
	switch d.Rule {
	case RuleBOM, RuleLineEnding, RuleFinalNewline, RuleIndentation, RuleLayout,
		RuleStringEscape, RuleNumberSpelling, RuleKeyOrder, RuleListOrder,
		RulePairOrder, RuleEmptyMember, RuleVoidResult:
		return true
	}
	return false
}

func newDiag(data []byte, offset int, rule, expected, message string) *Diagnostic {
	line, col := position(data, offset)
	return &Diagnostic{Rule: rule, Line: line, Column: col, Offset: offset, Expected: expected, Message: message}
}

func position(data []byte, offset int) (line, column int) {
	line = 1
	lineStart := 0
	for i := 0; i < offset && i < len(data); i++ {
		if data[i] == '\n' {
			line++
			lineStart = i + 1
		}
	}
	return line, offset - lineStart + 1
}
