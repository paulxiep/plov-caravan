package description

import (
	"bytes"
	"sort"
	"strconv"
	"strings"
)

// This file is the accepted byte form: canonical strings and numbers (RFC
// 8785's, which are ECMAScript's), the canonical value (keys and sorted lists
// in UTF-16 order, the pairs in order, empty members and a void result left
// out), its rendering, and step 2, which compares a file with that rendering.

// canonString writes s as RFC 8785 §3.2.2.2 (ECMAScript's JSON.stringify)
// writes a string, quotes included.
func canonString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\b':
			b.WriteString(`\b`)
		case '\t':
			b.WriteString(`\t`)
		case '\n':
			b.WriteString(`\n`)
		case '\f':
			b.WriteString(`\f`)
		case '\r':
			b.WriteString(`\r`)
		default:
			if r < 0x20 {
				const hex = "0123456789abcdef"
				b.WriteString(`\u00`)
				b.WriteByte(hex[r>>4])
				b.WriteByte(hex[r&0xF])
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

// canonNumber writes a finite double as RFC 8785 §3.2.2.3 does, which is
// ECMAScript's Number::toString.
func canonNumber(f float64) string {
	if f == 0 {
		return "0"
	}
	sign := ""
	if f < 0 {
		sign = "-"
		f = -f
	}
	// The shortest digits that read back as f, and the decimal exponent.
	e := strconv.FormatFloat(f, 'e', -1, 64) // d.ddde±XX
	mant, expText, _ := strings.Cut(e, "e")
	digits := strings.Replace(mant, ".", "", 1)
	exp, _ := strconv.Atoi(expText)
	k := len(digits)
	n := exp + 1 // f = 0.digits × 10^n
	var out string
	switch {
	case k <= n && n <= 21:
		out = digits + strings.Repeat("0", n-k)
	case 0 < n && n <= 21:
		out = digits[:n] + "." + digits[n:]
	case -6 < n && n <= 0:
		out = "0." + strings.Repeat("0", -n) + digits
	default:
		es := "+"
		if n-1 < 0 {
			es = "-"
		}
		x := n - 1
		if x < 0 {
			x = -x
		}
		if k == 1 {
			out = digits + "e" + es + strconv.Itoa(x)
		} else {
			out = digits[:1] + "." + digits[1:] + "e" + es + strconv.Itoa(x)
		}
	}
	return sign + out
}

// tokenText is a value's first token as the accepted form writes it.
func tokenText(n *node) string {
	switch n.kind {
	case kObject:
		return "{"
	case kArray:
		return "["
	case kString:
		return canonString(n.str)
	case kNumber:
		return canonNumber(n.num)
	case kTrue:
		return "true"
	case kFalse:
		return "false"
	}
	return "null"
}

// canonical returns the value the accepted form writes for n: keys sorted,
// sorted lists sorted, the pairs in order, empty members and a void result
// left out. Nodes keep their positions in the original file.
func canonical(n *node, r role) *node {
	switch n.kind {
	case kObject:
		c := *n
		c.members = keptMembers(n, r)
		for i, m := range c.members {
			cm := *m
			cm.value = canonical(m.value, r.member(m.key.str))
			c.members[i] = &cm
		}
		sort.SliceStable(c.members, func(i, j int) bool {
			return lessUTF16(c.members[i].key.str, c.members[j].key.str)
		})
		return &c
	case kArray:
		c := *n
		c.elems = make([]*node, len(n.elems))
		for i, e := range n.elems {
			c.elems[i] = canonical(e, r.elem())
		}
		if r.pairSwapped(n) {
			c.elems[0], c.elems[1] = c.elems[1], c.elems[0]
		}
		if keys, ok := sortKeys(c.elems, r); ok {
			idx := make([]int, len(keys))
			for i := range idx {
				idx[i] = i
			}
			sort.SliceStable(idx, func(i, j int) bool { return lessUTF16(keys[idx[i]], keys[idx[j]]) })
			sorted := make([]*node, len(idx))
			for i, j := range idx {
				sorted[i] = c.elems[j]
			}
			c.elems = sorted
		}
		return &c
	}
	return n
}

func keptMembers(n *node, r role) []*member {
	kept := make([]*member, 0, len(n.members))
	for _, m := range n.members {
		if r.omittedWhenEmpty(m.key.str, m.value) || r.voidResult(m.key.str, m.value) {
			continue
		}
		kept = append(kept, m)
	}
	return kept
}

// sortKeys returns the string each element of a sorted list is ordered by:
// a method's name, or the entry itself. A list holding an entry with no such
// string is left as it is; the structure check refuses it.
func sortKeys(elems []*node, r role) ([]string, bool) {
	switch {
	case r == roleMethods:
		keys := make([]string, len(elems))
		for i, e := range elems {
			if e.kind != kObject {
				return nil, false
			}
			name := e.get("name")
			if name == nil || name.kind != kString {
				return nil, false
			}
			keys[i] = name.str
		}
		return keys, true
	case r.sortedStrings():
		keys := make([]string, len(elems))
		for i, e := range elems {
			if e.kind != kString {
				return nil, false
			}
			keys[i] = e.str
		}
		return keys, true
	}
	return nil, false
}

// render writes the accepted bytes of a canonical value, with the final LF.
func render(n *node) []byte {
	var b bytes.Buffer
	renderValue(&b, n, 0)
	b.WriteByte('\n')
	return b.Bytes()
}

func indent(depth int) string { return strings.Repeat("  ", depth) }

func renderValue(b *bytes.Buffer, n *node, depth int) {
	switch n.kind {
	case kObject:
		if len(n.members) == 0 {
			b.WriteString("{}")
			return
		}
		b.WriteString("{\n")
		for i, m := range n.members {
			b.WriteString(indent(depth + 1))
			b.WriteString(canonString(m.key.str))
			b.WriteString(": ")
			renderValue(b, m.value, depth+1)
			if i < len(n.members)-1 {
				b.WriteByte(',')
			}
			b.WriteByte('\n')
		}
		b.WriteString(indent(depth))
		b.WriteByte('}')
	case kArray:
		if len(n.elems) == 0 {
			b.WriteString("[]")
			return
		}
		b.WriteString("[\n")
		for i, e := range n.elems {
			b.WriteString(indent(depth + 1))
			renderValue(b, e, depth+1)
			if i < len(n.elems)-1 {
				b.WriteByte(',')
			}
			b.WriteByte('\n')
		}
		b.WriteString(indent(depth))
		b.WriteByte(']')
	default:
		b.WriteString(tokenText(n))
	}
}

// formWalker is step 2: it walks the file's value in file order beside the
// accepted form and reports the first place they differ.
type formWalker struct {
	data []byte
	toks []token
}

// checkForm compares the file with the accepted form of its value.
func checkForm(data []byte, toks []token, root *node) *Diagnostic {
	w := &formWalker{data: data, toks: toks}
	// The file starts with its value: nothing, not even whitespace, before it.
	if toks[root.first].start != 0 {
		want := tokenText(root)
		return newDiag(data, 0, RuleLayout, want,
			"the file starts with "+strconv.Quote(want)+"; remove what comes before it (the format command rewrites the file)")
	}
	if d := w.value(root, roleRoot, 0); d != nil {
		return d
	}
	return w.end(root)
}

// gap checks the whitespace between token t and the next one against want.
// next is the next token as the accepted form writes it.
func (w *formWalker) gap(t int, want, next string) *Diagnostic {
	start, end := w.toks[t].end, w.toks[t+1].start
	return w.space(start, end, want, next)
}

func (w *formWalker) space(start, end int, want, next string) *Diagnostic {
	got := string(w.data[start:end])
	if got == want {
		return nil
	}
	i := 0
	for i < len(got) && i < len(want) && got[i] == want[i] {
		i++
	}
	if i < len(got) && got[i] == '\r' {
		return newDiag(w.data, start+i, RuleLineEnding, "\n",
			"lines end in LF only; remove the CR (the format command rewrites the file)")
	}
	if strings.HasPrefix(want, "\n") && strings.HasPrefix(got, "\n") && i >= 1 &&
		!strings.ContainsAny(got[1:], "\r\n") {
		return newDiag(w.data, start+1, RuleIndentation, want[1:],
			"indent each level by two spaces; this line takes "+strconv.Itoa(len(want)-1)+
				" (the format command rewrites the file)")
	}
	exp := want[min(i, len(want)):] + next
	return newDiag(w.data, start+i, RuleLayout, exp,
		"the whitespace here departs from the accepted layout; write "+strconv.Quote(exp)+
			" (the format command rewrites the file)")
}

// end checks what follows the top-level value: exactly one LF.
func (w *formWalker) end(root *node) *Diagnostic {
	start := w.toks[root.last].end
	got := string(w.data[start:])
	switch {
	case got == "\n":
		return nil
	case strings.HasPrefix(got, "\r"), strings.HasPrefix(got, "\n\r"):
		at := strings.IndexByte(got, '\r')
		return newDiag(w.data, start+at, RuleLineEnding, "\n",
			"lines end in LF only; remove the CR (the format command rewrites the file)")
	case got == "":
		return newDiag(w.data, start, RuleFinalNewline, "\n",
			"the file ends in exactly one LF after the final '}'; add it (the format command rewrites the file)")
	case strings.HasPrefix(got, "\n"):
		return newDiag(w.data, start+1, RuleFinalNewline, "",
			"the file ends in exactly one LF after the final '}'; remove what follows it (the format command rewrites the file)")
	}
	return w.space(start, len(w.data), "\n", "")
}

func (w *formWalker) value(n *node, r role, depth int) *Diagnostic {
	switch n.kind {
	case kObject:
		return w.object(n, r, depth)
	case kArray:
		return w.array(n, r, depth)
	case kString:
		if want := canonString(n.str); n.raw != want {
			return newDiag(w.data, n.start, RuleStringEscape, want,
				"write the string as "+want+": escapes as RFC 8785 writes them, every other character as itself (the format command rewrites the file)")
		}
	case kNumber:
		if want := canonNumber(n.num); n.raw != want {
			return newDiag(w.data, n.start, RuleNumberSpelling, want,
				"spell the number "+want+", as RFC 8785 (ECMAScript) spells it (the format command rewrites the file)")
		}
	}
	return nil
}

func (w *formWalker) object(n *node, r role, depth int) *Diagnostic {
	if len(n.members) == 0 {
		return w.gap(n.first, "", "}")
	}
	kept := keptMembers(n, r)
	order := make([]*member, len(kept))
	copy(order, kept)
	sort.SliceStable(order, func(i, j int) bool { return lessUTF16(order[i].key.str, order[j].key.str) })
	k := 0
	prev := n.first
	for i, m := range n.members {
		if d := w.gap(prev, "\n"+indent(depth+1), canonString(m.key.str)); d != nil {
			return d
		}
		key := m.key.str
		switch {
		case r.omittedWhenEmpty(key, m.value):
			return newDiag(w.data, m.key.start, RuleEmptyMember, "no "+canonString(key),
				"an empty "+canonString(key)+" is left out; remove the member (the format command does)")
		case r.voidResult(key, m.value):
			return newDiag(w.data, m.key.start, RuleVoidResult, `no "result"`,
				`a method that returns nothing has no "result"; remove the member (the format command does)`)
		case order[k] != m:
			want := canonString(order[k].key.str)
			return newDiag(w.data, m.key.start, RuleKeyOrder, want,
				"keys are sorted by UTF-16 code units; "+want+" belongs here (the format command sorts them)")
		}
		k++
		if want := canonString(key); m.key.raw != want {
			return newDiag(w.data, m.key.start, RuleStringEscape, want,
				"write the key as "+want+": escapes as RFC 8785 writes them, every other character as itself (the format command rewrites the file)")
		}
		if d := w.gap(m.key.first, "", ":"); d != nil {
			return d
		}
		if d := w.gap(m.colon, " ", tokenText(m.value)); d != nil {
			return d
		}
		if d := w.value(m.value, r.member(key), depth+1); d != nil {
			return d
		}
		if i < len(n.commas) {
			if d := w.gap(m.value.last, "", ","); d != nil {
				return d
			}
			prev = n.commas[i]
		}
	}
	last := n.members[len(n.members)-1].value
	return w.gap(last.last, "\n"+indent(depth), "}")
}

func (w *formWalker) array(n *node, r role, depth int) *Diagnostic {
	if len(n.elems) == 0 {
		return w.gap(n.first, "", "]")
	}
	var order []*node
	if keys, ok := sortKeys(n.elems, r); ok {
		idx := make([]int, len(keys))
		for i := range idx {
			idx[i] = i
		}
		sort.SliceStable(idx, func(i, j int) bool { return lessUTF16(keys[idx[i]], keys[idx[j]]) })
		order = make([]*node, len(idx))
		for i, j := range idx {
			order[i] = n.elems[j]
		}
	}
	prev := n.first
	for i, e := range n.elems {
		if d := w.gap(prev, "\n"+indent(depth+1), tokenText(e)); d != nil {
			return d
		}
		if i == 0 && r.pairSwapped(n) {
			want := pairFirst(n.elems[1])
			return newDiag(w.data, e.start, RulePairOrder, want,
				"a nullable type is written type first and null second; "+want+" belongs first (the format command swaps them)")
		}
		if order != nil && order[i] != e {
			want := canonString(listKey(order[i], r))
			return newDiag(w.data, e.start, RuleListOrder, want,
				"this list is sorted by UTF-16 code units; "+want+" belongs here (the format command sorts it)")
		}
		if d := w.value(e, r.elem(), depth+1); d != nil {
			return d
		}
		if i < len(n.commas) {
			if d := w.gap(e.last, "", ","); d != nil {
				return d
			}
			prev = n.commas[i]
		}
	}
	return w.gap(n.elems[len(n.elems)-1].last, "\n"+indent(depth), "]")
}

func listKey(e *node, r role) string {
	if r == roleMethods {
		return e.get("name").str
	}
	return e.str
}

// pairFirst is the expected text of a pair written null first: the type
// that belongs first, as a JSON string (for a nullable reference, its $ref).
func pairFirst(other *node) string {
	if other.kind == kObject {
		if ref := other.get("$ref"); ref != nil && ref.kind == kString {
			return canonString(ref.str)
		}
	}
	return tokenText(other)
}
