package description

import (
	"strconv"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/paulxiep/caravan/conformance/wire/internal/jsontext"
)

// This file is step 1: the bytes as a JSON text. The scanner keeps what a
// general JSON decoder erases (each token's bytes and position, duplicate
// keys, lone surrogates) so that later steps can compare the file with its
// accepted form.

type kind uint8

const (
	kObject kind = iota + 1
	kArray
	kString
	kNumber
	kTrue
	kFalse
	kNull
)

// token is one lexical token: a punctuation byte, a string, a number or a
// literal. Between two consecutive tokens there is only JSON whitespace.
type token struct{ start, end int }

type node struct {
	kind  kind
	start int // byte offset of the value's first byte
	first int // index of the value's first token
	last  int // index of the value's last token

	members []*member // object
	elems   []*node   // array
	commas  []int     // token index of the comma after member or element i

	str  string  // string: the decoded value
	lone bool    // string: holds half of a surrogate pair
	raw  string  // string or number: the token's bytes
	num  float64 // number: the IEEE-754 double the token denotes
}

type member struct {
	key   *node // a string node
	colon int   // token index of the colon
	value *node
}

func (n *node) get(key string) *node {
	for _, m := range n.members {
		if m.key.str == key {
			return m.value
		}
	}
	return nil
}

func (n *node) getMember(key string) *member {
	for _, m := range n.members {
		if m.key.str == key {
			return m
		}
	}
	return nil
}

// maxDepth is how deep arrays and objects nest, the top-level object being
// depth 1. A container that would open at depth maxDepth+1 is refused.
const maxDepth = jsontext.MaxDepth

// parse reads one JSON value from data[start:] followed only by whitespace.
func parse(data []byte, start int) (*node, []token, *Diagnostic) {
	var (
		sc   = jsontext.NewScanner(string(data), start)
		toks []token
		root *node
		open []*node // the arrays and objects around the token, outermost first
	)
	for t, ok := sc.Next(); ok; t, ok = sc.Next() {
		at := len(toks)
		toks = append(toks, token{t.Start, t.End})
		var in *node
		if len(open) > 0 {
			in = open[len(open)-1]
		}
		n := &node{start: t.Start, first: at, last: at}
		switch t.Kind {
		case jsontext.Name:
			in.members = append(in.members, &member{key: n.text(sc, t, data)})
			continue
		case jsontext.Colon:
			in.members[len(in.members)-1].colon = at
			continue
		case jsontext.Comma:
			in.commas = append(in.commas, at)
			continue
		case jsontext.ObjectClose, jsontext.ArrayClose:
			in.last = at
			open = open[:len(open)-1]
			continue
		case jsontext.ObjectOpen:
			n.kind = kObject
			open = append(open, n)
		case jsontext.ArrayOpen:
			n.kind = kArray
			open = append(open, n)
		case jsontext.String:
			n.text(sc, t, data)
		case jsontext.Number:
			n.kind, n.raw = kNumber, string(data[t.Start:t.End])
			f, err := strconv.ParseFloat(n.raw, 64)
			if err != nil {
				return nil, nil, syntaxDiag(data, t.Start, "a number outside the range of an IEEE-754 double")
			}
			n.num = f
		case jsontext.True:
			n.kind = kTrue
		case jsontext.False:
			n.kind = kFalse
		case jsontext.Null:
			n.kind = kNull
		}
		switch {
		case in == nil:
			root = n
		case in.kind == kObject:
			in.members[len(in.members)-1].value = n
		default:
			in.elems = append(in.elems, n)
		}
	}
	if f := sc.Fault(); f != nil {
		return nil, nil, syntaxDiag(data, f.At, f.In("the file"))
	}
	return root, toks, nil
}

// text makes n the string node of token t.
func (n *node) text(sc *jsontext.Scanner, t jsontext.Token, data []byte) *node {
	n.kind, n.str, n.lone, n.raw = kString, sc.Text(t), t.Lone, string(data[t.Start:t.End])
	return n
}

func syntaxDiag(data []byte, at int, what string) *Diagnostic {
	return newDiag(data, at, RuleJSONSyntax, "JSON",
		"the file is not one JSON value: "+what+"; correct the JSON syntax")
}

// readText runs step 1 on data: UTF-8, byte-order mark, one JSON value, no
// duplicate key, no lone surrogate, no two equal entries in a sorted list.
// With allowBOM, a leading byte-order mark is skipped instead of refused.
func readText(data []byte, allowBOM bool) (*node, []token, *Diagnostic) {
	if !utf8.Valid(data) {
		i := 0
		for i < len(data) {
			r, size := utf8.DecodeRune(data[i:])
			if r == utf8.RuneError && size <= 1 {
				break
			}
			i += size
		}
		return nil, nil, newDiag(data, i, RuleUTF8, "UTF-8",
			"the file is not valid UTF-8; save it as UTF-8")
	}
	start := 0
	if len(data) >= 3 && data[0] == 0xEF && data[1] == 0xBB && data[2] == 0xBF {
		if !allowBOM {
			return nil, nil, newDiag(data, 0, RuleBOM, "{",
				"the file starts with a byte-order mark; remove it (the format command does)")
		}
		start = 3
	}
	root, toks, diag := parse(data, start)
	if diag != nil {
		return nil, nil, diag
	}
	if diag := checkText(data, root, roleRoot); diag != nil {
		return nil, nil, diag
	}
	return root, toks, nil
}

// checkText walks the value in file order for duplicate keys, lone
// surrogates and equal entries in a sorted list.
func checkText(data []byte, n *node, r role) *Diagnostic {
	switch n.kind {
	case kString:
		if n.lone {
			return loneDiag(data, n)
		}
	case kObject:
		seen := make(map[string]bool, len(n.members))
		for _, m := range n.members {
			if m.key.lone {
				return loneDiag(data, m.key)
			}
			if seen[m.key.str] {
				return newDiag(data, m.key.start, RuleDuplicateKey, "no second "+canonString(m.key.str),
					"the object has a second member "+canonString(m.key.str)+"; keep one of them")
			}
			seen[m.key.str] = true
			if d := checkText(data, m.value, r.member(m.key.str)); d != nil {
				return d
			}
		}
	case kArray:
		sorted := r.sortedStrings()
		seen := map[string]bool{}
		for _, e := range n.elems {
			if d := checkText(data, e, r.elem()); d != nil {
				return d
			}
			if sorted && e.kind == kString {
				if seen[e.str] {
					return newDiag(data, e.start, RuleDuplicateEntry, "no second "+canonString(e.str),
						"the sorted list holds "+canonString(e.str)+" twice; keep one")
				}
				seen[e.str] = true
			}
		}
	}
	return nil
}

func loneDiag(data []byte, n *node) *Diagnostic {
	return newDiag(data, n.start, RuleLoneSurrogate, "no lone surrogate",
		"the string holds half of a surrogate pair; write the whole character or remove the escape")
}

// lessUTF16 orders two strings by their UTF-16 code units, the order RFC 8785
// gives object keys, with no normalization.
func lessUTF16(a, b string) bool {
	return compareUTF16(a, b) < 0
}

func compareUTF16(a, b string) int {
	for a != "" && b != "" {
		ra, na := utf8.DecodeRuneInString(a)
		rb, nb := utf8.DecodeRuneInString(b)
		if ra != rb {
			ua, ub := units(ra), units(rb)
			for i := 0; i < len(ua) && i < len(ub); i++ {
				if ua[i] != ub[i] {
					if ua[i] < ub[i] {
						return -1
					}
					return 1
				}
			}
			// Distinct runes never share every unit; unreachable.
			return len(ua) - len(ub)
		}
		a, b = a[na:], b[nb:]
	}
	switch {
	case a == "" && b == "":
		return 0
	case a == "":
		return -1
	default:
		return 1
	}
}

func units(r rune) []uint16 {
	if r >= 0x10000 {
		h, l := utf16.EncodeRune(r)
		return []uint16{uint16(h), uint16(l)}
	}
	return []uint16{uint16(r)}
}
