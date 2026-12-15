// Package caravan is the public Go interface of Caravan. This file holds the
// diagnostic types; they are aliases of the types in an internal package, so
// there is one definition.
package caravan

import "github.com/paulxiep/caravan/internal/diag"

// Severity classifies a Diagnostic.
type Severity = diag.Severity

const (
	// SeverityError marks a finding that makes the result unusable.
	SeverityError = diag.SeverityError
	// SeverityWarning marks a finding that leaves the result usable.
	SeverityWarning = diag.SeverityWarning
)

// Diagnostic is one finding, with a stable Code of the form "<area>.<name>".
type Diagnostic = diag.Diagnostic

// Diagnostics is a list of Diagnostic; HasErrors reports whether any is an error.
type Diagnostics = diag.Diagnostics
