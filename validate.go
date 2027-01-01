package caravan

import (
	"context"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/fate"
	"github.com/paulxiep/caravan/internal/resolve"
)

// Validate says what is wrong with a definition and with what one target would make of it:
// the structure, what its parts say of each other, the compose file and the source tree, and
// what Caravan does not do on that target. The command checks every target of a definition,
// one that is named here is checked alone.
//
// A definition that was built in Go, or changed after it was loaded, is checked as one from a
// file is. A diagnostic has the line and the column of the file as long as the definition is
// what the file says.
//
// What is wrong with the definition is always a diagnostic, and never an error. There are at
// most 100, of which one says so where there are more. The error is not nil in two cases, and
// then there are no diagnostics: with no definition it is an *Error of kind ErrInvalid that
// holds definition.input-invalid, and when the context has ended it wraps that of the context.
func Validate(ctx context.Context, in Inputs) (Diagnostics, error) {
	if in.Definition == nil {
		d := diag.New(diag.DefinitionInputInvalid, "no definition was given to check")
		d.Hint = "set Definition to what LoadDefinition returns, or to a definition built in Go"
		return nil, &Error{Kind: ErrInvalid, Op: "validate", Diagnostics: Diagnostics{d}}
	}
	given := resolve.Inputs{Source: in.Source}
	if in.Compose != nil {
		given.Compose = &resolve.ComposeFile{Name: in.Compose.Name, Data: in.Compose.Bytes}
	}
	found, err := resolve.Definition(ctx, in.Definition, given, resolve.OneTarget(in.Target), fate.KeyHint())
	if err != nil {
		return nil, err
	}
	return found.Diagnostics, nil
}
