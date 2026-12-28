package composefile

import "strings"

// piece is a part of a text that begins with a $.
type piece struct {
	from, to int
	kind     pieceKind
}

type pieceKind int

const (
	variable pieceKind = iota // $N or ${...}
	escaped                   // $$
	broken                    // a $ that begins neither, a ${ with no end, or braces that begin with no name
)

// pieces returns the parts of a text that begin with a $, in their order. What is inside
// the braces of one belongs to it. A ${ with no end takes all that follows.
func pieces(s string) []piece {
	var out []piece
	for i := 0; i < len(s); {
		if s[i] != '$' {
			i++
			continue
		}
		p := piece{from: i, to: i + 1, kind: broken}
		switch rest := s[i+1:]; {
		case strings.HasPrefix(rest, "$"):
			p.to, p.kind = i+2, escaped
		case strings.HasPrefix(rest, "{"):
			p.to = len(s)
			if n := closing(rest); n >= 0 {
				p.to = i + 1 + n + 1
				if nameLength(rest[1:]) > 0 {
					p.kind = variable
				}
			}
		default:
			if n := nameLength(rest); n > 0 {
				p.to, p.kind = i+1+n, variable
			}
		}
		out = append(out, p)
		i = p.to
	}
	return out
}

// closing returns the offset of the brace that closes the one a text begins with, or -1.
func closing(s string) int {
	depth := 0
	for i := range len(s) {
		switch s[i] {
		case '{':
			depth++
		case '}':
			if depth--; depth == 0 {
				return i
			}
		}
	}
	return -1
}

// nameLength returns the length of the name of a variable that a text begins with.
func nameLength(s string) int {
	n := 0
	for n < len(s) && (s[n] == '_' || s[n] >= 'a' && s[n] <= 'z' || s[n] >= 'A' && s[n] <= 'Z' || n > 0 && s[n] >= '0' && s[n] <= '9') {
		n++
	}
	return n
}

// separators returns the offsets of the first and the last of a character in a text,
// those inside a variable left out, or -1 for both.
func separators(s string, c byte) (first, last int) {
	first, last = -1, -1
	in := pieces(s)
	for i := range len(s) {
		for len(in) > 0 && i >= in[0].to {
			in = in[1:]
		}
		if s[i] != c || len(in) > 0 && i >= in[0].from {
			continue
		}
		if first < 0 {
			first = i
		}
		last = i
	}
	return first, last
}

// holding is what a text that must become a number or a word holds.
type holding int

const (
	plainText   holding = iota // no $
	hasVariable                // a variable, so the bytes do not settle the value
	notReadable                // $$ or a $ that begins nothing, which no number or word has
)

func holds(s string) holding {
	h := plainText
	for _, p := range pieces(s) {
		if p.kind != variable {
			return notReadable
		}
		h = hasVariable
	}
	return h
}

// operators are the operators of a placeholder by what is written. A longer one stands
// before the one it ends with.
var operators = []struct {
	written  string
	operator Operator
}{
	{":-", DefaultIfEmpty}, {"-", DefaultIfUnset},
	{":?", RequiredNotEmpty}, {"?", RequiredSet},
	{":+", AlternativeFilled}, {"+", AlternativeSet},
}

// valueEntry returns the entry that has a text as its value, without a name.
func valueEntry(text string) Entry {
	e := Entry{Text: newText(text)}
	if !strings.Contains(text, "$") {
		return e
	}
	e.Form = Mixed
	in := pieces(text)
	if len(in) != 1 || in[0] != (piece{0, len(text), variable}) {
		return e
	}
	if text[1] != '{' {
		e.Form, e.Operator, e.Variable = Placeholder, Unbraced, newText(text[1:])
		return e
	}
	inside := text[2 : len(text)-1]
	n := nameLength(inside)
	name, rest := inside[:n], inside[n:]
	// Braces and variables inside make it more than one placeholder.
	if n == 0 || strings.ContainsAny(rest, "${}") {
		return e
	}
	if rest == "" {
		e.Form, e.Operator, e.Variable = Placeholder, Braced, newText(name)
		return e
	}
	for _, o := range operators {
		if argument, ok := strings.CutPrefix(rest, o.written); ok {
			e.Form, e.Operator, e.Variable, e.Argument = Placeholder, o.operator, newText(name), newText(argument)
			break
		}
	}
	return e
}

// itemEntry returns the entry that an item of a list is.
func itemEntry(item string) Entry {
	a := assign(item)
	switch {
	case !a.known:
		return Entry{Text: newText(item), Form: Mixed}
	case !a.assigned:
		return Entry{Name: a.name, Form: Bare}
	}
	e := valueEntry(a.value)
	e.Name = a.name
	return e
}

// assignment is an item NAME=value of a list.
type assignment struct {
	name, value string
	known       bool // the name holds no $
	assigned    bool // there is a value
	literal     bool // the value holds no $
}

func assign(item string) assignment {
	a := assignment{name: item}
	if at, _ := separators(item, '='); at >= 0 {
		a.name, a.value, a.assigned = item[:at], item[at+1:], true
	}
	a.known, a.literal = !strings.Contains(a.name, "$"), !strings.Contains(a.value, "$")
	return a
}
