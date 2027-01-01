package fate

import (
	"encoding/json"
	"strings"

	"github.com/paulxiep/caravan/internal/edit"
)

// reception is what becomes of an old value under its new key.
type reception uint8

const (
	// free: the new key is not there and takes the value.
	free reception = iota
	// nothing: the old key is written and holds nothing, and the new key is not there.
	nothing
	// same: the new key is there, says the same, and takes that.
	same
	// differs: the new key is there, and the two are not known to say the same.
	differs
	// unspelled: the old format read the spelling of a number or a truth value as text, and
	// a tree does not keep that spelling. In quotes, the new key can take it.
	unspelled
	// unfit: the new key does not take the value, whether or not it has the same one already.
	unfit
)

// renamed is an old key with the key that has its place.
type renamed struct {
	to string
	// destination is the place of the new key, as in a row.
	destination string
	// form is what the new key takes, as "text on one line".
	form string
	// empty is the value that the old format took an empty text for, if that is not what
	// the new key does when it is left out.
	empty string
	// unread says that the old format did nothing with the old key.
	unread bool
	// optional says that the new key may be left out.
	optional bool
	// also is what more a value that the author writes has to keep to, as words that follow.
	also string
}

// receive is the one check of whether a new key accepts what an old one holds. The offers
// for a file with no version and the hints for one that states its version both rest on it.
func (f *file) receive(r renamed, p place) reception {
	there, stated := p.sibling(r.to)
	text, isText := p.value.(string)
	switch {
	case stated && isText && there == text && f.refuses(r, there), stated && isEmpty(p.value) && !r.optional && f.refuses(r, there):
		return unfit
	case stated && isText && (there == text || text == "" && r.empty != "" && there == r.empty):
		return same
	case stated && isEmpty(p.value) && !r.optional:
		return same // there is nothing that could differ
	case stated:
		return differs
	case isEmpty(p.value):
		return nothing
	}
	switch p.value.(type) {
	case json.Number, bool:
		// Whether the spelling fits a list or a form cannot be known, so only a key that
		// takes any text is asked for it.
		if f.accepts(r.destination, "a") {
			return unspelled
		}
	case string:
		if f.accepts(r.destination, text) {
			return free
		}
	}
	return unfit
}

// rename says how to get from an old key to the new one.
func (f *file) rename(r renamed, p place) advice {
	old, to := asQuoted("", p.key), asQuoted("", r.to)
	here, there := p.pointer(), p.holder+at(r.to)

	switch f.receive(r, p) {
	case free:
		o := offering(with("rename {} to {}", old, to), remove(here), set(there, p.value))
		o.renames = true
		return do(o)
	case unspelled:
		o := offering(with("rename {} to {} and put its value in quotes", old, to), remove(here), chosen(there))
		o.renames = true
		return do(o)
	case nothing:
		return do(removing(p, with("remove {}, which holds nothing", old), old))
	case same:
		a := do(offering(with("remove {}", old), remove(here)))
		a.after = with(", since {} is there", to)
		return a
	case differs:
		return f.choose(r, p)
	}
	return ask(with("{} takes "+r.form+", and the value of {} is not that: ", to, old),
		offering(with("remove {} and write one under {}"+r.also, old, to), remove(here), chosen(there)))
}

// used says what the old format did with an old key, beside the new one.
func (r renamed) used(old phrase) phrase {
	if r.unread {
		return phraseOf("the old format acted on neither")
	}
	return with("the old format used {}", old)
}

// refuses says whether the place of the new key does not take what is there now. All of them
// take text and nothing else.
func (f *file) refuses(r renamed, there any) bool {
	text, isText := there.(string)
	return !isText || !f.accepts(r.destination, text)
}

// choose asks which of an old and a new key holds, where they are not known to say the
// same. To remove the old one alone would change what the file selects without a word, and
// is no way at all where the new key does not take what it holds.
func (f *file) choose(r renamed, p place) advice {
	old, to := asQuoted("", p.key), asQuoted("", r.to)
	here, there := p.pointer(), p.holder+at(r.to)
	now, _ := p.sibling(r.to)
	refused := f.refuses(r, now)
	asks := func(known, decide phrase, others ...offer) advice {
		if refused {
			known = with("{}; {} does not take what is there now", known, to)
		} else {
			others = append([]offer{offering(with("remove {} to keep {}", old, to), remove(here))}, others...)
		}
		if refused && isEmpty(now) { // it holds nothing, so there is nothing to decide between
			return ask(with("{}: ", known), others...)
		}
		return ask(with("{}: {}, and ", known, decide), others...)
	}
	write := func(words phrase, value edit.Edit) offer {
		return offering(with("remove {} and write under {} {}", old, to, words), remove(here), value)
	}
	which := phraseOf("decide which holds")
	switch text, isText := p.value.(string); {
	case text == "" && isText && r.empty != "":
		empty := asQuoted("", r.empty)
		return asks(with("the old format read the empty {} as {}, and {} does not say that", old, empty, to), which,
			write(empty, set(there, r.empty)))
	case isEmpty(p.value) && r.empty != "":
		return asks(with("what the old format read for {} is not known, since nothing after it, null and ~ did not mean the same to it", old), with("decide whether {} holds", to),
			write(phraseOf("the value that does, in quotes"), chosen(there)))
	case isEmpty(p.value):
		return asks(with("the old format read the empty {} as its default, and {} may say something else", old, to), which,
			removing(p, "remove both", with("{} and {}", old, to), r.to))
	case isText && f.accepts(r.destination, text):
		return asks(with("{} and {} differ, and {}", old, to, r.used(old)), which, write(with("what {} says", old), set(there, text)))
	}
	return asks(with("{} and {} are not known to say the same, and {}", old, to, r.used(old)), which,
		write(phraseOf("the value that does: "+r.form+r.also), chosen(there)))
}

// removing is the offer to take a member out, and others of the same map with it, told by
// words. Where nothing would be left of a map that has to hold something, the map goes, and
// the words say that: what is how the words name all that is in it.
func removing[W wording](p place, words W, what phrase, others ...string) offer {
	if len(p.object()) != 1+len(others) || !holdsSomething(p.holder) {
		o := offering(words, remove(p.pointer()))
		for _, key := range others {
			o.edits = append(o.edits, remove(p.holder+at(key)))
		}
		return o
	}
	whole := "remove the trigger, which is "
	if strings.HasPrefix(p.holder, "/targets/") {
		whole = "remove what this target states for the resource, which is "
	}
	return offering(with(whole+"{} alone", what), remove(p.holder))
}

// holdsSomething says whether the format refuses an empty map at a pointer: a trigger, and
// what a target states for a resource.
func holdsSomething(pointer string) bool {
	return matches("/entries/*/triggers/*", pointer) || matches("/targets/*/composition/*", pointer)
}
