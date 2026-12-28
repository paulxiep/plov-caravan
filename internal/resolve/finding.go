package resolve

import (
	"cmp"
	"reflect"
	"slices"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/edit"
)

// Kind is what a finding is about.
type Kind string

// The kinds. A trigger has no id: its subject has the id of its entry.
const (
	OfDefinition Kind = "definition"
	OfEntry      Kind = "entry"
	OfWagon      Kind = "wagon"
	OfResource   Kind = "resource"
	OfSecret     Kind = "secret"
	OfTarget     Kind = "target"
	OfTrigger    Kind = "trigger"
	OfCompose    Kind = "compose file"
)

// Subject is the thing a finding is about. It is named by what the thing is and
// not by its place, so that a finding about an item of a list keeps its subject
// when an item before it is taken out.
type Subject struct {
	Kind Kind
	// ID is the id of the thing, or of the entry of a trigger.
	ID string
	// Part says which part of the thing is meant, where it has several of a kind:
	// a key, the name an item refers to, or the kind of a trigger with what it
	// waits for.
	Part string
}

// Finding is a diagnostic with what it is about. It holds the text of the
// definition whether or not that may be shown. Only its Diagnostic is for
// showing.
type Finding struct {
	Code diag.Code
	// Target is the id of the target the finding is about, and empty for one about
	// the definition alone. Two targets that fail in one place are two findings.
	Target  string
	Subject Subject
	// Pointer is the exact place, which the diagnostic's may be a part of.
	// It is in the compose file for a finding about that file, and else in the
	// definition.
	Pointer string
	// OnKey says that the finding is about the key written at the place, and not
	// about the value there.
	OnKey bool

	// Fixes are what the hint of the diagnostic says to do, as data. There are none
	// where the hint states the rule alone.
	Fixes []Fix
	// remedy is what the hint says to do in the compose file, as edits of the tree of
	// that file. One that has Choose set is for the author to fill in.
	remedy []edit.Edit

	// occurrence tells apart the findings that a reader of another file made in one
	// pass: their place in its order, from 1. That reader shortens a pointer where a key
	// may not be shown, and reads a text again wherever it is used, so two of its
	// findings can be equal in all else and still be two faults. A finding of a rule
	// has 0, and two of those that are equal in every member are one.
	occurrence int

	Diagnostic diag.Diagnostic
}

func compareBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return -1
	}
	return 1
}

// compare orders findings by all they hold: 0 is the same finding. The findings of a
// reader stay in the order it made them in, after those of the rules.
func (f Finding) compare(g Finding) int {
	return cmp.Or(
		cmp.Compare(f.occurrence, g.occurrence),
		cmp.Compare(f.Pointer, g.Pointer),
		compareBool(f.OnKey, g.OnKey),
		cmp.Compare(f.Code.String(), g.Code.String()),
		cmp.Compare(f.Target, g.Target),
		cmp.Compare(f.Subject.Kind, g.Subject.Kind),
		cmp.Compare(f.Subject.ID, g.Subject.ID),
		cmp.Compare(f.Subject.Part, g.Subject.Part),
		cmp.Compare(f.Diagnostic.Message, g.Diagnostic.Message),
		cmp.Compare(f.Diagnostic.Hint, g.Diagnostic.Hint),
	)
}

// ordered puts findings in their fixed order, and keeps one of those that are
// equal in every member. The public sort does not know the exact place, so this
// order decides between findings that are equal in all they show.
func ordered(found []Finding) []Finding {
	slices.SortStableFunc(found, Finding.compare)
	return slices.CompactFunc(found, func(a, b Finding) bool { return a.compare(b) == 0 && reflect.DeepEqual(a.Fixes, b.Fixes) })
}

func public(found []Finding) diag.Diagnostics {
	var out diag.Diagnostics
	for _, f := range found {
		out = append(out, f.Diagnostic)
	}
	return out
}
