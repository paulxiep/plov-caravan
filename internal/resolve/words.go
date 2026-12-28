package resolve

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/paulxiep/caravan/definition"
	"github.com/paulxiep/caravan/internal/display"
)

// at is the JSON Pointer of the place these keys lead to.
func at(keys ...string) string {
	var b strings.Builder
	for _, key := range keys {
		b.WriteByte('/')
		b.WriteString(escape.Replace(key))
	}
	return b.String()
}

var escape = strings.NewReplacer("~", "~0", "/", "~1")

// item is the pointer of an item of the list at a pointer.
func item(list string, i int) string { return list + "/" + strconv.Itoa(i) }

// part is the key or the value at a place.
type part struct {
	pointer string
	onKey   bool
}

func key(pointer string) part   { return part{pointer, true} }
func value(pointer string) part { return part{pointer, false} }

// words makes the words of the findings of one call. All text of the definition
// that gets into them comes through here, and so through the decision on what may
// be shown.
type words struct {
	view display.View
	// plain says whether an edit of a part changes that part alone. When nil, each
	// does.
	plain func(pointer string, onKey bool) bool
	// tree is the definition as edits see it. It is made when it is first asked for.
	tree func() any
	// positions is empty, and file too, where the definition has no text that
	// still holds.
	positions definition.Positions
	file      string
}

func (w words) position(p part) definition.Position {
	find := w.positions.At
	if p.onKey {
		find = w.positions.KeyAt
	}
	where, _ := find(p.pointer)
	return where
}

// noun is how a kind is written about.
type noun struct{ section, a, one, many string }

var nouns = map[Kind]noun{
	OfEntry:    {"entries", "an entry", "entry", "entries"},
	OfWagon:    {"seams", "a wagon", "wagon", "wagons"},
	OfResource: {"resources", "a resource", "resource", "resources"},
	OfSecret:   {"secrets", "a secret", "secret", "secrets"},
	OfTarget:   {"targets", "a target", "target", "targets"},
}

// the names a thing the definition has: the entry "api", or an entry where its id
// is withheld.
func (w words) the(kind Kind, id string) string {
	n := nouns[kind]
	if t := w.view.Key(at(n.section, id)); t.Shown() {
		return "the " + n.one + " " + quote(t.String())
	}
	return n.a
}

// trigger names the trigger at an index: trigger 2 of the entry "api".
func (w words) trigger(entry string, i int) string {
	return fmt.Sprintf("trigger %d of %s", i+1, w.the(OfEntry, entry))
}

// name is the text of a scalar, or "a name" where it is withheld.
func (w words) name(pointer, text string) string { return w.valueOr(pointer, text, "a name") }

func (w words) valueOr(pointer, text, instead string) string {
	if t := w.view.Value(pointer, text); t.Shown() {
		return quote(t.String())
	}
	return instead
}

// keyOr is the key at a pointer.
func (w words) keyOr(pointer, instead string) string {
	if t := w.view.Key(pointer); t.Shown() {
		return quote(t.String())
	}
	return instead
}

// maxListed is how many names a hint lists for the author to choose from.
const maxListed = 10

// among lists the ids that can stand somewhere, to follow what they are the ids
// of: ': "api" or "web"'. It is empty when there are too many to be of use, and
// when one of them is withheld, since the list would then be wrong.
func (w words) among(kind Kind, ids []string) string {
	if kind == "" || len(ids) == 0 || len(ids) > maxListed {
		return ""
	}
	var shown []string
	for _, id := range ids {
		t := w.view.Key(at(nouns[kind].section, id))
		if !t.Shown() {
			return ""
		}
		shown = append(shown, t.String())
	}
	return ": " + list(shown, "or")
}

// several names some things of a kind: those shown, and how many more there are.
func several(kind Kind, shown []string, total int) string {
	n := nouns[kind]
	switch {
	case total == 1 && len(shown) == 1:
		return "the " + n.one + " " + quote(shown[0])
	case total == 1:
		return n.a
	case len(shown) == 0:
		return fmt.Sprintf("%d %s", total, n.many)
	case len(shown) == total:
		return "the " + n.many + " " + list(shown, "and")
	}
	quoted := make([]string, len(shown))
	for i, s := range shown {
		quoted[i] = quote(s)
	}
	return fmt.Sprintf("the %s %s and %d more", n.many, strings.Join(quoted, ", "), total-len(shown))
}

// longest is how many characters of a text a message repeats.
const longest = 80

// quote writes a text in quotes, with what does not print escaped, and cuts a
// long one.
func quote(s string) string {
	if utf8.RuneCountInString(s) <= longest {
		return strconv.Quote(s)
	}
	return strconv.Quote(string([]rune(s)[:longest])) + "..."
}

// list writes texts in quotes, as "a", "b" or "c".
func list[T ~string](items []T, conjunction string) string {
	quoted := make([]string, len(items))
	for i, s := range items {
		quoted[i] = quote(string(s))
	}
	return join(quoted, conjunction)
}

func join(items []string, conjunction string) string {
	if len(items) < 2 {
		return strings.Join(items, "")
	}
	last := len(items) - 1
	return strings.Join(items[:last], ", ") + " " + conjunction + " " + items[last]
}

// idOr names the key at a pointer as an id.
func (w words) idOr(pointer, instead string) string {
	if t := w.view.Key(pointer); t.Shown() {
		return "the id " + quote(t.String())
	}
	return instead
}
