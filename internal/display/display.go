// Package display decides what a diagnostic may show of the text an author
// wrote: a key, a value, and the keys in a pointer.
//
// Fixed words are always shown: the keys the format names, the values a place
// takes, a pattern, an example. Written text is shown only where the place is
// one whose text may be shown and the text is that place's own. The decision
// is made here, once for each finding and before any wording, so that a
// message, a hint and a pointer are all built from its answer and cannot reach
// the text otherwise.
//
// Under secrets the one written text that is shown is a secret's own id. Someone
// can put a password anywhere there, and a diagnostic ends up in logs. For the
// same reason a value under a key the format does not know is not shown.
//
// Text that is written once and read in several places is not the own text of any
// of them: what may be shown at one place could have been written for another.
package display

import "strings"

// Evidence says, for the part an exact JSON Pointer names, whether the text
// written there is that part's own: with onKey the key, and without it the
// scalar. It is what a reader found in a text.
//
// The number of an item of a list is no text, so for the key of an item the answer
// is yes. A map can stand where a list belongs, with a key such as 4711 that looks
// like such a number, and for that the answer is the one for any key. Only who has the
// value can tell the two apart, so nothing here takes a token for the number of an item.
type Evidence func(pointer string, onKey bool) bool

// View is the decision for the findings of one call. The zero View is that of a
// text of which nothing is known, and shows fixed words only.
type View struct {
	mode mode
	own  Evidence
}

type mode int

const (
	written mode = iota // a text, or a loaded value whose evidence still holds
	built               // a value built in Go and never loaded
	changed             // a loaded value changed since: the evidence no longer covers it
)

// Written is the view of a text being read, and of a loaded value that is as it
// was loaded. A written text is shown where its place may show it and the
// evidence says the text is the place's own. Without evidence none is.
func Written(own Evidence) View { return View{mode: written, own: own} }

// Built is the view of a value built in Go and never loaded. It has no shared
// text, and the place alone decides.
func Built() View { return View{mode: built} }

// Changed is the view of a loaded value that was changed afterwards. Nothing
// written is shown, and a pointer keeps no written key.
func Changed() View { return View{mode: changed} }

// Text is a written text that a finding may show, or the fact that it may not.
type Text struct {
	text  string
	shown bool
}

// Shown says whether the text may be shown.
func (t Text) Shown() bool { return t.shown }

// String returns the text, and "" when it is withheld.
func (t Text) String() string {
	if !t.shown {
		return ""
	}
	return t.text
}

// Key returns the key written at an exact pointer, its last token, or says
// that it is withheld. A key the format names is always shown. The empty pointer
// has no key.
func (v View) Key(pointer string) Text {
	shown, last := false, ""
	for s := range steps(pointer) {
		last = s.token
		shown = v.showsKey(pointer[:s.end], s)
	}
	return v.text(last, shown)
}

// Value returns the scalar written at an exact pointer, in the spelling the
// caller gives, or says that it is withheld.
func (v View) Value(pointer, text string) Text {
	at := root
	for s := range steps(pointer) {
		at = s.place
	}
	return v.text(text, at != nil && at.class == open && v.owns(pointer, false))
}

// Pointer returns the public pointer of an exact one: its longest prefix in
// which every key may be shown.
func (v View) Pointer(pointer string) string {
	end := 0
	for s := range steps(pointer) {
		if !v.showsKey(pointer[:s.end], s) {
			break
		}
		end = s.end
	}
	return pointer[:end]
}

func (v View) text(text string, shown bool) Text {
	if !shown {
		return Text{}
	}
	return Text{text: text, shown: true}
}

// showsKey decides on the key of one step, which a prefix of a pointer ends with.
func (v View) showsKey(prefix string, s step) bool {
	return s.fixed || (s.class == open || s.class == nameOnly) && v.owns(prefix, true)
}

func (v View) owns(pointer string, onKey bool) bool {
	switch v.mode {
	case built:
		return true
	case written:
		return v.own != nil && v.own(pointer, onKey)
	}
	return false
}

// step is one token of a pointer, and what the format says of it.
type step struct {
	token string // unescaped
	end   int    // where the token ends in the pointer
	place *place // what stands there, or nil where the format does not know it
	fixed bool   // the token is a key the format names
	// class decides on a token that is not fixed, together with the evidence. Where a list
	// belongs a token of digits can be the number of an item, or a key of a map that
	// stands there by mistake, and nothing in a pointer tells the two apart. So it is
	// never fixed. For a key the format does not know
	// it is that of the nearest place above it, of which a secret shows its own name
	// and nothing else.
	class class
}

// steps follows a pointer through the format.
func steps(pointer string) func(yield func(step) bool) {
	return func(yield func(step) bool) {
		at, above := root, root.class
		for rest, end := pointer, 0; rest != "" && rest[0] == '/'; {
			var token string
			before := len(rest)
			token, rest = first(rest)
			end += before - len(rest)
			s := step{token: unescape.Replace(token), end: end}
			if s.place, s.fixed = at.next(s.token); s.place != nil {
				s.class, above = s.place.class, s.place.class
			} else {
				if above == nameOnly {
					above = closed
				}
				s.class = above
			}
			at = s.place
			if !yield(s) {
				return
			}
		}
	}
}

// next returns the place a token leads to, or nil, and whether the token is a key the
// format names there.
func (p *place) next(token string) (at *place, fixed bool) {
	switch {
	case p == nil:
		return nil, false
	case p.named[token] != nil:
		return p.named[token], true
	case p.item != nil && isIndex(token):
		return p.item, false
	}
	return p.name, false
}

// isIndex says whether a token is written as the number of an item is. It can be a key
// all the same.
func isIndex(token string) bool {
	return token != "" && strings.Trim(token, "0123456789") == "" && (token == "0" || token[0] != '0')
}

// first cuts the first token, without the "/" before it, off a pointer.
func first(pointer string) (token, rest string) {
	pointer = pointer[1:]
	if i := strings.IndexByte(pointer, '/'); i >= 0 {
		return pointer[:i], pointer[i:]
	}
	return pointer, ""
}

var unescape = strings.NewReplacer("~1", "/", "~0", "~")
