package structure

import (
	"slices"
	"strconv"
	"strings"
)

// This file is the one place a proposal passes through before an author reads
// it. The change is made in a copy, and the schema judges the copy.

// change is one step of a proposal, at one place of the value.
type change struct {
	action action
	place  []string // for appendItem the list and then "-", for renameKey the old key
	value  any      // for setValue and appendItem
	key    string   // for renameKey
}

// Steps that are no proposal of their own.
const (
	appendItem action = -1 - iota
	settle            // changes nothing: the place must be sound after the other steps
)

func below(place []string, step string) []string { return append(slices.Clone(place), step) }

// changes returns the steps of a proposal. There are none where they cannot be
// made: a new key is there already, or there is no list to give an item to.
func (f fault) changes(p proposal) []change {
	switch p.action {
	case setValue:
		return []change{{action: setValue, place: f.place, value: p.value}}
	case removeKey:
		return []change{{action: removeKey, place: f.place}}
	case addKey, renameKey:
		holder, step := f.place, change{action: setValue, place: below(f.place, p.key), value: p.value}
		if p.action == renameKey {
			holder, step = f.place[:len(f.place)-1], change{action: renameKey, place: f.place, key: p.key}
		}
		object, _ := valueAt(f.root, holder).(map[string]any)
		if _, taken := object[p.key]; taken {
			return nil
		}
		return []change{step}
	case moveKey:
		item := f.place[:len(f.place)-1]
		return f.moved(item, []change{{action: removeKey, place: f.place}}, map[string]any{p.key: valueAt(f.root, f.place)})
	case splitItem:
		steps, items := []change{{action: settle, place: f.place}}, []any{}
		for _, k := range p.keys[1:] {
			steps = append(steps, change{action: removeKey, place: below(f.place, k)})
			items = append(items, map[string]any{k: valueAt(f.root, below(f.place, k))})
		}
		return f.moved(f.place, steps, items...)
	}
	return nil
}

// moved adds to steps those that give new items to the list an item stands in.
func (f fault) moved(item []string, steps []change, items ...any) []change {
	if len(item) == 0 {
		return nil
	}
	list := item[:len(item)-1]
	if _, ok := valueAt(f.root, list).([]any); !ok {
		return nil
	}
	for _, x := range items {
		steps = append(steps, change{action: appendItem, place: below(list, "-"), value: x})
	}
	return steps
}

// verdict is what the schema says of a proposal.
type verdict int

const (
	refused verdict = iota // the problem stays, or another takes its place
	hidden                 // the new key is right, and what it holds is not
	accepted
)

// try makes a proposal in a copy and asks the schema. It is accepted when
// nothing is wrong at or below any place it changes any more, and nothing is
// wrong anywhere that was not before. A failure above a change is the one from
// before only if it reads the same: the change can add to what is wrong there, and
// the schema then says no more of what was changed. Every failure of the copy
// counts, however many the caller has use for.
func (f fault) try(p proposal) verdict {
	changes := f.changes(p)
	if len(changes) == 0 {
		return refused
	}
	places := make([][]string, len(changes))
	for i, c := range changes {
		places[i] = c.place
	}
	tree, now := f.schema.around(f.root, places)
	for i := range changes {
		changes[i].place = now[i]
	}
	return f.report.judge(tree, changes)
}

// judge changes tree itself.
func (r *Report) judge(tree any, changes []change) verdict {
	above := map[string]bool{} // the maps and lists that hold what is changed
	for _, c := range changes {
		for i := range c.place {
			above[pointer(c.place[:i])] = true
		}
	}
	// A failure is named by its place, its keyword, its key and, where a change
	// could tell on it, its message. One of a key says the same as long as it is
	// there.
	name := func(tree any, x Failure) [4]string {
		message := ""
		if x.Member == "" && above[x.Pointer] {
			_, message = r.faultIn(tree, problem{Failure: x}).telling().words()
		}
		return [4]string{x.Pointer, x.Keyword, x.Member, message}
	}
	before := map[[4]string]bool{}
	for _, x := range r.check(tree) {
		before[name(tree, x)] = true
	}
	tree, places, ok := apply(tree, changes)
	if !ok {
		return refused
	}
	result := accepted
	for _, x := range r.check(tree) {
		inside, ok := nearestAbove(places, x.Pointer)
		switch {
		case ok && inside == hidden:
			result = hidden
		case ok, !before[name(tree, x)]:
			return refused
		}
	}
	return result
}

// nearestAbove returns the entry of a place at or above a pointer.
func nearestAbove(places map[string]verdict, at string) (verdict, bool) {
	for {
		if v, ok := places[at]; ok || at == "" {
			return v, ok
		}
		at = at[:strings.LastIndexByte(at, '/')]
	}
}

// apply makes the changes in root, in order, and returns it with the places that
// must be sound now, by pointer, and the verdict that a failure there gives. It
// fails where a change cannot be made, since nothing would show that.
func apply(root any, changes []change) (any, map[string]verdict, bool) {
	places := map[string]verdict{}
	for _, c := range changes {
		ok := true
		switch c.action {
		case setValue:
			root, ok = put(root, c.place, c.value)
			places[pointer(c.place)] = refused
		case settle:
			places[pointer(c.place)] = refused
		case removeKey, renameKey:
			holder, old := c.place[:len(c.place)-1], c.place[len(c.place)-1]
			object, _ := valueAt(root, holder).(map[string]any)
			var held any
			if held, ok = object[old]; !ok {
				break
			}
			delete(object, old)
			if c.action == renameKey {
				object[c.key] = held
				places[pointer(below(holder, c.key))] = hidden
			}
		case appendItem:
			at := c.place[:len(c.place)-1]
			var list []any
			if list, ok = valueAt(root, at).([]any); !ok {
				break
			}
			root, ok = put(root, at, append(slices.Clip(list), c.value))
			places[pointer(below(at, strconv.Itoa(len(list))))] = refused
		}
		if !ok {
			return nil, nil, false
		}
	}
	return root, places, true
}

// put sets the value at a place of root and returns root. It fails where nothing
// can hold the value.
func put(root any, place []string, v any) (any, bool) {
	if len(place) == 0 {
		return v, true
	}
	last := place[len(place)-1]
	switch holder := valueAt(root, place[:len(place)-1]).(type) {
	case map[string]any:
		holder[last] = v
		return root, true
	case []any:
		if i, err := strconv.Atoi(last); err == nil && i >= 0 && i < len(holder) {
			holder[i] = v
			return root, true
		}
	}
	return root, false
}

// around returns the part of a value that bears on some places, and the places
// in it, so that trying a change costs the same in a small definition and in a
// large one. It holds the way to each place and all below it. Beside each step
// of a way it holds the members the schema knows by name, since some of them
// decide what others may be, and one member of another name, so that a map with
// more in it is not left empty; of a list or a map among them only the kind is
// kept. Of a list on the way it holds the items on the way. Where a member that
// tells the alternatives of a choice apart may go, the others that do are held
// whole: the schema looks into the one that is left, which it did not before.
//
// What is left out can make failures of its own, such as a missing key, but it
// makes the same ones before a change and after it.
//
// The maps and lists above a place are copies, which may be changed. What is at
// a place or below it is shared with root.
func (s *Schema) around(root any, places [][]string) (any, [][]string) {
	now := make([][]string, len(places))
	for i, p := range places {
		now[i] = slices.Clone(p)
	}
	return s.cut(root, now, 0), now
}

// cut is around for the value at the first depth steps of the places. It changes
// an index in them to that of the item in the shorter list.
func (s *Schema) cut(v any, places [][]string, depth int) any {
	under := map[string][][]string{}
	for _, p := range places {
		if len(p) > depth {
			under[p[depth]] = append(under[p[depth]], p)
		}
	}
	if len(under) == 0 {
		return v
	}
	switch v := v.(type) {
	case map[string]any:
		out := map[string]any{}
		chosen := false // whether a member that decides between alternatives may go
		for step, places := range under {
			if x, ok := v[step]; ok {
				out[step] = s.cut(x, places, depth+1)
			}
			chosen = chosen || slices.Contains(s.kinds, step) &&
				slices.ContainsFunc(places, func(p []string) bool { return len(p) == depth+1 })
		}
		for _, k := range s.members {
			x, ok := v[k]
			switch {
			case !ok || under[k] != nil:
			case chosen && slices.Contains(s.kinds, k):
				out[k] = x
			default:
				out[k] = outline(x)
			}
		}
		for k, x := range v {
			if _, kept := out[k]; !kept {
				out[k] = outline(x)
				break
			}
		}
		return out
	case []any:
		// Only the steps are looked at, since a list can hold very many items.
		var indexes []int
		for step := range under {
			if i, err := strconv.Atoi(step); err == nil && i >= 0 && i < len(v) {
				indexes = append(indexes, i)
			}
		}
		slices.Sort(indexes)
		out := []any{}
		for _, i := range indexes {
			places := under[strconv.Itoa(i)]
			x := s.cut(v[i], places, depth+1)
			out = append(out, x)
			for _, p := range places {
				p[depth] = strconv.Itoa(len(out) - 1)
			}
		}
		return out
	}
	return v
}

func outline(v any) any {
	switch v.(type) {
	case map[string]any:
		return map[string]any{}
	case []any:
		return []any{}
	}
	return v
}
