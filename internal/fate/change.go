package fate

import (
	"slices"

	"github.com/paulxiep/caravan/internal/edit"
)

// change is what one finding asks to change, as data: its row declares it, and the words of
// the row are not in it.
type change struct {
	offers []revision
	// asks says that the author has something to decide before following an offer.
	asks bool
	// further says that an edit may reach further than the finding. Nothing is offered then.
	further bool
	binds   []binding
	asksFor *asked
	notices *overlapping
}

// binding is a setting name that a finding gives a thing beside its offers.
type binding struct {
	name
	when when
}

type when uint8

const (
	// inWords: the words tell the author to state the name.
	inWords when = iota
	// onceSettled: a finding that shows no offer will ask for the name after something else is
	// settled.
	onceSettled
)

// asked is a question of a finding, with what an answer can bring.
type asked struct {
	question question
	// entry is the one that asks, for a queue. path is that of the entries of which one
	// implements the wagon, or "" where any entry can.
	entry, path string
	// uses are the items that come to the entry that implements a wagon, and provider is that
	// one where the file says it. They count where the finding shows no offer.
	uses     []any
	provider string
}

// changeOf asks the row of a hit what it changes.
func (f *file) changeOf(h hit) change {
	a := h.row.advise(f, h)
	f.work.take(len(a.binds))
	for _, o := range a.offers {
		// A value that is a map or a list was counted where it was made.
		f.work.take(len(o.edits))
	}
	c := change{asksFor: a.asksFor}
	if f.work.out || !a.tells && !f.safe(h, a) {
		c.further = true
		c.binds = slices.DeleteFunc(slices.Clone(a.binds), func(b binding) bool { return b.when == inWords })
		return c
	}
	c.asks, c.binds = a.asks, a.binds
	for i, o := range a.offers {
		o.number = i
		c.offers = append(c.offers, o.revision)
	}
	if a.notice != nil {
		c.notices = &a.notice.overlapping
	}
	return c
}

// safe says whether the part a hit is about, and each part that an offer writes, is plain.
func (f *file) safe(h hit, a advice) bool {
	if f.plain == nil {
		return true
	}
	if !f.plain(h.exact(), h.row.about == aboutKey) {
		return false
	}
	return !slices.ContainsFunc(a.offers, func(o offer) bool {
		return !o.writesOnly(f.tree, func(t edit.Touch) bool { return f.plain(t.Pointer, t.OnKey) })
	})
}
