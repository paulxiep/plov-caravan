package fate

import (
	"cmp"
	"reflect"
	"slices"
	"strings"

	"github.com/paulxiep/caravan/internal/edit"
)

// above returns the nearest part around a pointer for which test holds.
func above(pointer string, test func(string) bool) (string, bool) {
	for {
		i := strings.LastIndexByte(pointer, '/')
		if i <= 0 {
			return "", false
		}
		if pointer = pointer[:i]; test(pointer) {
			return pointer, true
		}
	}
}

// ofLists are the places of the lists that an offer can write as a whole. Two offers for
// one of them add up, and what is in one is for the schema to judge.
var ofLists = []string{"/entries/*/uses", "/seams/*/callers"}

func writesList(e edit.Edit) bool {
	return slices.ContainsFunc(ofLists, func(place string) bool { return matches(place, e.Pointer) })
}

// itemsOf returns the items of an edit that writes a whole list.
func itemsOf(e edit.Edit) ([]any, bool) {
	value := e.Value
	if frozen, ok := value.(edit.Frozen); ok {
		value = frozen.Copy()
	}
	items, ok := value.([]any)
	return items, ok && e.Action == edit.Set && !e.Choose
}

// joined returns the edits of several offers as one list that Apply can follow. Each
// pointer is one of the file as it is written, which is how an author reads them, so what
// goes, goes last, and the items of a list from the end to the front. Nothing is written
// in a part that goes, an item that two offers add is added once, and two lists for one
// place are one list.
func joined(edits []edit.Edit) []edit.Edit {
	type item struct{ pointer, text string }
	gone, done, has := map[string]bool{}, map[string]bool{}, map[item]bool{}
	for _, e := range edits {
		if e.Action == edit.Remove {
			gone[e.Pointer] = true
		}
	}
	isNew := func(pointer string, value any) bool {
		text, isText := value.(string)
		if !isText {
			return true
		}
		known := has[item{pointer, text}]
		has[item{pointer, text}] = true
		return !known
	}
	var out, last []edit.Edit
	var places []string
	lists := map[string][]any{}
	for _, e := range edits {
		if _, inside := above(e.Pointer, func(p string) bool { return gone[p] }); inside {
			continue
		}
		items, isList := itemsOf(e)
		switch {
		case e.Action == edit.Remove:
			if !done[e.Pointer] {
				done[e.Pointer] = true
				last = append(last, e)
			}
		case gone[e.Pointer]:
		case e.Action == edit.Add:
			if isNew(e.Pointer, e.Value) {
				out = append(out, e)
			}
		case isList:
			if _, there := lists[e.Pointer]; !there {
				places, lists[e.Pointer] = append(places, e.Pointer), []any{}
			}
			for _, value := range items {
				if isNew(e.Pointer, value) {
					lists[e.Pointer] = append(lists[e.Pointer], value)
				}
			}
		case !done[e.Pointer]:
			done[e.Pointer] = true
			out = append(out, e)
		}
	}
	for _, pointer := range places {
		out = append(out, set(pointer, lists[pointer]))
	}
	slices.SortStableFunc(last, func(a, b edit.Edit) int { return backward(a.Pointer, b.Pointer) })
	return append(out, last...)
}

// backward orders pointers so that the later item of a list comes first.
func backward(a, b string) int {
	x, y := strings.Split(a, "/"), strings.Split(b, "/")
	for i := range min(len(x), len(y)) {
		n, isIndex := indexOf(x[i])
		m, both := indexOf(y[i])
		order := cmp.Compare(x[i], y[i])
		if isIndex && both {
			order = cmp.Compare(m, n)
		}
		if order != 0 {
			return order
		}
	}
	return cmp.Compare(len(x), len(y))
}

// writing is what the offers do at one place.
type writing struct {
	values   []edit.Edit // that differ, of the edits that write there
	findings map[int]bool
	written  bool
	removed  bool
	sure     int // the number, from 1, of a finding that is sure to remove the place
}

// written finds the offers that write one place differently, and those that write in a
// part that goes.
func (m *meeting) written() map[ref]reason {
	places := map[string]*writing{}
	m.offers(func(r ref, o *revision) {
		for _, e := range o.edits {
			w := places[e.Pointer]
			if w == nil {
				w = &writing{findings: map[int]bool{}}
				places[e.Pointer] = w
			}
			w.findings[r.finding] = true
			if e.Action == edit.Remove {
				w.removed = true
				if m.sure(r.finding) {
					w.sure = r.finding + 1
				}
				continue
			}
			w.written = true
			if !slices.ContainsFunc(w.values, func(other edit.Edit) bool { return agree(e, other) }) && len(w.values) < 2 {
				w.values = append(w.values, e)
			}
		}
	})

	held := map[ref]reason{}
	m.offers(func(r ref, o *revision) {
		for _, e := range o.edits {
			w := places[e.Pointer]
			if len(w.findings) > 1 && (len(w.values) > 1 || w.written && w.removed) {
				held[r] = reason{kind: writtenTwice}
				return
			}
			if e.Action == edit.Remove {
				continue
			}
			if _, inside := above(e.Pointer, func(p string) bool {
				by := places[p]
				return by != nil && by.sure > 0 && by.sure != r.finding+1
			}); inside {
				held[r] = reason{kind: goesAway}
				return
			}
		}
	})
	return held
}

// agree says whether following two edits of one place comes to one thing: they write the
// same, both add to a list, or both leave it to the author, who chooses once.
func agree(a, b edit.Edit) bool {
	if a.Choose || b.Choose {
		return a.Choose && b.Choose
	}
	return writesList(a) || a.Action == b.Action && (a.Action == edit.Add || reflect.DeepEqual(a.Value, b.Value))
}

// lost finds the offers that name something which another offer takes away, so that the two
// together would leave a name of nothing.
func (m *meeting) lost() map[ref]reason {
	held := map[ref]reason{}
	gone := map[string]map[int]bool{} // by the pointer, the findings that remove it
	m.offers(func(r ref, o *revision) {
		for _, e := range o.edits {
			if e.Action == edit.Remove && slices.ContainsFunc(named, func(place string) bool { return matches(place, e.Pointer) }) {
				if gone[e.Pointer] == nil {
					gone[e.Pointer] = map[int]bool{}
				}
				gone[e.Pointer][r.finding] = true
			}
		}
	})
	if len(gone) == 0 {
		return held
	}
	m.offers(func(r ref, o *revision) {
		for _, e := range o.edits {
			if e.Action == edit.Remove || e.Choose {
				continue
			}
			if slices.ContainsFunc(m.f.namesOf(e), func(pointer string) bool {
				by := gone[pointer]
				return len(by) > 1 || len(by) == 1 && !by[r.finding]
			}) {
				held[r] = reason{kind: namesLost}
				return
			}
		}
	})
	return held
}

// named are the places of the things that other parts of a file name.
var named = []string{"/entries/*", "/seams/*", "/resources/*", "/secrets/*"}

// namesOf returns the pointers of what an edit names.
func (f *file) namesOf(e edit.Edit) []string {
	var out []string
	name := func(section, id string) {
		if id != "" {
			out = append(out, at(section, id))
		}
	}
	used := func(id string) { name("resources", id); name("secrets", id) }
	switch {
	case matches("/entries/*/uses", e.Pointer):
		value := f.thawed(e.Value)
		for _, item := range append(listOf(value), value) {
			used(usedID(item))
		}
	case matches("/seams/*/provider", e.Pointer):
		name("entries", textOf(e.Value))
	case matches("/seams/*/callers", e.Pointer):
		for _, id := range listOf(f.thawed(e.Value)) {
			name("entries", textOf(id))
		}
	case matches("/targets/*/*/*", e.Pointer):
		names := namesIn("/targets/*/*/*", e.Pointer)
		name(map[string]string{"composition": "resources"}[names[1]], names[2])
		name(names[1], names[2])
	}
	return out
}

// emptied makes one of the offers that together leave nothing in a trigger, or in what a
// target states for a resource. The format refuses either when it is empty.
func (m *meeting) emptied() map[ref]reason {
	type part struct {
		goes     map[string]bool
		findings map[int]bool
		kept     bool
	}
	parts := map[string]*part{}
	m.offers(func(r ref, o *revision) {
		for _, e := range o.edits {
			holder, _ := split(e.Pointer)
			if e.Action != edit.Remove || !holdsSomething(holder) {
				continue
			}
			p := parts[holder]
			if p == nil {
				p = &part{goes: map[string]bool{}, findings: map[int]bool{}}
				parts[holder] = p
			}
			p.goes[e.Pointer], p.findings[r.finding] = true, true
		}
	})
	if len(parts) == 0 {
		return nil
	}
	m.offers(func(_ ref, o *revision) {
		for _, e := range o.edits {
			if e.Action != edit.Remove {
				above(e.Pointer, func(p string) bool {
					if parts[p] != nil {
						parts[p].kept = true
					}
					return false
				})
			}
		}
	})
	empty := map[string]bool{}
	for holder, p := range parts {
		in, ok := m.f.placeAt(holder)
		empty[holder] = ok && !p.kept && len(p.findings) > 1 && len(p.goes) == len(mapOf(in.value))
	}
	m.offers(func(r ref, o *revision) {
		for i, e := range o.edits {
			holder, _ := split(e.Pointer)
			if e.Action != edit.Remove || !empty[holder] {
				continue
			}
			o.edits = slices.Clone(o.edits)
			o.edits[i] = remove(holder)
			o.edits, o.renames = joined(o.edits), false
			if m.told[r.finding].amended == nil {
				m.told[r.finding].amended = map[int]amendment{}
			}
			m.told[r.finding].amended[o.number] = amendment{o.edits, holder}
			return
		}
	})
	return nil // each still holds
}

// refused finds the offers that write a text or an id which the schema does not take there.
func (m *meeting) refused() map[ref]reason {
	held := map[ref]reason{}
	m.offers(func(r ref, o *revision) {
		for _, e := range o.edits {
			if slices.ContainsFunc(m.f.namedBy(e), func(id string) bool { return !m.f.accepts("/seams/*/provider", id) }) {
				held[r] = reason{kind: idNotTaken}
				return
			}
			if e.Action != edit.Set || e.Choose || writesList(e) {
				continue
			}
			if value := m.f.thawed(e.Value); !m.f.takes(placeOf(e.Pointer), value) {
				held[r] = reason{kind: notTaken}
				return
			}
		}
	})
	return held
}

// namedBy returns the ids that an edit writes to name an entry, a resource or a secret,
// which all have one form: the items of "uses", and the key of what a target states. The
// callers of a wagon are looked at by the row that writes them, once for all that share them.
func (f *file) namedBy(e edit.Edit) []string {
	switch {
	case e.Choose || e.Action == edit.Remove:
	case matches("/entries/*/uses", e.Pointer):
		items := listOf(f.thawed(e.Value))
		if e.Action == edit.Add {
			items = []any{e.Value}
		}
		ids := make([]string, len(items))
		for i, item := range items {
			ids[i] = usedID(item)
		}
		return ids
	case matches("/targets/*/entries/*", e.Pointer), matches("/targets/*/composition/*", e.Pointer):
		if _, there := f.placeAt(e.Pointer); !there {
			_, id := split(e.Pointer)
			return []string{unescape.Replace(id)}
		}
	}
	return nil
}

// takes says whether the schema takes the texts of a value.
func (f *file) takes(where string, value any) bool {
	switch value := value.(type) {
	case string:
		return f.accepts(where, value)
	case map[string]any:
		for key, member := range value {
			if !f.takes(where+at(key), member) {
				return false
			}
		}
	}
	return true
}

// placeOf returns the place of a pointer as a row gives it, with * for a name.
func placeOf(pointer string) string {
	place := ""
	for pointer != "" {
		var token string
		token, pointer = first(pointer)
		if slices.ContainsFunc(levels, func(l level) bool { return l.at == place && l.free || strings.HasPrefix(l.at, place+"/*") }) {
			token = "*"
		}
		place += "/" + token
	}
	return place
}

// unfounded finds the offers that the file itself does not bear, whatever the others do:
// those that write into a part that holds nothing, such as an entry that is written as
// null, where there is no map to write into until that is settled, and those that take out
// a trigger which has keys of more than one kind, of which another one may stay. What would
// be written in such a trigger waits with them, since they come back once it has one key.
func (m *meeting) unfounded() map[ref]reason {
	held := map[ref]reason{}
	several := map[string]bool{} // the triggers that an offer would take out
	defer func() {
		if len(several) == 0 {
			return
		}
		m.offers(func(r ref, o *revision) {
			if slices.ContainsFunc(o.edits, func(e edit.Edit) bool {
				tokens := strings.SplitN(e.Pointer, "/", 6)
				return e.Action != edit.Remove && len(tokens) == 6 && several[strings.Join(tokens[:5], "/")]
			}) {
				held[r] = reason{kind: severalKeys}
			}
		})
	}()
	m.offers(func(r ref, o *revision) {
		written := map[string]bool{} // by the edits before
		for i, e := range o.edits {
			if i > 0 {
				written[o.edits[i-1].Pointer] = true
			}
			if e.Action == edit.Remove && matches("/entries/*/triggers/*", e.Pointer) {
				if p, there := m.f.placeAt(e.Pointer); there && len(kindsOf(mapOf(p.value))) > 1 {
					held[r], several[e.Pointer] = reason{kind: severalKeys}, true
					continue
				}
			}
			holder, _ := split(e.Pointer)
			if e.Action == edit.Remove || holder == "" || written[holder] {
				continue
			}
			if p, there := m.f.placeAt(holder); there && isEmpty(p.value) {
				held[r] = reason{kind: intoNothing}
				return
			}
		}
	})
	return held
}
