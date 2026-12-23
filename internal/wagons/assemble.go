package wagons

import (
	"cmp"
	"context"
	"slices"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/wagons/source"
	"github.com/paulxiep/caravan/wagons"
)

// Reference is a generated caller's use of a description. It gives no row; it
// is kept so that a later step can check the versions callers were built for.
type Reference struct {
	File     string // the caller's file, relative to the root
	Line     int    // the line of its first marker
	Column   int    // the column of its first marker, in bytes
	Language string
	Name     string // the interface's name, the description's
	// Description is the description the caller was built from.
	Description wagons.Description
}

// row is a declaration's outcome: a row, a reference, or one finding.
type row struct {
	wagon     *wagons.Wagon
	reference *Reference
	finding   *diag.Diagnostic
	column    int
}

// declare decides one declaration of a source file: the first finding that
// applies, in the order of the contract's table, or its row or reference.
func declare(ctx context.Context, descs *descriptions, f sourceFile, decl source.Declaration) (row, error) {
	var at source.Position
	if len(decl.Markers) > 0 {
		at = decl.Markers[0]
	}
	fail := func(code diag.Code, message, hint string) row {
		d := diag.New(code, message)
		d.File, d.Line, d.Column, d.Hint = f.path, at.Line, at.Column, hint
		return row{finding: &d}
	}
	if m := nameFault(f.language, decl.Name, decl.Description != nil); m != "" {
		return fail(diag.WagonsNameInvalid, m, ""), nil
	}
	if decl.Description == nil {
		if decl.Role == source.Calls {
			return row{}, nil
		}
		w := wagons.Wagon{Interface: decl.Name, Language: f.language.Name, File: f.path, Line: at.Line}
		return row{wagon: &w, column: at.Column}, nil
	}
	lit := *decl.Description
	if m := pathFault(lit); m != "" {
		return fail(diag.WagonsDescriptionName, m, ""), nil
	}
	p, where := resolve(f.dir, lit)
	switch where {
	case outside:
		m, hint := outsideScan(lit)
		return fail(diag.WagonsDescriptionOutsideScan, m, hint), nil
	case missing:
		return fail(diag.WagonsDescriptionMissing, missingDescription(lit), ""), nil
	case unreachable:
		return fail(diag.WagonsDescriptionUnreadable, unreadableDescription(lit), ""), nil
	}
	l, err := descs.load(ctx, p)
	switch {
	case err != nil:
		return row{}, err
	case l.tooLarge:
		return fail(diag.WagonsDescriptionUnreadable, largeDescription(lit), ""), nil
	case l.unreadable:
		return fail(diag.WagonsDescriptionUnreadable, unreadableDescription(lit), ""), nil
	case l.desc == nil:
		d := invalidDescription(p, l)
		return row{finding: &d}, nil
	}
	if m := lengthFault(l.desc.Name); m != "" {
		return fail(diag.WagonsNameInvalid, m, ""), nil
	}
	if m := mismatch(decl, l.desc.Name); m != "" {
		return fail(diag.WagonsNameMismatch, m, ""), nil
	}
	ref := wagons.Description{Path: p, Version: l.desc.Version.String(), Digest: l.desc.Digest}
	if g := decl.Generated; g != nil && (g.Version != ref.Version || g.Digest != ref.Digest) {
		noun := cmp.Or(g.Noun, "module")
		return fail(diag.WagonsGeneratedStale, staleDescription(lit, noun), "generate the "+noun+" again"), nil
	}
	if decl.Role == source.Calls {
		return row{reference: &Reference{
			File: f.path, Line: at.Line, Column: at.Column, Language: f.language.Name,
			Name: l.desc.Name, Description: ref,
		}}, nil
	}
	w := wagons.Wagon{Interface: l.desc.Name, Language: f.language.Name, File: f.path, Line: at.Line, Description: &ref}
	return row{wagon: &w, column: at.Column}, nil
}

// assemble decides every declaration of every file and returns the rows, the
// references and the findings, each sorted as the record states.
func assemble(ctx context.Context, t *tree, files []sourceFile, found diag.Diagnostics) ([]wagons.Wagon, []Reference, diag.Diagnostics, error) {
	descs := &descriptions{tree: t, found: map[string]loaded{}}
	var rows []row
	var refs []Reference
	for _, f := range files {
		for _, d := range f.file.Findings {
			d.File = f.path
			found = append(found, d)
		}
		for _, decl := range f.file.Declarations {
			r, err := declare(ctx, descs, f, decl)
			if err != nil {
				return nil, nil, nil, err
			}
			switch {
			case r.finding != nil:
				found = append(found, *r.finding)
			case r.wagon != nil:
				rows = append(rows, r)
			case r.reference != nil:
				refs = append(refs, *r.reference)
			}
		}
	}
	slices.SortStableFunc(rows, func(a, b row) int {
		return cmp.Or(cmp.Compare(a.wagon.File, b.wagon.File), cmp.Compare(a.wagon.Line, b.wagon.Line), cmp.Compare(a.column, b.column))
	})
	slices.SortStableFunc(refs, func(a, b Reference) int {
		return cmp.Or(cmp.Compare(a.File, b.File), cmp.Compare(a.Line, b.Line), cmp.Compare(a.Column, b.Column))
	})
	found.Sort()
	list := []wagons.Wagon{}
	for _, r := range rows {
		list = append(list, *r.wagon)
	}
	return list, refs, found, nil
}
