package wire

import (
	"fmt"
	"strconv"
	"unicode/utf8"

	"github.com/paulxiep/caravan/conformance/wire/internal/jsontext"
)

// This file holds the rules of wire/wire-v2.md §3, "JSON text", for one whole
// message: valid UTF-8 and JSON, at most 256 arrays and objects open at once,
// each name once in its object, and no half of a surrogate pair. Both roles
// apply them to the bytes before encoding/json binds those to a value, since
// encoding/json keeps the last of two equal names and replaces broken text.

// textFault is one place where a message breaks the rules. It names the place,
// never the value found there.
type textFault struct {
	what     string
	at       int    // byte offset in the message
	argument string // the argument of a request it lies in, if any
}

func (f *textFault) Error() string {
	where := fmt.Sprintf("%s, at byte %d", f.what, f.at)
	if f.argument != "" {
		return fmt.Sprintf("argument %q: %s", f.argument, where)
	}
	return where
}

// messageFaults is the first fault of each class in a message. Whoever reads
// a request answers them at different steps.
type messageFaults struct {
	syntax   *textFault // not UTF-8, not JSON or too deep, anywhere; the others are then of no interest
	envelope *textFault // in a name of the outermost object
	inner    *textFault // in anything inside it
}

func (f messageFaults) first() error {
	for _, fault := range []*textFault{f.syntax, f.envelope, f.inner} {
		if fault != nil {
			return fault
		}
	}
	return nil
}

// checkMessage reads the whole message once, to its end or to its first
// syntax fault, without recursion and in time linear in its length.
func checkMessage(raw []byte) messageFaults {
	if !utf8.Valid(raw) {
		return messageFaults{syntax: &textFault{what: "invalid UTF-8", at: invalidUTF8At(raw)}}
	}
	var (
		faults   messageFaults
		names    nameSet
		inArgs   bool   // inside the envelope's "args"
		argument string // the current one
		text     = string(raw)
		sc       = jsontext.NewScanner(text, 0)
	)
	note := func(t jsontext.Token, what string) {
		if faults.inner == nil {
			faults.inner = &textFault{what: what, at: t.Start, argument: argument}
		}
	}
	for t, ok := sc.Next(); ok; t, ok = sc.Next() {
		switch t.Kind {
		case jsontext.ObjectOpen:
			names.open()
		case jsontext.ObjectClose:
			names.close()
		case jsontext.Name:
			name := sc.Text(t)
			repeated := names.add(name)
			what := ""
			switch {
			case t.Lone:
				what = "a name holds half of a surrogate pair"
				name = ""
			case repeated:
				what = "a name is given twice"
			}
			switch depth := sc.Depth(); {
			case depth == 1:
				inArgs, argument = name == "args", ""
				if what != "" && faults.envelope == nil {
					faults.envelope = &textFault{what: what, at: t.Start}
				}
				continue
			case depth == 2 && inArgs:
				argument = name
			}
			if what != "" {
				note(t, what)
			}
		case jsontext.String:
			if t.Lone {
				note(t, "a string holds half of a surrogate pair")
			}
		case jsontext.Number:
			if _, err := strconv.ParseFloat(text[t.Start:t.End], 64); err != nil {
				note(t, "a number is not a finite IEEE-754 float")
			}
		}
	}
	if f := sc.Fault(); f != nil {
		faults.syntax = &textFault{what: f.In("the JSON text"), at: f.At}
	}
	return faults
}

func invalidUTF8At(raw []byte) int {
	at := 0
	for at < len(raw) {
		r, size := utf8.DecodeRune(raw[at:])
		if r == utf8.RuneError && size <= 1 {
			break
		}
		at += size
	}
	return at
}

// nameSet holds the names of every open object. A small object's names are
// compared one by one, a large one's are kept in a map.
type nameSet struct {
	names   []string // of the small objects, outermost object first
	objects []openObject
}

type openObject struct {
	first int // where the object's names start in names
	large map[string]struct{}
}

const maxSmallObject = 16

func (s *nameSet) open() {
	s.objects = append(s.objects, openObject{first: len(s.names)})
}

func (s *nameSet) close() {
	last := len(s.objects) - 1
	s.names = s.names[:s.objects[last].first]
	s.objects = s.objects[:last]
}

// add adds a name to the innermost object; true if it is there already.
func (s *nameSet) add(name string) bool {
	o := &s.objects[len(s.objects)-1]
	if o.large != nil {
		size := len(o.large)
		o.large[name] = struct{}{}
		return len(o.large) == size
	}
	own := s.names[o.first:]
	for _, n := range own {
		if n == name {
			return true
		}
	}
	if len(own) < maxSmallObject {
		s.names = append(s.names, name)
		return false
	}
	o.large = make(map[string]struct{}, 4*maxSmallObject)
	for _, n := range own {
		o.large[n] = struct{}{}
	}
	o.large[name] = struct{}{}
	return false
}
