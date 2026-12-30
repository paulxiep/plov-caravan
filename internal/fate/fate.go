// Package fate says what became of each key and value of the format that a definition
// without a version is written in. Its rows are data: a place, a condition, a code, the
// words, and the edits that they tell. It reads the tree of such a file and its places,
// decodes nothing into types, opens nothing, and rewrites no file.
//
// A row fires where the file has to change, or where the format now does something else
// with it. A key that the format still has is left to the schema and the rules, which see
// its value once the version is stated. A finding prints no value that is written in the
// file.
package fate

import (
	"slices"

	"github.com/paulxiep/caravan/internal/bound"
	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/display"
	"github.com/paulxiep/caravan/internal/load"
)

// Check runs the rows once over the tree of a file that states no version, and returns
// exactly the findings of the rows that fire, sorted. It does not report the missing
// version, and it is not cut to what one call returns.
func Check(name string, tree any, places load.Places) diag.Diagnostics {
	f := newFile(name, tree, places, unlimited())
	var hits []hit
	var out diag.Diagnostics
	for _, found := range f.findings() {
		hits, out = append(hits, found.hit), append(out, found.diagnostic)
	}
	for i, c := range f.meet(hits) {
		out[i].Hint = c.hint()
	}
	return out
}

func newFile(name string, tree any, places load.Places, w *work) *file {
	return &file{name: name, tree: tree, places: places, plain: places.Plain, view: display.Written(places.Own), work: w}
}

// Unversioned is the whole answer for a file that reads and states no version: the
// missing version, then the findings of Check as far as one call returns them, with the
// notice of the cut where there were or may have been more. Past the budget on work it
// is the missing version and the finding that the definition is too large, and no more.
// It always holds the error of the missing version.
func Unversioned(name string, tree any, places load.Places) diag.Diagnostics {
	return unversioned(newFile(name, tree, places, newWork(maxWork)))
}

func unversioned(f *file) diag.Diagnostics {
	r := f.report()
	told := map[int]counsel{}
	for k, c := range r.met.counsels(r.returned) {
		told[r.returned[k]] = c
	}
	if !f.work.out {
		return r.list.List(f.name, func(number int, d *diag.Diagnostic) {
			if number > 0 {
				d.Hint = told[number-1].hint()
			}
		})
	}
	out := diag.Diagnostics{r.missing, f.whole(diag.DefinitionTooLarge,
		"the definition takes more work to check than Caravan does for one",
		"what is checked grows with the number of targets, entries, wagons and resources, with how many of them refer to each other, and with the length of the longest name")}
	out.Sort()
	return out
}

// report is what one call finds in a file that states no version, before any hint.
type report struct {
	missing diag.Diagnostic // the first of the list
	list    bound.Bounded
	met     *meeting
	// returned are the numbers in met of what the call returns.
	returned []int
}

func (f *file) report() *report {
	missing := f.whole(diag.DefinitionVersionMissing, "the definition does not state its version",
		`state the version of the format under the key "caravan", as the text "0.1", once everything else that is reported is settled`)

	// The missing version is the first of all: it is an error, and nothing stands before
	// the place of the whole file. So no cut takes it away.
	list := bound.Bounded{}
	var hits []hit
	var found []diag.Diagnostic
	list.Add(missing)
	f.work.measure(f.tree)
	stopped := f.run(bound.Most, func(h hit) {
		hits, found = append(hits, h), append(found, f.diagnostic(h))
	})
	if stopped {
		list.Stop()
	}
	// Which of two offers stays goes by the order of the findings. It is the public one,
	// here and in Check, so that a finding has the same hint in both.
	order := make([]int, len(hits))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int { return publicly(found[a], hits[a], found[b], hits[b]) })
	sorted := make([]hit, len(hits))
	for i, n := range order {
		sorted[i] = hits[n]
		list.Add(found[n])
	}
	// What is returned does not depend on the hints, so that is known before anything is decided.
	var returned []int
	for _, number := range list.Numbers() {
		if number > 0 {
			returned = append(returned, number-1)
		}
	}
	return &report{missing: missing, list: list, met: f.met(sorted), returned: returned}
}

// whole is a finding about the file as a whole.
func (f *file) whole(code diag.Code, message, hint string) diag.Diagnostic {
	d := diag.New(code, message)
	root, _ := f.places.At("")
	d.File, d.Line, d.Column, d.Hint = f.name, root.Value.Line, root.Value.Column, hint
	return d
}
