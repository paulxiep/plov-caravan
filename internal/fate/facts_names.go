package fate

import (
	"cmp"
	"slices"

	"github.com/paulxiep/caravan/internal/naming"
)

// Which setting names a thing gives and an entry gets, and from what, is worked out here
// and nowhere else. Each fact is worked out whole, once for its key, and kept: nothing is
// left out of one because few of it will be shown. What is decided from the facts is in
// decide_*.go, and how it is told in say_*.go.

// source is what gives an entry a setting: a detail of a resource, a secret, or, with no
// id, the setting that says which engine a type has, or the region of the target. Two are one
// only where all of it is equal, so that two details of one resource are two sources, or where
// both give a region: see is.
type source struct{ section, id, detail string }

// whole is the resource or the secret alone, without the detail.
func (s source) whole() source { return source{s.section, s.id, ""} }

func (s source) thing() thing { return thing{s.section, s.id} }

// compareSources puts sources in one order. Two that are one are equal in it.
func compareSources(a, b source) int {
	switch {
	case a.isRegion() && b.isRegion():
		return 0
	case a.isRegion():
		return -1
	case b.isRegion():
		return 1
	}
	return compareSpelled(a, b)
}

// compareSpelled tells the sources of one region apart as well. That of the target is the first
// of them.
func compareSpelled(a, b source) int {
	switch {
	case a == b:
		return 0
	case a == targetRegion:
		return -1
	case b == targetRegion:
		return 1
	}
	return cmp.Or(compareThings(a.thing(), b.thing()), cmp.Compare(a.detail, b.detail))
}

// another returns the first of some sources that is not the one given, if there is one. Each
// is among them once, so no more than two are looked at.
func another(sources []source, from source) (source, bool) {
	for _, other := range sources[:min(2, len(sources))] {
		if !other.is(from) {
			return other, true
		}
	}
	return source{}, false
}

// name is a setting name with where it is from. An empty setting is one that cannot be read,
// and meets no other.
type name struct {
	setting string
	source  source
}

// thing is a resource or a secret.
type thing struct{ section, id string }

// nameFacts are the names of a file as it is.
type nameFacts struct {
	count map[string]int // of the resources of each type
	given map[thing][]name
	// itself says which things give one name by two details.
	itself map[thing]bool
	held   map[string]*holdings // what each entry gets now
	cargo  map[string]*answers  // what the wagons of each path use
	pool   *answers             // all queues
}

// holdings are all sources of each setting name that some things give together, sorted, each
// once.
type holdings struct {
	by    map[string][]source
	twice []string // the names that more than one source gives, sorted
	// regions has all that give a region under one name, where several do, sorted. In by the
	// first of them stands for all.
	regions map[string][]source
}

// suppliers returns all that give a name as one source does.
func (h *holdings) suppliers(setting string, s source) []source {
	if all := h.regions[setting]; s.isRegion() && all != nil {
		return all
	}
	return []source{s}
}

// answers are the things that can come to an entry together or one of them, by what the
// author answers or by what wagons use, with all that they give.
type answers struct {
	ids []string // each once
	has map[string]bool
	*holdings
	itself int // how many of them give one name twice themselves
}

// gathering collects sources by the setting name that they give.
type gathering map[string][]source

func (g gathering) add(setting string, from source) { g[setting] = append(g[setting], from) }

// settle sorts the sources of each name, and leaves each once: the setting that says which
// engine a type has comes with everything of the type, and a region with each bucket. It returns
// all that give a region under one name, where several do.
func (g gathering) settle() (regions map[string][]source) {
	for setting, from := range g {
		if len(from) < 2 {
			continue
		}
		slices.SortFunc(from, func(a, b source) int { return cmp.Or(compareSources(a, b), compareSpelled(a, b)) })
		from = slices.Compact(from)
		n := 0 // of the regions, which are the first
		for n < len(from) && from[n].isRegion() {
			n++
		}
		if n > 1 {
			if regions == nil {
				regions = map[string][]source{}
			}
			regions[setting] = slices.Clone(from[:n])
			from = slices.Delete(from, 1, n)
		}
		g[setting] = from
	}
	return regions
}

func (f *file) names() *nameFacts {
	if f.namesKnown == nil {
		f.namesKnown = &nameFacts{count: map[string]int{}, given: map[thing][]name{}, itself: map[thing]bool{}, held: map[string]*holdings{}}
		resources := f.section("resources")
		if f.work.take(len(resources)) {
			for id := range resources {
				f.namesKnown.count[f.typeOf(id)]++
			}
		}
	}
	return f.namesKnown
}

func (f *file) thingOf(id string) thing {
	if _, there := f.section("resources")[id]; there {
		return thing{"resources", id}
	}
	return thing{"secrets", id}
}

// givenBy returns the names that a resource or a secret gives now.
func (f *file) givenBy(t thing) []name {
	known, ok := f.names().given[t]
	if !ok {
		if object, there := f.section(t.section)[t.id]; there {
			known = f.namesIn(t, object, f.isLocalSomewhere(t.id))
		}
		f.names().given[t] = known
	}
	return known
}

// meetsItself says whether a thing gives one name by two details, or by one and as the
// setting that says which engine its type has.
func (f *file) meetsItself(t thing) bool {
	if t.section != "resources" || len(mapOf(f.resource(t.id)["settings"])) == 0 {
		return false // a secret gives one name, and the names that nothing states are all different
	}
	meets, known := f.names().itself[t]
	if !known {
		given := f.givenBy(t)
		f.work.take(len(given))
		meets = severalGive(given)
		f.names().itself[t] = meets
	}
	return meets
}

// severalGive says whether two sources among some names give the same one. The names of a
// type are few, and what offers ask for on many targets are the same ones again, so that the
// few that differ are held against each other.
func severalGive(all ...[]name) bool {
	var room [16]*name // enough for most, so that nothing is allocated
	seen := room[:0]
	for _, names := range all {
		for i := range names {
			n := &names[i]
			at := slices.IndexFunc(seen, func(s *name) bool { return s.setting == n.setting })
			switch {
			case n.setting == "":
			case at < 0:
				seen = append(seen, n)
			case !seen[at].source.is(n.source):
				return true
			}
		}
	}
	return false
}

// namesIn returns the names that a thing gives when it holds an object. isLocal says whether
// a target provides a resource with a local engine.
func (f *file) namesIn(t thing, object any, isLocal bool) []name {
	if t.section == "resources" {
		return f.resourceNames(t.id, mapOf(object), isLocal)
	}
	stated, isStated := mapOf(object)["name"]
	setting := naming.Secret(t.id, textOf(stated))
	if isStated && textOf(stated) == "" {
		setting = ""
	}
	return []name{{setting: setting, source: source{"secrets", t.id, ""}}}
}

func (f *file) resourceNames(id string, resource map[string]any, isLocal bool) []name {
	kind := textOf(resource["type"])
	if kind == "stream" || kind == "llm" {
		return nil // the format has no such resource, and another finding removes it
	}
	settings := resource["settings"]
	if !naming.Known(kind) || settings != nil && mapOf(settings) == nil {
		return []name{{source: source{"resources", id, ""}}}
	}
	stated := map[string]string{}
	f.work.take(len(mapOf(settings)))
	for detail, setting := range mapOf(settings) {
		stated[detail] = textOf(setting) // "" when it is no text, and then not known
	}
	names := naming.Resource{ID: id, Type: kind, Sole: f.names().count[kind] == 1, Stated: stated}.Names()
	out := make([]name, 0, len(names)+1)
	for _, n := range names {
		// The table limits a detail to the engines of Caravan's own containers.
		if len(n.Engines) == 0 || isLocal {
			out = append(out, name{setting: n.Setting, source: source{"resources", id, n.Detail}})
		}
	}
	if selector := naming.Selector(kind); selector != "" {
		out = append(out, name{setting: selector, source: source{"selector", "", kind}})
	}
	return out
}

// isUnread says whether a thing that holds an object states a name in a form that is none,
// however a target provides it.
func (f *file) isUnread(t thing, object any) bool {
	if resource := mapOf(object); t.section == "resources" && resource["settings"] == nil && naming.Known(textOf(resource["type"])) {
		return false // it states none, and the names of its type can be read
	}
	return slices.ContainsFunc(f.namesIn(t, object, true), func(n name) bool { return n.setting == "" })
}

// unreadable is what keeps the names of a thing from being read, or nothing does.
type unreadable uint8

const (
	readable unreadable = iota
	byNames             // what the thing states itself, in "settings" or in "name"
	byType              // its type
	byTarget            // what a target states for a resource with names that only a local engine has
)

// unreadBy says what keeps the names of a thing from being read when it holds an object.
func (f *file) unreadBy(t thing, object any) unreadable {
	switch {
	case !f.isUnread(t, object):
		if t.section == "resources" && len(localDeliveries[f.typeOf(t.id)]) > 0 && f.provided().over[t.id].unread {
			return byTarget
		}
		return readable
	case t.section == "resources" && !naming.Known(textOf(mapOf(object)["type"])):
		return byType
	}
	return byNames
}

// unreadThings returns the things whose names cannot be read, each with the reason.
func (f *file) unreadThings() map[thing]unreadable {
	out := map[thing]unreadable{}
	for _, section := range []string{"resources", "secrets"} {
		all := f.section(section)
		if !f.work.take(workOfValue * len(all)) {
			return nil
		}
		for id, object := range all {
			t := thing{section, id}
			if by := f.unreadBy(t, object); by != readable {
				out[t] = by
			}
		}
	}
	return out
}

// gathered returns what gives each name of what some ids stand for. Each id is among them
// once.
func (f *file) gathered(ids ...[]string) *holdings { return f.gatheredWith(nil, ids...) }

// gatheredWith does the same with some names that come from nothing that has an id.
func (f *file) gatheredWith(more []name, ids ...[]string) *holdings {
	h := &holdings{by: map[string][]source{}}
	for _, ids := range ids {
		for _, id := range ids {
			given := f.givenBy(f.thingOf(id))
			if !f.work.take(1 + len(given)) {
				return h
			}
			for _, n := range given {
				if n.setting != "" {
					gathering(h.by).add(n.setting, n.source)
				}
			}
		}
	}
	for _, n := range more {
		gathering(h.by).add(n.setting, n.source)
	}
	if !f.work.take(len(h.by)) {
		return h
	}
	h.regions = gathering(h.by).settle()
	for setting, from := range h.by {
		if len(from) > 1 {
			h.twice = append(h.twice, setting)
		}
	}
	slices.Sort(h.twice)
	return h
}

// holdings returns what gives an entry each name now, by what it uses, by the queues of its
// triggers and by the targets themselves, whichever targets list it. A queue that it gets in
// both ways is one source, see useFacts.
func (f *file) holdings(entry string) *holdings {
	h := f.names().held[entry]
	if h == nil {
		var more []name
		if f.getsRegion(entry) {
			more = append(more, ofTarget)
		}
		h = f.gatheredWith(more, f.uses().of[entry], f.uses().bound[entry])
		f.names().held[entry] = h
	}
	return h
}

// canGetTwice says whether an entry can have a name twice: it gets more than one thing, by
// either way, or one that gives a name twice itself, or one beside the region of the target.
func (f *file) canGetTwice(entry string) bool {
	of, bound := f.uses().of[entry], f.uses().bound[entry]
	if len(of)+len(bound) != 1 {
		return len(of)+len(bound) > 1
	}
	if f.zones().passing.any() {
		return true // for one thing that is no queue and bucket at once, only credentials bring it
	}
	return f.meetsItself(f.thingOf(slices.Concat(of, bound)[0]))
}

func compareThings(a, b thing) int {
	return cmp.Or(cmp.Compare(a.section, b.section), cmp.Compare(a.id, b.id))
}
