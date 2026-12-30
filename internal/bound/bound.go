// Package bound limits how many findings one call returns, and says so in a notice
// where there were more. Everything that returns findings of a definition cuts them
// here, so that one call gives one notice and the same input gives the same list.
package bound

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/paulxiep/caravan/internal/diag"
)

// Most is how many diagnostics one call returns at most, the notice of a cut
// among them.
const Most = 100

// Bounded collects what one call finds, and holds no more of it than the call can
// return. The zero value is ready for use.
type Bounded struct {
	kept    []numbered
	count   int
	stopped bool
}

type numbered struct {
	diag.Diagnostic
	number int
}

// Add takes one more finding. The findings are numbered from 0 in the order in
// which they are added. The hint has no part in which are kept, so it can be made
// later, see List.
func (b *Bounded) Add(d diag.Diagnostic) {
	b.kept = append(b.kept, numbered{d, b.count})
	b.count++
	if len(b.kept) >= 2*Most {
		b.keep(Most)
	}
}

// Stop says that the work ended before all of it was looked at, so that how much
// was not found is unknown.
func (b *Bounded) Stop() { b.stopped = true }

// Numbers returns the numbers of the findings that List will return, in its order, if none is
// added after this. It changes nothing of what List returns.
func (b *Bounded) Numbers() []int {
	of := Bounded{kept: slices.Clone(b.kept), count: b.count, stopped: b.stopped}
	of.cut()
	var out []int
	for _, k := range of.kept {
		out = append(out, k.number)
	}
	return out
}

// cut leaves what is returned beside the notice, in the order of diag.Diagnostics.Sort, and says
// whether there is a notice.
func (b *Bounded) cut() (notice bool) {
	notice = b.stopped || b.count > Most
	most := Most
	if notice {
		most--
	}
	b.keep(most)
	slices.SortFunc(b.kept, func(a, b numbered) int {
		return cmp.Or(diag.Order(a.Diagnostic, b.Diagnostic), cmp.Compare(a.number, b.number))
	})
	return notice
}

// keep leaves the first findings, up to most: errors before warnings, each in the
// order of diag.Diagnostics.Sort. So a list that held any error still holds one.
func (b *Bounded) keep(most int) {
	slices.SortFunc(b.kept, func(a, b numbered) int {
		return cmp.Or(cmp.Compare(a.Severity, b.Severity), diag.Order(a.Diagnostic, b.Diagnostic), cmp.Compare(a.number, b.number))
	})
	b.kept = slices.Clip(b.kept[:min(len(b.kept), most)])
}

// List returns what was found, in the order of diag.Diagnostics.Sort. Up to Most
// findings are all returned. Of more, one less than Most are, with one notice that
// says how many are not shown. After Stop the notice is there in any case, and
// says only that there may be more.
//
// The notice has the name of the document, and neither a pointer nor a line.
// finish, which may be nil, is called for each finding that is returned, with its
// number, and may add to it what has no part in the order, such as a hint.
func (b *Bounded) List(document string, finish func(number int, d *diag.Diagnostic)) diag.Diagnostics {
	cut := b.cut()
	var out diag.Diagnostics
	for _, k := range b.kept {
		if finish != nil {
			finish(k.number, &k.Diagnostic)
		}
		out = append(out, k.Diagnostic)
	}
	if cut {
		out = append(out, b.notice(document))
		out.Sort()
	}
	return out
}

func (b *Bounded) notice(document string) diag.Diagnostic {
	message := "not everything was looked at, so there may be more findings than those shown"
	if !b.stopped {
		message = fmt.Sprintf("%d more findings are not shown", b.count-len(b.kept))
	}
	d := diag.New(diag.DefinitionFindingsCut, message)
	d.File, d.Hint = document, "correct what is shown, and check the definition again to see the rest"
	return d
}

// Cut returns what one call found as the call returns it, see Bounded.List.
// stopped says that the work ended before all of it was looked at. found is not
// changed.
func Cut(document string, found diag.Diagnostics, stopped bool) diag.Diagnostics {
	b := Bounded{stopped: stopped}
	for _, d := range found {
		b.Add(d)
	}
	return b.List(document, nil)
}
