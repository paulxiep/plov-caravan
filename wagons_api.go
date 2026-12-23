package caravan

import (
	"context"
	"errors"
	"io/fs"

	scan "github.com/paulxiep/caravan/internal/wagons"
	"github.com/paulxiep/caravan/wagons"
)

// ListWagons lists the wagons declared in the Python, Rust, TypeScript,
// JavaScript, Go and Java source below opts.Dir of root, by the rules of wire/wagons.md. It
// only reads files: it runs nothing, builds nothing and uses no network.
//
// Anything wrong with the tree, the starting directory included, is a
// diagnostic of the list, never an error; a list that holds an error is
// incomplete. The Diagnostics returned are the list's own. There is no list in
// two cases: options it refuses give one wagons.options-invalid and an *Error
// of kind ErrInvalid holding it, and a context that ends before the scan does
// gives an error wrapping the context's.
//
// No link is followed, the starting directory's components included, as far
// as root's directory entries report links. wagons.Encode writes the list's
// published bytes.
func ListWagons(ctx context.Context, root fs.FS, opts wagons.Options) (*wagons.List, Diagnostics, error) {
	found, ds, err := scan.Scan(ctx, root, opts)
	switch {
	case errors.Is(err, scan.ErrInvalidOptions):
		return nil, ds, &Error{Kind: ErrInvalid, Op: "wagons", Diagnostics: ds}
	case err != nil:
		return nil, nil, err
	}
	return found.List, ds, nil
}
