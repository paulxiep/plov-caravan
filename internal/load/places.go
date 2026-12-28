package load

import (
	"iter"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// Position is a line and a column, both from 1. The column counts UTF-8 bytes.
// The zero value is no position.
type Position struct{ Line, Column int }

// Place says where a part of a value stands. The package comment states what
// each position is and which finding stands at which.
type Place struct{ Key, Value Position }

// Places holds the Place of each part of a value under its JSON Pointer.
//
// It is a tree, not a table of whole pointers: with a long key above many
// values, the pointers together would be far larger than the text.
type Places struct{ root *node }

type node struct {
	Place
	tiedKey, tiedValue bool // the key, or the value, is not plain
	// The key, or the value, is not this part's own text. An item of a list and the
	// whole value have no key, and none that is shared.
	sharedKey, sharedValue bool
	members                map[string]*node
	items                  []*node
}

// Plain says whether an edit of what is written for a part changes that part and
// nothing else. With onKey it is asked about the key written at the pointer, to
// rename it or to take its member out, and without it about the value there, to
// change it or to add to it.
//
// A value is plain unless
//
//   - it, or a value it is inside, has an anchor, is reached through an alias, or was
//     brought in by a merge key;
//   - there is an anchor, an alias or a merge key inside it, since an edit could take
//     away what an alias elsewhere refers to, or bring a merged member to light.
//
// A key is plain when its value is, unless
//
//   - the key has an anchor or is an alias;
//   - its map has a merge key, since another name could cover a merged member, and
//     its own could have covered one.
//
// The answer goes by what is written, and is cautious: an anchor that nothing uses
// makes a part not plain as well. So a no does not say that there is another use.
//
// What stands beside a part does not count, and nor does the anchor of a key that the
// part is inside. A << in quotes is a key as any other. In JSON everything is plain.
// An item of a list and the whole value have no key, and the answer for it is that
// for their value. For a pointer that names nothing the answer is no.
func (p Places) Plain(pointer string, onKey bool) bool {
	n := p.find(pointer)
	return n != nil && n.plain(onKey)
}

func (n *node) plain(onKey bool) bool {
	if onKey {
		return !n.tiedKey
	}
	return !n.tiedValue
}

// Own says whether the text written at a part is that part's own, and so may be
// shown as what stands there. With onKey it is asked about the key written at the
// pointer, and without it about the value there, of which a scalar is the text.
//
// A key or a value is its place's own unless
//
//   - it is an alias, or has an anchor;
//   - it is inside a value that has an anchor, was reached through an alias or was
//     brought in by a merge key. That holds at the anchor's own place too: what is
//     written there is as much the text of every other place that reads it.
//
// This asks less than Plain does. An entry with one alias somewhere below it is not
// plain, since an edit of it could take away more than the entry, and its name is its
// own all the same. Whatever is plain is its place's own.
//
// In JSON everything is. An item of a list and the whole value have no key, and the
// answer for it is yes, since the number of an item is no text. For a pointer that
// names nothing the answer is no.
func (p Places) Own(pointer string, onKey bool) bool {
	n := p.find(pointer)
	return n != nil && n.own(onKey)
}

func (n *node) own(onKey bool) bool {
	if onKey {
		return !n.sharedKey
	}
	return !n.sharedValue
}

// At returns the place of the part a JSON Pointer names. The empty pointer names
// the whole value.
func (p Places) At(pointer string) (Place, bool) {
	n := p.find(pointer)
	if n == nil {
		return Place{}, false
	}
	return n.Place, true
}

// find returns the node a JSON Pointer names, or nil.
func (p Places) find(pointer string) *node {
	n := p.root
	if n == nil || pointer != "" && pointer[0] != '/' {
		return nil
	}
	if pointer != "" {
		for token := range strings.SplitSeq(pointer[1:], "/") {
			if n = n.child(unescape.Replace(token)); n == nil {
				return nil
			}
		}
	}
	return n
}

func (n *node) child(token string) *node {
	if n.members != nil {
		return n.members[token]
	}
	i, err := strconv.Atoi(token)
	if err != nil || i < 0 || i >= len(n.items) || strconv.Itoa(i) != token {
		return nil
	}
	return n.items[i]
}

// All returns every pointer with its place: a part before what it holds, items
// in their order and members in the order of their keys.
func (p Places) All() iter.Seq2[string, Place] {
	return func(yield func(string, Place) bool) {
		if p.root != nil {
			p.root.walk(nil, func(path []string, n *node) bool { return yield(pointer(path), n.Place) })
		}
	}
}

// walk visits a node and what is below it, in the order of All, until visit
// returns false. The path is good only during the visit.
func (n *node) walk(path []string, visit func(path []string, n *node) bool) bool {
	if !visit(path, n) {
		return false
	}
	for i, item := range n.items {
		if !item.walk(append(path, strconv.Itoa(i)), visit) {
			return false
		}
	}
	for _, key := range slices.Sorted(maps.Keys(n.members)) {
		if !n.members[key].walk(append(path, key), visit) {
			return false
		}
	}
	return true
}

var (
	escape   = strings.NewReplacer("~", "~0", "/", "~1")
	unescape = strings.NewReplacer("~1", "/", "~0", "~")
)

// pointer returns the JSON Pointer of a list of tokens.
func pointer(path []string) string {
	var b strings.Builder
	for _, token := range path {
		b.WriteByte('/')
		b.WriteString(escape.Replace(token))
	}
	return b.String()
}
