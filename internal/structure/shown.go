package structure

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/paulxiep/caravan/internal/display"
)

// This file is the one way for what an author wrote to get into words. Each key and
// each value is asked for here, and comes back with the decision of package display.
// The rules for the other files are that a written key is named by member, a written
// value by cannotBe and typed, and a change made out of either by a proposal that
// says so, see proposal.echoes.

// shows decides what of the written text the words of a finding may have.
type shows struct {
	view display.View
	// all has every text in the words. They are then for telling two findings apart, and
	// nobody reads them: two that differ only in what is withheld are still two.
	all bool
}

// key returns the key at a place, and whether it may be shown.
func (s shows) key(place []string) (string, bool) {
	if s.all {
		return place[len(place)-1], true
	}
	t := s.view.Key(pointer(place))
	return t.String(), t.Shown()
}

// value returns the value at a place as show writes it, and whether it may be shown.
func (s shows) value(place []string, v any) (string, bool) {
	if s.all {
		return show(v), true
	}
	t := s.view.Value(pointer(place), show(v))
	return t.String(), t.Shown()
}

// member returns the key the finding is about, in quotes and with a space before it,
// or nothing where it is withheld.
func (f fault) member() string {
	if key, ok := f.shows.key(f.place); ok {
		return " " + quote(key)
	}
	return ""
}

// valueShown says whether the refused value may be shown.
func (f fault) valueShown() bool {
	_, ok := f.shows.value(tokensOf(f.Pointer), f.value)
	return ok
}

// cannotBe says that a place does not take the value it has.
func (f fault) cannotBe() string {
	if isScalar(f.value) {
		if v, ok := f.shows.value(tokensOf(f.Pointer), f.value); ok {
			return f.subject() + " cannot be " + v
		}
		return f.subject() + " does not take the value it has"
	}
	return f.subject() + " cannot be " + show(f.value)
}

// typed names the refused value by its type, for where the type is what is wrong.
func (f fault) typed() string {
	if !isScalar(f.value) {
		return show(f.value)
	}
	v, ok := f.shows.value(tokensOf(f.Pointer), f.value)
	switch f.value.(type) {
	case string:
		if ok {
			return "the text " + v
		}
		return "a text"
	case bool:
		if ok {
			return v
		}
		return "a truth value"
	}
	if ok {
		return "the number " + v
	}
	return "a number"
}

func isScalar(v any) bool {
	switch v.(type) {
	case []any, map[string]any:
		return false
	}
	return true
}

// length says that a text is too long. How long it is goes with the text.
func length(what, written string, shown bool, most any) string {
	if !shown {
		return fmt.Sprintf("%s has too many characters: at most %v are allowed", what, most)
	}
	return fmt.Sprintf("%s has %d characters, and at most %v are allowed", what, utf8.RuneCountInString(written), most)
}

// subject names the refused value, or the object with the unknown or missing key.
func (f fault) subject() string { return f.shows.subject(f.root, tokensOf(f.Pointer)) }

// subject names a place for the author, from the nearest thing with a name:
// "http.port" of trigger 1 of the entry "web". A name that is withheld is left out,
// as in trigger 1 of an entry.
func (s shows) subject(root any, place []string) string {
	var keys []string
	for i := len(place); ; i-- {
		here := place[:i]
		whole := ""
		if n, ok := namedAt(here); ok && (!n.isItem() || isItem(root, here)) {
			whole = s.named(n, here)
		} else if i == 0 {
			if len(keys) == 0 {
				return "the definition"
			}
		} else if isItem(root, here) {
			whole = "item " + ordinal(here[i-1]) + " of " + s.subject(root, here[:i-1])
		} else {
			if key, ok := s.key(here); ok {
				keys = append([]string{key}, keys...)
				continue
			}
			whole = "a value in " + s.subject(root, here[:i-1])
		}
		if len(keys) == 0 {
			return whole
		}
		words := quote(strings.Join(keys, "."))
		if whole != "" {
			words += " of " + whole
		}
		return words
	}
}

// nameless has, for the words before a name in the text of a named place, those that
// stand for both where the name is withheld.
var nameless = map[string]string{
	"the entry ":       "an entry",
	"the resource ":    "a resource",
	"the wagon ":       "a wagon",
	"the secret ":      "a secret",
	"the target ":      "a target",
	"the setting for ": "a setting",
}

func (s shows) named(n named, place []string) string {
	var pairs []string
	for i := range place {
		at := "{" + strconv.Itoa(i) + "}"
		key, ok := s.key(place[:i+1])
		if !ok {
			for words, instead := range nameless {
				pairs = append(pairs, words+at, instead)
			}
		}
		pairs = append(pairs, at, quote(key), "{#"+strconv.Itoa(i)+"}", ordinal(place[i]))
	}
	return strings.NewReplacer(pairs...).Replace(n.text)
}

// isItem says whether a place is that of an item of a list. Its last token does not say
// so: a map can stand where a list belongs, and have a key that looks like a number.
func isItem(root any, place []string) bool {
	if len(place) == 0 {
		return false
	}
	_, ok := valueAt(root, place[:len(place)-1]).([]any)
	return ok
}

// isItem says whether a named place is named by the number of an item.
func (n named) isItem() bool { return strings.Contains(n.text, "{#") }
