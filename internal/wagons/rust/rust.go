// Package rust recognizes the wagon markers of the Rust SDK in a source
// file's text, by the rules of wire/wagons.md.
//
// A file is split into tokens (lex.go), its items are walked from the file's
// own module down, each bracket on an explicit stack (walk.go), the bindings
// of each module are kept as data (bindings.go), and each item's markers are
// then decided in the published order: identity, position, arguments, and
// agreement (marker.go).
package rust

import (
	"cmp"
	"slices"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/wagons/source"
)

// Language returns the recognizer of *.rs files.
func Language() source.Language {
	return source.Language{Name: "rust", Extensions: []string{".rs"}, Recognize: recognize, ValidName: validName}
}

func recognize(data []byte) source.File {
	lines := source.NewLines(data)
	toks, f := lex(data)
	if f != nil {
		return source.File{Findings: []diag.Diagnostic{source.Malformed(lines.At(f.at), "Rust", f.reason)}}
	}
	r := &reader{data: data, toks: toks, lines: lines, includeMacro: -1}
	r.walk()
	return r.decide()
}

// unbound is a root name whose identity is not established for some use: the
// first binding that prevents it, or -1, and its first such use.
type unbound struct{ prevent, use int }

// decide turns the walk's marker groups into the file's declarations and
// findings. Identity comes first: a marker whose identity is not established
// is not the SDK's, so it leaves its group, and the file gets one warning per
// root name. Then position, then the arguments and the agreement of the
// markers left in a listed group.
func (r *reader) decide() source.File {
	var out source.File
	roots := map[string]*unbound{}
	for _, g := range r.groups {
		g.markers = r.established(g, roots)
		if len(g.markers) == 0 {
			continue
		}
		first := r.lines.At(g.markers[0].at)
		switch g.place {
		case notOnTraitPlace:
			out.Findings = append(out.Findings, source.NotOnTrait(first))
		case inBlockPlace:
			out.Findings = append(out.Findings, source.InBlock(first))
		case inMacroPlace:
			out.Findings = append(out.Findings, source.InMacro(first))
		default:
			d, f := r.declare(g)
			if f != nil {
				out.Findings = append(out.Findings, *f)
			} else {
				out.Declarations = append(out.Declarations, *d)
			}
		}
	}
	for root, u := range roots {
		at := u.use
		if u.prevent >= 0 {
			at = u.prevent
		}
		out.Findings = append(out.Findings, source.NotBound(r.lines.At(at), root))
	}
	out.Findings = append(out.Findings, r.renames...)
	diag.Diagnostics(out.Findings).Sort()
	slices.SortStableFunc(out.Declarations, func(a, b source.Declaration) int {
		return cmp.Compare(a.Markers[0].Offset, b.Markers[0].Offset)
	})
	return out
}

// established returns the markers of g that are the SDK's, and adds each
// other one to the root names that are not established.
func (r *reader) established(g group, roots map[string]*unbound) []marker {
	var sdk []marker
	for _, m := range g.markers {
		ok, root, prevent := r.identity(g.mod, m.ref)
		if ok {
			sdk = append(sdk, m)
			continue
		}
		u := roots[root]
		if u == nil {
			u = &unbound{prevent: -1, use: m.at}
			roots[root] = u
		}
		u.prevent = earliest(u.prevent, prevent)
		u.use = min(u.use, m.at)
	}
	return sdk
}

// validName reports whether name may be listed without a description:
// ^[A-Z][A-Za-z0-9]*$.
func validName(name string) bool {
	if name == "" || name[0] < 'A' || name[0] > 'Z' {
		return false
	}
	for i := 1; i < len(name); i++ {
		c := name[i]
		if !('a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || isDigit(c)) {
			return false
		}
	}
	return true
}
