// Package edit holds a change to a definition as data: what to set, remove or
// add, and where. It applies such changes to a copy of a value tree and says
// which parts of the tree they write.
//
// A tree is what a reader of YAML or JSON makes: map[string]any, []any, string,
// json.Number, bool and nil. The package knows no schema and words no advice.
package edit

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// Action is what an edit does.
type Action uint8

const (
	// Set writes a value at a pointer: in place of the value there, or as a new
	// member of a map that is there.
	Set Action = iota + 1
	// Remove takes the member or the item at a pointer out. What held it stays,
	// even when it is empty then.
	Remove
	// Add puts a value at the end of the list at a pointer.
	Add
)

// Edit is one change.
type Edit struct {
	Action Action
	// Pointer is the JSON Pointer of the value to set or remove, or of the list
	// to add to.
	Pointer string
	// Value is what to set or add: a value that a tree can hold, or one that Freeze
	// made of it. It is unused by Remove, and when Choose is
	// true.
	Value any
	// Choose says that the author must choose the value. Such an edit cannot be
	// applied until With gives it one.
	Choose bool
}

// With returns the edit with the value the author chose.
func (e Edit) With(value any) Edit {
	e.Value, e.Choose = value, false
	return e
}

// Reason is why an edit cannot be applied.
type Reason uint8

const (
	// BadAction says that the action is none of the three.
	BadAction Reason = iota + 1
	// BadPointer says that the pointer is not a JSON Pointer.
	BadPointer
	// Absent says that a map has no such member: one on the way, or the one to
	// remove or to add to.
	Absent
	// InScalar says that the pointer goes on into a value that is neither a map
	// nor a list.
	InScalar
	// BadIndex says that a list is not indexed by a number in its usual form.
	BadIndex
	// OutOfRange says that a list has no item of that index.
	OutOfRange
	// NotList says that the value to add an item to is not a list.
	NotList
	// WholeValue says that the whole value was to be removed.
	WholeValue
	// Unchosen says that the author has not chosen the value yet.
	Unchosen
	// BadValue says that the value to write is not one a tree can hold.
	BadValue
)

var reasons = map[Reason]string{
	BadAction:  "unknown action",
	BadPointer: "not a JSON Pointer",
	Absent:     "no such member",
	InScalar:   "neither a map nor a list",
	BadIndex:   "not the index of an item",
	OutOfRange: "no item of that index",
	NotList:    "not a list",
	WholeValue: "the whole value cannot be removed",
	Unchosen:   "the value is not chosen",
	BadValue:   "not a value a tree can hold",
}

func (r Reason) String() string {
	if s, ok := reasons[r]; ok {
		return s
	}
	return fmt.Sprintf("Reason(%d)", uint8(r))
}

// Fault is the edit that could not be applied, and why.
type Fault struct {
	// Edit is the edit's place among those given, from 0.
	Edit int
	// At is the pointer up to the part the reason is about: the missing member,
	// the scalar the pointer goes into, the bad index.
	At     string
	Reason Reason
}

// Apply makes the edits in order, each on what the ones before it left, on a
// copy of the tree. It returns the changed copy, which shares nothing with the
// tree or with the edits' values, or the first fault and no tree. The tree given
// is never changed.
//
// Since each pointer is read in what the edits before it left, items of one list
// are to be removed from the last to the first.
func Apply(tree any, edits ...Edit) (any, *Fault) {
	out, ok := clone(tree)
	if !ok {
		return nil, &Fault{Reason: BadValue}
	}
	for i, e := range edits {
		next, fault := e.apply(out)
		if fault != nil {
			fault.Edit = i
			return nil, fault
		}
		out = next
	}
	return out, nil
}

// apply makes one edit in the tree, which it may change, and returns the tree.
func (e Edit) apply(tree any) (any, *Fault) {
	tokens, ends, ok := split(e.Pointer)
	if !ok {
		return nil, &Fault{At: e.Pointer, Reason: BadPointer}
	}
	var value any
	switch e.Action {
	case Set, Add:
		if e.Choose {
			return nil, &Fault{At: e.Pointer, Reason: Unchosen}
		}
		if value, ok = clone(e.Value); !ok {
			return nil, &Fault{At: e.Pointer, Reason: BadValue}
		}
	case Remove:
		if len(tokens) == 0 {
			return nil, &Fault{Reason: WholeValue}
		}
	default:
		return nil, &Fault{At: e.Pointer, Reason: BadAction}
	}

	// put writes a value in place of the part reached so far. A list that gains
	// or loses an item is a new slice, which its parent must be given.
	put := func(v any) { tree = v }
	part := tree
	for i, token := range tokens {
		at, last := e.Pointer[:ends[i]], i == len(tokens)-1
		switch held := part.(type) {
		case map[string]any:
			member, there := held[token]
			switch {
			case last && e.Action == Set:
				held[token] = value
				return tree, nil
			case !there:
				return nil, &Fault{At: at, Reason: Absent}
			case last && e.Action == Remove:
				delete(held, token)
				return tree, nil
			}
			part, put = member, func(v any) { held[token] = v }
		case []any:
			n, reason := index(token, len(held))
			switch {
			case reason != 0:
				return nil, &Fault{At: at, Reason: reason}
			case last && e.Action == Set:
				held[n] = value
				return tree, nil
			case last && e.Action == Remove:
				put(slices.Delete(held, n, n+1))
				return tree, nil
			}
			part, put = held[n], func(v any) { held[n] = v }
		default:
			return nil, &Fault{At: parentOf(e.Pointer, ends, i), Reason: InScalar}
		}
	}
	if e.Action == Add {
		list, ok := part.([]any)
		if !ok {
			return nil, &Fault{At: e.Pointer, Reason: NotList}
		}
		value = append(list, value)
	}
	put(value)
	return tree, nil
}

// Touch is a part of a tree that an edit writes.
type Touch struct {
	Pointer string
	// OnKey says that the member is taken out with its key. Otherwise the value
	// is changed, or something is added to it.
	OnKey bool
}

// Touches returns the parts of the tree that the edits write, each once, in the
// order of the edits:
//
//   - a value that is replaced, and a list that gets an item;
//   - for a new member, the map that gets it, since the member is not there yet;
//   - for a removal, the member with its key, or the item.
//
// Every part is one that the tree holds. An edit inside something that an earlier
// edit makes touches the nearest part that is there, which is the one the earlier
// edit writes. Touches does not say whether the edits can be applied: Apply does.
func Touches(tree any, edits ...Edit) []Touch {
	var out []Touch
	for _, e := range edits {
		at, whole, member := reach(tree, e.Pointer)
		t := Touch{Pointer: at, OnKey: whole && member && e.Action == Remove}
		if !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	return out
}

// reach returns the pointer of the last part on the way that the tree holds,
// whether that is the part the pointer names, and whether it is a member of a map.
func reach(tree any, pointer string) (at string, whole, member bool) {
	tokens, ends, ok := split(pointer)
	if !ok {
		return "", false, false
	}
	part := tree
	for i, token := range tokens {
		there := false
		switch held := part.(type) {
		case map[string]any:
			part, there = held[token]
			member = true
		case []any:
			if n, reason := index(token, len(held)); reason == 0 {
				part, there = held[n], true
			}
			member = false
		}
		if !there {
			return parentOf(pointer, ends, i), false, false
		}
	}
	return pointer, true, member
}

// split returns the pointer's tokens, unescaped, and where each ends in it.
func split(pointer string) (tokens []string, ends []int, ok bool) {
	if pointer == "" {
		return nil, nil, true
	}
	if pointer[0] != '/' {
		return nil, nil, false
	}
	end := 0
	for _, raw := range strings.Split(pointer[1:], "/") {
		end += 1 + len(raw)
		for i := range len(raw) {
			if raw[i] == '~' && (i+1 == len(raw) || (raw[i+1] != '0' && raw[i+1] != '1')) {
				return nil, nil, false
			}
		}
		tokens = append(tokens, strings.ReplaceAll(strings.ReplaceAll(raw, "~1", "/"), "~0", "~"))
		ends = append(ends, end)
	}
	return tokens, ends, true
}

// parentOf returns the pointer up to the token before token i.
func parentOf(pointer string, ends []int, i int) string {
	if i == 0 {
		return ""
	}
	return pointer[:ends[i-1]]
}

// index reads a list's index: digits with no needless zero, below length.
func index(token string, length int) (int, Reason) {
	if token == "" || (len(token) > 1 && token[0] == '0') {
		return 0, BadIndex
	}
	for i := range len(token) {
		if token[i] < '0' || token[i] > '9' {
			return 0, BadIndex
		}
	}
	n := 0
	for i := range len(token) {
		if n = n*10 + int(token[i]-'0'); n >= length {
			return 0, OutOfRange
		}
	}
	return n, 0
}

// clone copies a value whole, with a frozen one thawed, and says whether it is one a
// tree can hold.
func clone(value any) (any, bool) {
	switch v := value.(type) {
	case nil, string, json.Number, bool:
		return v, true
	case Frozen:
		return clone(v.value)
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, member := range v {
			copied, ok := clone(member)
			if !ok {
				return nil, false
			}
			out[key] = copied
		}
		return out, true
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			copied, ok := clone(item)
			if !ok {
				return nil, false
			}
			out[i] = copied
		}
		return out, true
	default:
		return nil, false
	}
}
