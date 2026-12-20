// Package wagons is the wagon scan: it walks one directory of a file system,
// reads the Python, Rust, TypeScript, JavaScript, Go and Java sources there with the
// recognizers, resolves the descriptions their markers name, checks the names
// and assembles the record of package github.com/paulxiep/caravan/wagons, by
// the rules of wire/wagons.md.
//
// The scan opens only directories, the source files a language selects and the
// descriptions markers name; it follows no link and runs nothing.
package wagons

import (
	"context"
	"fmt"
	"io/fs"
	"slices"
	"strings"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/wagons/ecmascript"
	"github.com/paulxiep/caravan/internal/wagons/golang"
	"github.com/paulxiep/caravan/internal/wagons/java"
	"github.com/paulxiep/caravan/internal/wagons/python"
	"github.com/paulxiep/caravan/internal/wagons/rust"
	"github.com/paulxiep/caravan/internal/wagons/source"
	"github.com/paulxiep/caravan/wagons"
)

// Result is what a scan found: the record, and the generated callers'
// references, which give no row.
type Result struct {
	List       *wagons.List
	References []Reference
}

// languages are the languages the scan lists.
func languages() []source.Language {
	return []source.Language{python.Language(), rust.Language(), ecmascript.TypeScript(), ecmascript.JavaScript(), golang.Language(), java.Language()}
}

// Scan scans opts.Dir of fsys. It returns the result and its diagnostics,
// which are the record's, sorted. Options it refuses give no result, one
// wagons.options-invalid and an error wrapping ErrInvalidOptions. A context
// done before the scan ends gives no result, no diagnostics and an error
// wrapping the context's. Everything else wrong with the tree is a diagnostic
// in the record.
func Scan(ctx context.Context, fsys fs.FS, opts wagons.Options) (*Result, diag.Diagnostics, error) {
	return scan(ctx, fsys, opts, languages())
}

func scan(ctx context.Context, fsys fs.FS, opts wagons.Options, langs []source.Language) (*Result, diag.Diagnostics, error) {
	root, refused := checkOptions(fsys, opts)
	if refused != nil {
		return nil, diag.Diagnostics{*refused}, fmt.Errorf("%w: %s", ErrInvalidOptions, refused.Message)
	}
	stopped := func(err error) (*Result, diag.Diagnostics, error) {
		return nil, nil, fmt.Errorf("wagons: the scan was stopped: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return stopped(err)
	}
	excluded := exclusions(root, opts.Exclude)
	// record returns what the scan found, unless the context ended during its
	// last operation: a stopped scan returns no record.
	record := func(rows []wagons.Wagon, refs []Reference, found diag.Diagnostics) (*Result, diag.Diagnostics, error) {
		if err := ctx.Err(); err != nil {
			return stopped(err)
		}
		list := &wagons.List{Root: root, Excluded: excluded, Wagons: rows, Diagnostics: found}
		return &Result{List: list, References: refs}, found, nil
	}
	if slices.Contains(excluded, ".") {
		return record([]wagons.Wagon{}, nil, diag.Diagnostics{})
	}
	if d := checkStart(fsys, root); d != nil {
		return record([]wagons.Wagon{}, nil, diag.Diagnostics{*d})
	}
	t := &tree{fsys: fsys, root: root, excluded: map[string]map[string]bool{}}
	for _, e := range excluded {
		slash := strings.LastIndexByte(e, '/')
		dir := e[:max(slash, 0)]
		if t.excluded[dir] == nil {
			t.excluded[dir] = map[string]bool{}
		}
		t.excluded[dir][e[slash+1:]] = true
	}
	files, found, err := t.walk(ctx, langs)
	if err != nil {
		return stopped(err)
	}
	rows, refs, found, err := assemble(ctx, t, files, found)
	if err != nil {
		return stopped(err)
	}
	return record(rows, refs, found)
}
