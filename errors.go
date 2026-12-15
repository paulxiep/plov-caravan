package caravan

import (
	"fmt"
	"strings"
)

// ErrorKind classifies an Error. The zero value is not a kind.
type ErrorKind int

const (
	ErrInvalid            ErrorKind = iota + 1 // Diagnostics hold the reasons
	ErrUnsupportedVersion                      // a contract version this release does not read
	ErrUnknownTarget
	ErrCannotHonor  // a target cannot honor a stated requirement
	ErrLocked       // the state lock is held
	ErrStalePlan    // state or compiled digest differs from the change set's, or the saved plan is missing or altered
	ErrRunner       // the runner failed or exited non-zero
	ErrPartialApply // some actions applied; state written; plan again
)

var kindNames = [...]string{
	ErrInvalid:            "invalid input",
	ErrUnsupportedVersion: "unsupported version",
	ErrUnknownTarget:      "unknown target",
	ErrCannotHonor:        "cannot honor a requirement",
	ErrLocked:             "state locked",
	ErrStalePlan:          "stale plan",
	ErrRunner:             "runner failed",
	ErrPartialApply:       "partially applied",
}

// String names the kind. An unknown value renders as "ErrorKind(n)"; String
// never panics.
func (k ErrorKind) String() string {
	if k >= 1 && int(k) < len(kindNames) {
		return kindNames[k]
	}
	return fmt.Sprintf("ErrorKind(%d)", int(k))
}

// Error is the failure of a Caravan function. Diagnostics hold the reasons
// for an invalid input; Err is the underlying cause, if any.
type Error struct {
	Kind        ErrorKind
	Op          string // "load", "validate", "compile", "plan", "apply", "destroy", "outputs", "wagons"
	Diagnostics Diagnostics
	Err         error
}

// Error describes the failure on one line: the operation, the kind, how many
// diagnostics there are when more than one, the first one's message and code, and the
// underlying error. It is safe on a nil receiver, an unknown kind, a nil Err
// and empty Diagnostics.
func (e *Error) Error() string {
	if e == nil {
		return "caravan: <nil>"
	}
	var b strings.Builder
	b.WriteString("caravan")
	if e.Op != "" {
		b.WriteString(" ")
		b.WriteString(e.Op)
	}
	b.WriteString(": ")
	b.WriteString(e.Kind.String())
	if n := len(e.Diagnostics); n > 0 {
		first := e.Diagnostics[0]
		if n > 1 {
			fmt.Fprintf(&b, ": %d diagnostics, first", n)
		}
		fmt.Fprintf(&b, ": %s", first.Message)
		if first.Code != "" {
			fmt.Fprintf(&b, " [%s]", first.Code)
		}
	}
	if e.Err != nil {
		b.WriteString(": ")
		b.WriteString(e.Err.Error())
	}
	return b.String()
}

// Unwrap returns Err. It is safe on a nil receiver.
func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}
