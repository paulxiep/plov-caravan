package description

import (
	"math"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// This file is step 1: the bytes as a JSON text. A small parser keeps what
// a general JSON decoder erases (each token's bytes and position, duplicate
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
const maxDepth = 256

type parser struct {
	data  []byte
	pos   int
	toks  []token
	err   *Diagnostic
	depth int // arrays and objects open around p.pos
}

// open enters an array or object at p.pos, refusing one that would nest
// deeper than maxDepth.
func (p *parser) open(read func() *node) *node {
	if p.depth == maxDepth {
		p.fail(p.pos, "arrays and objects nested deeper than 256")
		return nil
	}
	p.depth++
	n := read()
	p.depth--
	return n
}

// parse reads one JSON value from data[start:] followed only by whitespace.
func parse(data []byte, start int) (*node, []token, *Diagnostic) {
	p := &parser{data: data, pos: start}
	p.skipSpace()
	root := p.value()
	if p.err != nil {
		return nil, nil, p.err
	}
	p.skipSpace()
	if p.pos != len(data) {
		return nil, nil, p.fail(p.pos, "content after the JSON value")
	}
	return root, p.toks, nil
}

func (p *parser) fail(at int, what string) *Diagnostic {
	if p.err == nil {
		p.err = newDiag(p.data, at, RuleJSONSyntax, "JSON",
			"the file is not one JSON value: "+what+"; correct the JSON syntax")
	}
	return p.err
}

func (p *parser) skipSpace() {
	for p.pos < len(p.data) {
		switch p.data[p.pos] {
		case ' ', '\t', '\n', '\r':
			p.pos++
		default:
			return
		}
	}
}

func (p *parser) emit(start, end int) int {
	p.toks = append(p.toks, token{start, end})
	return len(p.toks) - 1
}

func (p *parser) value() *node {
	if p.pos >= len(p.data) {
		p.fail(p.pos, "the file ends where a value belongs")
		return nil
	}
	switch c := p.data[p.pos]; {
	case c == '{':
		return p.open(p.object)
	case c == '[':
		return p.open(p.array)
	case c == '"':
		return p.string()
	case c == '-' || (c >= '0' && c <= '9'):
		return p.number()
	default:
		for _, lit := range [...]struct {
			text string
			k    kind
		}{{"true", kTrue}, {"false", kFalse}, {"null", kNull}} {
			if strings.HasPrefix(string(p.data[p.pos:min(len(p.data), p.pos+len(lit.text))]), lit.text) {
				t := p.emit(p.pos, p.pos+len(lit.text))
				n := &node{kind: lit.k, start: p.pos, first: t, last: t}
				p.pos += len(lit.text)
				return n
			}
		}
		p.fail(p.pos, "an unexpected character where a value belongs")
		return nil
	}
}

func (p *parser) object() *node {
	n := &node{kind: kObject, start: p.pos}
	n.first = p.emit(p.pos, p.pos+1)
	p.pos++
	p.skipSpace()
	if p.pos < len(p.data) && p.data[p.pos] == '}' {
		n.last = p.emit(p.pos, p.pos+1)
		p.pos++
		return n
	}
	for {
		if p.pos >= len(p.data) || p.data[p.pos] != '"' {
			p.fail(p.pos, "a key (a string) expected")
			return nil
		}
		key := p.string()
		if p.err != nil {
			return nil
		}
		p.skipSpace()
		if p.pos >= len(p.data) || p.data[p.pos] != ':' {
			p.fail(p.pos, "a colon expected after the key")
			return nil
		}
		colon := p.emit(p.pos, p.pos+1)
		p.pos++
		p.skipSpace()
		v := p.value()
		if p.err != nil {
			return nil
		}
		n.members = append(n.members, &member{key: key, colon: colon, value: v})
		p.skipSpace()
		if p.pos >= len(p.data) {
			p.fail(p.pos, "the file ends inside an object")
			return nil
		}
		switch p.data[p.pos] {
		case ',':
			n.commas = append(n.commas, p.emit(p.pos, p.pos+1))
			p.pos++
			p.skipSpace()
		case '}':
			n.last = p.emit(p.pos, p.pos+1)
			p.pos++
			return n
		default:
			p.fail(p.pos, "a comma or '}' expected")
			return nil
		}
	}
}

func (p *parser) array() *node {
	n := &node{kind: kArray, start: p.pos}
	n.first = p.emit(p.pos, p.pos+1)
	p.pos++
	p.skipSpace()
	if p.pos < len(p.data) && p.data[p.pos] == ']' {
		n.last = p.emit(p.pos, p.pos+1)
		p.pos++
		return n
	}
	for {
		v := p.value()
		if p.err != nil {
			return nil
		}
		n.elems = append(n.elems, v)
		p.skipSpace()
		if p.pos >= len(p.data) {
			p.fail(p.pos, "the file ends inside a list")
			return nil
		}
		switch p.data[p.pos] {
		case ',':
			n.commas = append(n.commas, p.emit(p.pos, p.pos+1))
			p.pos++
			p.skipSpace()
		case ']':
			n.last = p.emit(p.pos, p.pos+1)
			p.pos++
			return n
		default:
			p.fail(p.pos, "a comma or ']' expected")
			return nil
		}
	}
}

func hexVal(b byte) (rune, bool) {
	switch {
	case b >= '0' && b <= '9':
		return rune(b - '0'), true
	case b >= 'a' && b <= 'f':
		return rune(b-'a') + 10, true
	case b >= 'A' && b <= 'F':
		return rune(b-'A') + 10, true
	}
	return 0, false
}

// hex4 reads four hexadecimal digits at data[at:].
func (p *parser) hex4(at int) (rune, bool) {
	if at+4 > len(p.data) {
		return 0, false
	}
	var r rune
	for i := 0; i < 4; i++ {
		v, ok := hexVal(p.data[at+i])
		if !ok {
			return 0, false
		}
		r = r<<4 | v
	}
	return r, true
}

func (p *parser) string() *node {
	start := p.pos
	p.pos++
	var b strings.Builder
	lone := false
	for {
		if p.pos >= len(p.data) {
			p.fail(p.pos, "the file ends inside a string")
			return nil
		}
		c := p.data[p.pos]
		switch {
		case c == '"':
			p.pos++
			t := p.emit(start, p.pos)
			return &node{kind: kString, start: start, first: t, last: t,
				str: b.String(), lone: lone, raw: string(p.data[start:p.pos])}
		case c < 0x20:
			p.fail(p.pos, "a control character written raw in a string")
			return nil
		case c == '\\':
			if p.pos+1 >= len(p.data) {
				p.fail(p.pos, "the file ends inside an escape")
				return nil
			}
			e := p.data[p.pos+1]
			switch e {
			case '"', '\\', '/':
				b.WriteByte(e)
				p.pos += 2
			case 'b':
				b.WriteByte('\b')
				p.pos += 2
			case 'f':
				b.WriteByte('\f')
				p.pos += 2
			case 'n':
				b.WriteByte('\n')
				p.pos += 2
			case 'r':
				b.WriteByte('\r')
				p.pos += 2
			case 't':
				b.WriteByte('\t')
				p.pos += 2
			case 'u':
				r, ok := p.hex4(p.pos + 2)
				if !ok {
					p.fail(p.pos, "a \\u escape without four hexadecimal digits")
					return nil
				}
				p.pos += 6
				switch {
				case utf16.IsSurrogate(r) && r < 0xDC00:
					// A high surrogate: a low one must follow as an escape.
					if p.pos+1 < len(p.data) && p.data[p.pos] == '\\' && p.data[p.pos+1] == 'u' {
						if r2, ok := p.hex4(p.pos + 2); ok && r2 >= 0xDC00 && r2 <= 0xDFFF {
							b.WriteRune(utf16.DecodeRune(r, r2))
							p.pos += 6
							continue
						}
					}
					lone = true
					b.WriteRune(utf8.RuneError)
				case utf16.IsSurrogate(r):
					lone = true
					b.WriteRune(utf8.RuneError)
				default:
					b.WriteRune(r)
				}
			default:
				p.fail(p.pos, "an unknown escape")
				return nil
			}
		default:
			b.WriteByte(c)
			p.pos++
		}
	}
}

func (p *parser) number() *node {
	start := p.pos
	d := p.data
	i := p.pos
	if i < len(d) && d[i] == '-' {
		i++
	}
	switch {
	case i < len(d) && d[i] == '0':
		i++
	case i < len(d) && d[i] >= '1' && d[i] <= '9':
		for i < len(d) && d[i] >= '0' && d[i] <= '9' {
			i++
		}
	default:
		p.fail(i, "a digit expected in a number")
		return nil
	}
	if i < len(d) && d[i] == '.' {
		i++
		if i >= len(d) || d[i] < '0' || d[i] > '9' {
			p.fail(i, "a digit expected after the decimal point")
			return nil
		}
		for i < len(d) && d[i] >= '0' && d[i] <= '9' {
			i++
		}
	}
	if i < len(d) && (d[i] == 'e' || d[i] == 'E') {
		i++
		if i < len(d) && (d[i] == '+' || d[i] == '-') {
			i++
		}
		if i >= len(d) || d[i] < '0' || d[i] > '9' {
			p.fail(i, "a digit expected in the exponent")
			return nil
		}
		for i < len(d) && d[i] >= '0' && d[i] <= '9' {
			i++
		}
	}
	raw := string(d[start:i])
	f, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsInf(f, 0) {
		p.fail(start, "a number outside the range of an IEEE-754 double")
		return nil
	}
	p.pos = i
	t := p.emit(start, i)
	return &node{kind: kNumber, start: start, first: t, last: t, raw: raw, num: f}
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
