package fate

import (
	"slices"

	"github.com/paulxiep/caravan/internal/display"
	"github.com/paulxiep/caravan/internal/edit"
)

// revision is one way to change the file: the edits, in order. In one that has Choose set,
// the author writes the value.
type revision struct {
	edits []edit.Edit
	// renames says that the first two edits give a member another key. They write that key
	// and its value, and not the map it is in.
	renames bool
	// number is its place among those of its finding, however many of them are withheld.
	number int
}

// writesOnly says whether test holds for each part of a tree that the edits write. They are
// asked about one by one: together they would be compared with each other, and there can be
// one for each use of a resource.
func (o revision) writesOnly(tree any, test func(edit.Touch) bool) bool {
	edits := o.edits
	if o.renames {
		if !test(edit.Touch{Pointer: edits[0].Pointer, OnKey: true}) {
			return false
		}
		edits = edits[2:]
	}
	return !slices.ContainsFunc(edits, func(e edit.Edit) bool {
		return slices.ContainsFunc(edit.Touches(tree, e), func(t edit.Touch) bool { return !test(t) })
	})
}

// offer is one way to follow a finding: what it changes, and the words that tell it. Both
// are made in one place, so that a hint says what the edits do.
type offer struct {
	words phrase
	revision
}

// and returns an offer that does more, told as one.
func (o offer) and(words string, more ...edit.Edit) offer { return andSaid(o, words, more...) }

func andSaid[W wording](o offer, words W, more ...edit.Edit) offer {
	o.words = strung(o.words, phraseOf(words))
	o.edits = append(slices.Clone(o.edits), more...)
	return o
}

// advice is what a row says of a finding. What it changes and asks is read by changeOf, and
// the phrases when the hint is told.
type advice struct {
	// before and after are words around the offers. Without offers, before is the hint.
	before phrase
	offers []offer
	after  phrase
	// asks says that the author has something to decide before following an offer.
	asks bool
	// tells says that the hint asks for no edit of the file, so that it holds wherever it
	// is read.
	tells bool
	// notice is what the finding tells of the file as it is. It holds whatever becomes of
	// the offers, and is told last.
	notice *notice
	// binds are the setting names that the finding gives beside its offers, and asksFor the question
	// that it asks, with what an answer brings.
	binds   []binding
	asksFor *asked
	// open is told after the offers where an answer to that question can give the entry that
	// asks it a name twice.
	open phrase
}

// notice asks for what a file gives twice already, and has the words for it.
type notice struct {
	overlapping
	// found and end stand around what is found, and otherwise in place of all three where it
	// is nothing.
	found, end, otherwise phrase
}

func do(o offer) advice { return advice{offers: []offer{o}} }

func ask[W wording](before W, offers ...offer) advice {
	return advice{before: phraseOf(before), offers: offers, asks: true}
}

func tell[W wording](words W) advice { return advice{before: phraseOf(words), tells: true} }

func remove(pointer string) edit.Edit { return edit.Edit{Action: edit.Remove, Pointer: pointer} }

func set(pointer string, value any) edit.Edit {
	return edit.Edit{Action: edit.Set, Pointer: pointer, Value: edit.Freeze(value)}
}

// chosen sets a value that the author writes.
func chosen(pointer string) edit.Edit {
	return edit.Edit{Action: edit.Set, Pointer: pointer, Choose: true}
}

func offering[W wording](words W, edits ...edit.Edit) offer {
	return offer{phraseOf(words), revision{edits: edits}}
}

// withReason adds to a rule why there is no more advice.
func withReason(rule string) string { return rule + "; " + display.EditReachesFurther }
