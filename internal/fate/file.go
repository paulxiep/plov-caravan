package fate

import (
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/paulxiep/caravan/internal/display"
	"github.com/paulxiep/caravan/internal/edit"
	"github.com/paulxiep/caravan/internal/load"
)

// file is the file that one call looks at. It is read as a tree, and nothing in it is
// taken to be of the right type.
type file struct {
	name string
	tree any
	// places are empty in a call for a hint, which gives no position.
	places load.Places
	// plain says whether an edit of a part changes that part alone. When nil, each does.
	plain func(pointer string, onKey bool) bool
	view  display.View
	work  *work
	// stated says that the file states its version, so that no older format has read it.
	stated bool

	// What follows from the whole file is worked out when a row first asks for it.
	codeKnown     *codeFacts
	usesKnown     *useFacts
	sharedKnown   *sharedFacts
	deliveredOnce map[string]bool
	triggersKnown map[string][]triggerItem
	mentionsKnown map[string][]edit.Edit
	providedKnown *provided
	loneKnown     map[string]bool
	mapsKnown     map[string]*mapFacts
	functionKnown map[string]bool
	accepted      map[text]bool
	probes        map[string]*probe
	namesKnown    *nameFacts
	openKnown     map[string]scope
	zonesKnown    *zones
	besideKnown   *besideRowFacts
	lostKnown     map[string]*lostFacts
	movedKnown    map[string][]delivery
	renamedKnown  map[string][]oldName // by entry
	regionKnown   map[string]string    // by entry, the words for the region that it gets
}

var (
	escape   = strings.NewReplacer("~", "~0", "/", "~1")
	unescape = strings.NewReplacer("~1", "/", "~0", "~")
)

// at is the JSON Pointer of the place these keys lead to.
func at(keys ...string) string {
	var b strings.Builder
	for _, key := range keys {
		b.WriteByte('/')
		b.WriteString(escape.Replace(key))
	}
	return b.String()
}

func mapOf(v any) map[string]any { m, _ := v.(map[string]any); return m }

func listOf(v any) []any { l, _ := v.([]any); return l }

func textOf(v any) string { s, _ := v.(string); return s }

func sortedKeys[V any](m map[string]V) []string { return slices.Sorted(maps.Keys(m)) }

// isEmpty says whether a value is written and holds nothing: an empty text or a null.
func isEmpty(v any) bool { return v == nil || v == "" }

// section returns one of the maps at the root, such as the entries.
func (f *file) section(name string) map[string]any { return mapOf(mapOf(f.tree)[name]) }

func (f *file) entry(id string) map[string]any    { return mapOf(f.section("entries")[id]) }
func (f *file) resource(id string) map[string]any { return mapOf(f.section("resources")[id]) }
func (f *file) target(id string) map[string]any   { return mapOf(f.section("targets")[id]) }

func (f *file) typeOf(resource string) string { return textOf(f.resource(resource)["type"]) }

// The runtimes, the old one among them.
const (
	compose = "docker-compose"
	fargate = "fargate"
	aws     = "aws"
)

func runtimeOf(target map[string]any) string { return textOf(target["runtime"]) }

// The compositions, of which the last is reserved.
const (
	local   = "oss-local"
	managed = "cloud-managed"
	byID    = "by-id"
)

// passes says whether a target passes credentials through. The old decoder took the
// words that YAML once had for true, which are text now.
func passes(target map[string]any) bool {
	switch v := target["creds_passthrough"].(type) {
	case bool:
		return v
	case string:
		return slices.Contains([]string{"y", "Y", "yes", "Yes", "YES", "on", "On", "ON"}, v)
	}
	return false
}

// overriding returns the composition that a target states for one resource, or "".
func overriding(target map[string]any, resource string) string {
	switch v := mapOf(target["composition"])[resource].(type) {
	case string:
		return v
	case map[string]any:
		return textOf(v["mode"])
	}
	return ""
}

func defaultOf(target map[string]any) string {
	if c := textOf(target["default_composition"]); c != "" {
		return c
	}
	return local
}

// compositionOn returns how a resource is provided on a target: what the target states
// for it, else what it states itself, else the default of the target. The first that is
// stated decides.
func (f *file) compositionOn(target map[string]any, resource string) string {
	if c := overriding(target, resource); c != "" {
		return c
	}
	if c := textOf(f.resource(resource)["composition"]); c != "" {
		return c
	}
	return defaultOf(target)
}

// usedID returns the id that an item of "uses" names, in the old form or in the new one,
// and "" for an item that names none.
func usedID(item any) string {
	if m := mapOf(item); m != nil {
		return textOf(m["resource"])
	}
	return textOf(item)
}

// thawed is the value of an edit, with a map or a list copied out of it.
func (f *file) thawed(value any) any {
	if frozen, ok := value.(edit.Frozen); ok {
		value = frozen.Copy()
		f.work.take(workOfValue * sizeOf(value))
	}
	return value
}

// codeFacts are the entries by their code.
type codeFacts struct {
	ids []string // of all entries, sorted
	// path is the cleaned path of each entry that states one as text, and at what is known
	// of each path.
	path map[string]string
	at   map[string]*directory
}

// directory is a path with the entries whose code is there. Several wagons can have one
// path, so what follows from its entries is worked out once and shared.
type directory struct {
	entries []string // sorted
	// spelling is how the path is written, and mixed says that not all write it that way.
	spelling string
	mixed    bool

	asked   bool
	callers any  // the entries as the value of an edit
	fitting bool // the format takes the id of each entry where a wagon names it
}

// spelledOtherwise says whether an entry writes the path in another way.
func (d *directory) spelledOtherwise(written string) bool {
	return len(d.entries) > 0 && (d.mixed || d.spelling != written)
}

// named returns the entries of a path as a wagon would name them.
func (f *file) named(d *directory) (callers any, fitting bool) {
	if !d.asked {
		d.asked, d.fitting = true, true
		var ids []any
		for _, id := range d.entries {
			d.fitting = d.fitting && f.accepts("/seams/*/provider", id)
			ids = append(ids, id)
		}
		if len(ids) > 0 {
			d.callers = f.frozen(ids)
		}
	}
	return d.callers, d.fitting
}

// frozen is a map or a list as the value of an edit. Making it is work in proportion to
// what it holds.
func (f *file) frozen(value any) any {
	if !f.work.take(workOfValue * sizeOf(value)) {
		return nil
	}
	return edit.Freeze(value)
}

func (f *file) code() *codeFacts {
	if f.codeKnown != nil {
		return f.codeKnown
	}
	entries := f.section("entries")
	c := &codeFacts{ids: sortedKeys(entries), path: map[string]string{}, at: map[string]*directory{}}
	f.work.take(len(c.ids))
	for _, id := range c.ids {
		if written := textOf(f.entry(id)["path"]); written != "" {
			cleaned := path.Clean(written)
			d := c.at[cleaned]
			if d == nil {
				d = &directory{spelling: written}
				c.at[cleaned] = d
			}
			c.path[id] = cleaned
			d.entries, d.mixed = append(d.entries, id), d.mixed || d.spelling != written
		}
	}
	f.codeKnown = c
	return c
}

// useFacts are what the entries use.
type useFacts struct {
	// of has the ids that an entry names in "uses", each once, and users the entries that
	// name an id there, sorted.
	of    map[string][]string
	users map[string][]string
	pairs map[use]bool
	// bound has the queues that an entry has a trigger for and does not name, each once. Of
	// a trigger with several keys only what was read of it counts.
	bound      map[string][]string
	boundPairs map[use]bool
	several    bool // some entry gets more than one thing
	// asks counts the triggers of an entry whose queue is none, so that each asks for one.
	asks map[string]int
	// types counts what an entry gets settings of, by its type. The id of a use is the type.
	types map[use]int
}

// use is an entry with an id that it names in "uses".
type use struct{ entry, id string }

func (f *file) uses() *useFacts {
	if f.usesKnown != nil {
		return f.usesKnown
	}
	u := &useFacts{
		of: map[string][]string{}, users: map[string][]string{}, pairs: map[use]bool{},
		bound: map[string][]string{}, boundPairs: map[use]bool{}, types: map[use]int{}, asks: map[string]int{},
	}
	f.usesKnown = u
	for _, id := range f.code().ids {
		items, triggers := listOf(f.entry(id)["uses"]), listOf(f.entry(id)["triggers"])
		if !f.work.take(1 + len(items) + len(triggers)) {
			break
		}
		for _, item := range items {
			if used := usedID(item); used != "" && !u.pairs[use{id, used}] {
				u.pairs[use{id, used}] = true
				u.of[id] = append(u.of[id], used)
				u.users[used] = append(u.users[used], id)
				u.types[use{id, f.typeOf(used)}]++
			}
		}
		for i, item := range triggers {
			from := textOf(mapOf(mapOf(item)["queue"])["from"])
			pair := use{id, from}
			if from == "" || !slices.Contains(f.triggersOf(id)[i].read, "queue") {
				continue
			}
			if f.isNoQueue(from) {
				u.asks[id]++
			} else if !u.pairs[pair] && !u.boundPairs[pair] {
				u.boundPairs[pair] = true
				u.bound[id] = append(u.bound[id], from)
				u.types[use{id, f.typeOf(from)}]++
			}
		}
		u.several = u.several || len(u.of[id])+len(u.bound[id]) > 1
	}
	return u
}

// isUsed says whether an entry names an id in "uses".
func (f *file) isUsed(entry, id string) bool { return f.uses().pairs[use{entry, id}] }

// provided is how the targets provide the resources, as sums, so that a question about one
// resource does not look at every target.
type provided struct {
	targets, local int // how many targets there are, and how many are local by default
	// over has what the targets state for a resource themselves.
	over map[string]overrides
}

type overrides struct {
	count       int    // the targets that state a composition for it
	onLocal     int    // those of them that are local by default
	statesLocal bool   // one of them states the local one
	unread      bool   // one of them states something that is no composition
	unreadOn    string // the first of those that do, by name
}

func (f *file) provided() *provided {
	if f.providedKnown != nil {
		return f.providedKnown
	}
	p := &provided{over: map[string]overrides{}}
	f.providedKnown = p
	for on, t := range f.section("targets") {
		target := mapOf(t)
		stated := mapOf(target["composition"])
		if !f.work.take(1 + len(stated)) {
			break
		}
		p.targets++
		byDefault := defaultOf(target) == local
		if byDefault {
			p.local++
		}
		for id, word := range stated {
			if in := mapOf(word); in != nil {
				word = in["mode"]
			}
			if isEmpty(word) {
				continue
			}
			o := p.over[id]
			composition := textOf(word)
			if !slices.Contains([]string{local, managed, byID}, composition) && (!o.unread || on < o.unreadOn) {
				o.unread, o.unreadOn = true, on
			}
			if composition == "" {
				p.over[id] = o
				continue
			}
			o.count++
			if byDefault {
				o.onLocal++
			}
			o.statesLocal = o.statesLocal || composition == local
			p.over[id] = o
		}
	}
	return p
}

// isLocalSomewhere says whether a target provides a resource with a local engine. In a file
// with no target it says whether one can, by what the resource states.
func (f *file) isLocalSomewhere(id string) bool {
	return f.localWith(id, textOf(f.resource(id)["composition"]))
}

// localWith answers that for a resource which itself states a composition.
func (f *file) localWith(id, own string) bool {
	p := f.provided()
	o := p.over[id]
	switch {
	case p.targets == 0:
		return own != managed
	case own == "":
		return o.statesLocal || p.local > o.onLocal
	case own == local:
		return o.statesLocal || p.targets > o.count
	}
	return o.statesLocal
}
