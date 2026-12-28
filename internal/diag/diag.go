// Package diag holds Caravan's diagnostics: the Diagnostic value, its order,
// the catalog of codes, and the text and JSON forms.
//
// The public package re-exports Diagnostic, Diagnostics and Severity as type
// aliases; this package owns them so the rest of the module can build and
// print diagnostics without importing the public package.
package diag

import (
	"cmp"
	"fmt"
	"slices"
)

// Severity classifies a Diagnostic. The zero value is not a severity.
type Severity int

const (
	// SeverityError marks a finding that makes the result unusable.
	SeverityError Severity = 1
	// SeverityWarning marks a finding that leaves the result usable.
	SeverityWarning Severity = 2
)

// String returns "error" or "warning". Any other value renders as
// "Severity(n)"; String never panics.
func (s Severity) String() string {
	switch s {
	case SeverityError:
		return "error"
	case SeverityWarning:
		return "warning"
	default:
		return fmt.Sprintf("Severity(%d)", int(s))
	}
}

// Diagnostic is one finding. Absent members are the zero value: an empty
// string, or a Line and Column of 0.
type Diagnostic struct {
	Severity     Severity
	Code         string // stable, "<area>.<name>", for example "wagons.name-invalid"
	Pointer      string // JSON Pointer into a document, when the finding is in one
	File         string // set when the finding has a file
	Line, Column int    // from 1; Column counts UTF-8 bytes
	Message      string
	Hint         string
}

// Diagnostics is a list of Diagnostic.
type Diagnostics []Diagnostic

// HasErrors reports whether any diagnostic has SeverityError. It is safe on a
// nil or empty list.
func (d Diagnostics) HasErrors() bool {
	for _, x := range d {
		if x.Severity == SeverityError {
			return true
		}
	}
	return false
}

// Sort orders d in place by file (an absent file first, then byte order), line,
// column, code and message. The sort is stable: diagnostics equal in all five
// keep their relative order.
func (d Diagnostics) Sort() { slices.SortStableFunc(d, Order) }

// Order compares two diagnostics by the keys of Sort. Every list that is put in
// the public order uses it, so that no two orders can differ.
func Order(a, b Diagnostic) int {
	return cmp.Or(
		cmp.Compare(a.File, b.File),
		cmp.Compare(a.Line, b.Line),
		cmp.Compare(a.Column, b.Column),
		cmp.Compare(a.Code, b.Code),
		cmp.Compare(a.Message, b.Message),
	)
}
