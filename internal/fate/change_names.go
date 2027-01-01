package fate

import (
	"slices"
	"strings"

	"github.com/paulxiep/caravan/internal/edit"
	"github.com/paulxiep/caravan/internal/naming"
)

// What the findings of a call change together about who gets which setting name. Which names
// a thing has once an offer is followed is read from what the thing holds then. No kind of
// edit is left out by that: a name can come from a value that is written, and as well from
// one that goes, since the default takes its place.

// wanted is a name that a thing would get.
type wanted struct {
	name
	// needs are the offers without which the thing does not get it. The last of them is the
	// one that is withheld for the name.
	needs []ref
}

func (n wanted) by() ref { return n.needs[len(n.needs)-1] }

// ofWords is the number of an offer that is not one: the words of a finding without an offer,
// which tell the author to state a name.
const ofWords = -1

// byThen is the number of an offer that some finding makes once another one is followed.
const byThen = -2

// proposals are what the findings of a call ask to change about who gets which setting name.
type proposals struct {
	f      *file
	names  map[thing][]wanted // that offers give
	worded map[thing][]wanted // that words give without an offer
	// goes are the names that a thing gives now, and that an offer for it takes from the
	// source that gives them. gone has the offers that take a thing away as a whole.
	goes map[thing][]going
	gone map[thing][]ref
	// changed are the things whose names an offer may change, and own, over and defaults
	// what offers leave of how a resource is provided: what it states itself, what a target
	// states for it, and the default of a target that becomes the local one.
	changed   []changed
	own, over map[string][]provision
	defaults  map[string][]ref
	ways      []way              // see localNames
	ofDefault map[defaultWay]ref // the ways that the defaults of targets are
	stated    map[string]int     // see overridden
	region    coming
	// unread are the things whose names cannot be read, and corrects the offers after which
	// those of their thing can be. In chooses the author writes a name of the thing, and in
	// asks the queue of a trigger of the entry.
	unread   map[thing]unreadable
	corrects map[ref]bool
	chooses  map[thing][]ref
	asks     map[string][]ref
	bound    map[string][]string         // the entries that get a queue by a trigger, by the queue
	links    map[string]map[string][]ref // by entry and by what it would use
	linked   map[string][]string         // the entries of links, by what they would use
	taken    []leaving                   // the routes that offers take away, and kept those they bring again
	kept     map[use][]ref
	placed   map[string][]ref // the offers that list an entry on a target
	moved    map[string][]ref // the offers that write another runtime for a target
	questions
}

// proposalsOf reads the changes of the findings, by their numbers.
func (f *file) proposalsOf(changes []change) *proposals {
	w := &proposals{
		f: f, names: map[thing][]wanted{}, worded: map[thing][]wanted{}, goes: map[thing][]going{}, gone: map[thing][]ref{}, kept: map[use][]ref{},
		own: map[string][]provision{}, over: map[string][]provision{}, defaults: map[string][]ref{},
		corrects: map[ref]bool{}, chooses: map[thing][]ref{}, asks: map[string][]ref{}, bound: map[string][]string{},
		links: map[string]map[string][]ref{}, linked: map[string][]string{}, placed: map[string][]ref{}, moved: map[string][]ref{},
		ofDefault: map[defaultWay]ref{}, region: newComing(),
		questions: questions{atPath: map[string]*answering{}, askers: map[string]bool{}},
	}
	for i, c := range changes {
		for k := range c.offers {
			o := &c.offers[k]
			if !f.work.take(1 + len(o.edits)) {
				return w
			}
			w.note(ref{i, o.number}, o)
			w.read(ref{i, o.number}, o)
			w.readRoutes(ref{i, o.number}, o)
		}
	}
	for i, c := range changes {
		if !w.readBeside(i, c) {
			return w
		}
	}
	if w.changeNames() {
		w.prepare()
	}
	return w
}

// changeNames says whether anything is asked that has to do with names.
func (w *proposals) changeNames() bool {
	return len(w.changed)+len(w.own)+len(w.over)+len(w.defaults)+len(w.names)+len(w.worded)+len(w.links)+len(w.placed)+len(w.chooses)+len(w.asks) > 0
}

// read takes from an offer where an entry is listed, which target gets another runtime, and which
// trigger is to name another queue. What comes to an entry is read in readRoutes.
func (w *proposals) read(r ref, o *revision) {
	for _, e := range o.edits {
		if e.Action == edit.Remove {
			continue
		}
		if place := "/targets/*/runtime"; matches(place, e.Pointer) {
			target := namesIn(place, e.Pointer)[0]
			w.moved[target] = append(w.moved[target], r)
		}
		if place := "/targets/*/entries/*"; matches(place, e.Pointer) {
			entry := namesIn(place, e.Pointer)[1]
			w.placed[entry] = append(w.placed[entry], r)
		}
		if place := "/entries/*/triggers/*/queue/from"; e.Choose && matches(place, e.Pointer) {
			entry := namesIn(place, e.Pointer)[0]
			w.asks[entry] = append(w.asks[entry], r)
		}
	}
}

// readBeside reads what a finding asks for beside its offers. Where it shows none, what it
// will bring once something is settled counts as an offer that is not there, so that a name
// which needs it is withheld with nothing else.
func (w *proposals) readBeside(i int, c change) bool {
	later := ref{i, 0}
	for _, b := range c.binds {
		t := b.source.thing()
		if b.when == inWords {
			w.worded[t] = append(w.worded[t], wanted{b.name, []ref{{i, ofWords}}})
		} else if len(c.offers) == 0 {
			w.names[t] = append(w.names[t], wanted{b.name, []ref{later}})
		}
	}
	switch a := c.asksFor; {
	case a == nil:
	case a.question == whichQueue:
		// The offer to name another queue can wait for something, and comes back after it.
		w.again = w.again || w.askers[a.entry]
		w.askers[a.entry] = true
	case len(c.offers) == 0:
		if !w.f.work.take(1 + len(a.uses)) {
			return false
		}
		var open *answering
		if a.question == whichEntry {
			open = w.wagonAt(a.path)
		}
		for _, item := range a.uses {
			id := usedID(item)
			if a.provider != "" {
				w.link(a.provider, id, later)
			}
			if open != nil {
				open.brings.bring(id)
			}
		}
	}
	return true
}

// prepare works out which names the offers give and take.
func (w *proposals) prepare() {
	w.unread = w.f.unreadThings()
	for _, entry := range w.f.code().ids {
		if !w.f.work.take(1 + len(w.f.uses().bound[entry])) {
			return
		}
		for _, queue := range w.f.uses().bound[entry] {
			w.bound[queue] = append(w.bound[queue], entry)
		}
	}
	for _, t := range sortedThings(w.chooses) {
		refs := w.chooses[t]
		if w.correct(t, nil) {
			for _, r := range refs {
				w.corrects[r] = true
			}
		}
		for _, n := range w.f.givenBy(t) {
			w.goesFrom(t, n, refs...)
		}
	}
	for _, c := range w.changed {
		w.offered(c)
	}
	w.localNames()
	w.oldNames()
	w.regions()
}

// going is a name that goes, with the offers after which it does.
type going struct {
	name
	by []ref
}

// goesFrom notes that a name goes from what gives it, by some offers. The setting that says
// which engine a type has does not go with one thing, since any other of the type gives it as
// well.
func (w *proposals) goesFrom(t thing, n name, by ...ref) {
	if n.setting == "" || n.source.section == "selector" {
		return
	}
	w.f.work.take(len(by))
	if i := slices.IndexFunc(w.goes[t], func(g going) bool { return g.name.is(n) }); i >= 0 {
		w.goes[t][i].by = append(w.goes[t][i].by, by...)
	} else {
		w.goes[t] = append(w.goes[t], going{n, slices.Clone(by)})
	}
}

// leavers returns the offers that take a name from a source. None takes it from a target.
func (w *proposals) leavers(from source, setting string) []ref {
	of := w.goes[from.thing()]
	if i := slices.IndexFunc(of, func(g going) bool { return g.name.is(name{setting, from}) }); i >= 0 {
		return of[i].by
	}
	return nil
}

// changed is a thing whose names an offer may change, with the edits that may.
type changed struct {
	thing thing
	by    ref
	edits []edit.Edit // of a tree that has the thing alone, under "it"
}

// it is the key of the thing in that tree.
const it = "it"

// provision is a composition that an offer leaves: of a resource itself, or of what a target
// states. Empty, nothing is stated there any more.
type provision struct {
	target, composition string
	by                  ref
}

// note takes from an offer what may change the names of things.
func (w *proposals) note(r ref, o *revision) {
	var here []changed
	for _, e := range o.edits {
		tokens := strings.SplitN(e.Pointer, "/", 4)
		if len(tokens) < 3 {
			continue
		}
		section, id, rest := tokens[1], unescape.Replace(tokens[2]), ""
		if len(tokens) == 4 {
			rest = "/" + tokens[3]
		}
		switch {
		case section == "targets":
			w.noteTarget(r, id, rest, e)
			continue
		case section == "resources" && rest == "/composition" && !e.Choose:
			w.own[id] = append(w.own[id], provision{"", w.left(e), r})
			continue
		case section != "secrets" && section != "resources" || !w.namesBy(section, id, rest):
			continue
		}
		t := thing{section, id}
		if e.Choose { // the words of the offer say what a name that the author writes keeps to
			w.chooses[t] = append(w.chooses[t], r)
			continue
		}
		if len(here) == 0 || here[len(here)-1].thing != t {
			here = append(here, changed{thing: t, by: r})
		}
		last := &here[len(here)-1]
		e.Pointer = at(it) + rest
		last.edits = append(last.edits, e)
	}
	w.changed = append(w.changed, here...)
}

// left is the composition that an edit leaves at its place.
func (w *proposals) left(e edit.Edit) string {
	if e.Action == edit.Remove {
		return ""
	}
	value := w.f.thawed(e.Value)
	if in := mapOf(value); in != nil {
		value = in["mode"]
	}
	return textOf(value)
}

func (w *proposals) noteTarget(r ref, target, rest string, e edit.Edit) {
	if e.Choose {
		return
	}
	switch {
	case rest == "/default_composition":
		if c := w.left(e); c == "" || c == local {
			w.defaults[target] = append(w.defaults[target], r)
		}
	case matches("/composition/*", rest), matches("/composition/*/mode", rest):
		id := namesIn("/composition/*", rest)[0]
		w.over[id] = append(w.over[id], provision{target, w.left(e), r})
	}
}

// namesBy says whether the names of a thing follow from what is at a place in it.
func (w *proposals) namesBy(section, id, rest string) bool {
	if section == "secrets" {
		return rest == "" || rest == "/name"
	}
	detail, inSettings := strings.CutPrefix(rest, "/settings/")
	return rest == "" || rest == "/type" || rest == "/settings" ||
		inSettings && slices.Contains(detailsOf(w.f.typeOf(id)), unescape.Replace(detail))
}

func detailsOf(kind string) []string {
	var out []string
	for _, n := range (naming.Resource{Type: kind}).Names() {
		out = append(out, n.Detail)
	}
	return out
}

// basis returns of a thing what its names follow from, and no more. So an offer costs
// what it writes, however much else the thing holds.
func (w *proposals) basis(t thing) map[string]any {
	from, there := w.f.section(t.section)[t.id]
	if !there {
		return map[string]any{}
	}
	if mapOf(from) == nil {
		return map[string]any{it: from}
	}
	part := map[string]any{}
	for _, key := range []string{"name", "type", "settings"} {
		if value, there := mapOf(from)[key]; there {
			part[key] = value
		}
	}
	if settings := mapOf(part["settings"]); settings != nil {
		known := map[string]any{}
		for _, detail := range detailsOf(textOf(part["type"])) {
			if setting, there := settings[detail]; there {
				known[detail] = setting
			}
		}
		part["settings"] = known
	}
	return map[string]any{it: part}
}

// offered works out the names that each thing has once an offer is followed. Kept are those
// that it does not have now, and those that the offer writes, and beside them the ones that
// it has now and not then.
func (w *proposals) offered(c changed) {
	t, before := c.thing, w.f.givenBy(c.thing)
	if !w.f.work.take(workOfValue * (1 + len(c.edits) + len(before))) {
		return
	}
	writes := func(detail string) bool {
		return slices.ContainsFunc(c.edits, func(e edit.Edit) bool {
			if e.Pointer == at(it, "settings") {
				_, there := mapOf(w.f.thawed(e.Value))[detail]
				return there
			}
			return t.section == "secrets" || e.Pointer == at(it, "settings", detail)
		})
	}
	tree, fault := edit.Apply(w.basis(t), c.edits...)
	if fault != nil {
		return // the offer cannot be followed, which is for another check
	}
	after, there := mapOf(tree)[it]
	if !there {
		w.gone[t] = append(w.gone[t], c.by) // what goes gives nothing
		return
	}
	if w.correct(t, after) {
		w.corrects[c.by] = true
	}
	now := w.f.namesIn(t, after, w.f.isLocalSomewhere(t.id))
	for _, b := range before {
		if !slices.ContainsFunc(now, b.is) {
			w.goesFrom(t, b, c.by)
		}
	}
	for _, n := range now {
		if !writes(n.source.detail) && slices.ContainsFunc(before, n.is) {
			continue
		}
		w.names[t] = append(w.names[t], wanted{n, []ref{c.by}})
	}
}

// correct says whether the names of a thing cannot be read, and can be when it holds an object.
func (w *proposals) correct(t thing, object any) bool {
	return w.unread[t] != readable && w.f.unreadBy(t, object) == readable
}

// localNames gives a resource the names that only a local engine has, where offers for how
// it is provided leave it with one and it has none now.
//
// Many offers can be one way to the same names: what each of many targets states for a
// resource, and the default of each target, which is for every resource that states nothing.
// So that the work does not grow with the offers and the entries at once, a name needs one
// offer in place of all of a way, whose number is below 0, and share gives them what is found
// for it.
func (w *proposals) localNames() {
	if len(w.own)+len(w.over)+len(w.defaults) == 0 {
		return
	}
	p, stated := w.f.provided(), w.overridden()
	if w.f.work.out {
		return
	}
	ofType := map[string][]naming.Name{} // what only a local engine has
	for _, id := range sortedKeys(w.f.section("resources")) {
		if !w.f.work.take(1 + len(w.own[id]) + len(w.over[id])) {
			return
		}
		limited, known := ofType[w.f.typeOf(id)]
		if !known {
			limited = slices.DeleteFunc((naming.Resource{Type: w.f.typeOf(id)}).Names(), func(n naming.Name) bool { return len(n.Engines) == 0 })
			ofType[w.f.typeOf(id)] = limited
		}
		if len(limited) == 0 || p.targets == 0 || w.f.isLocalSomewhere(id) {
			continue
		}
		var needs [][]ref
		for _, own := range append([]provision{{composition: textOf(w.f.resource(id)["composition"]), by: none}}, w.own[id]...) {
			if own.composition != "" && own.composition != local {
				own.composition = managed // or anything else that is not local
			}
			free := len(w.defaults) - stated[id]
			switch {
			case own.by != none && w.f.localWith(id, own.composition) || own.composition == local && p.targets > p.over[id].count:
				needs = append(needs, []ref{own.by})
			case own.composition == "" && free > 0:
				needs = append(needs, []ref{own.by, w.byDefault(id, own.by != none)})
			}
			var offers []oneOf
			for _, over := range w.over[id] {
				target := w.f.target(over.target)
				switch {
				case over.composition == local || over.composition == "" && own.composition == local,
					over.composition == "" && own.composition == "" && defaultOf(target) == local:
					offers = append(offers, oneOf{over.by, none})
				case over.composition == "" && own.composition == "":
					for _, d := range w.defaults[over.target] {
						offers = append(offers, oneOf{d, over.by})
					}
				}
			}
			if !w.f.work.take(len(w.over[id]) + len(offers)) {
				return
			}
			if len(offers) > 0 {
				needs = append(needs, []ref{own.by, w.anyOf(way{offers: offers, late: own.by != none})})
			}
		}
		if !w.f.work.take(len(needs) * len(limited)) {
			return
		}
		t := thing{"resources", id}
		if len(needs) > 0 && w.f.names().count[w.f.typeOf(id)] > 1 {
			w.oldNamesOf(id, localDeliveries[w.f.typeOf(id)]) // its finding asks for them once it is on such an engine
		}
		for _, needs := range needs {
			needs = slices.DeleteFunc(needs, func(r ref) bool { return r == none })
			for _, n := range w.f.resourceNames(id, w.f.resource(id), true) {
				if slices.ContainsFunc(limited, func(l naming.Name) bool { return l.Detail == n.source.detail }) {
					w.names[t] = append(w.names[t], wanted{n, needs})
				}
			}
		}
	}
}

// overridden counts for each resource on how many of the targets whose default can become the
// local one it has a composition of its own.
func (w *proposals) overridden() map[string]int {
	if w.stated != nil {
		return w.stated
	}
	w.stated = map[string]int{}
	for target := range w.defaults {
		overrides := mapOf(w.f.target(target)["composition"])
		if !w.f.work.take(1 + len(overrides)) {
			return w.stated
		}
		for id := range overrides {
			if overriding(w.f.target(target), id) != "" {
				w.stated[id]++
			}
		}
	}
	return w.stated
}

// oldNames asks for the old names of the resources that an entry gets or can get, and that no
// offer gives back now. Of a resource that no entry uses the finding, which offers them, comes
// once a wagon brings it to one, also where nothing says yet to which. Of one that is used the
// finding leaves out the names that it is not given anywhere: they stay taken, since it can be
// given them once something else has changed.
func (w *proposals) oldNames() {
	for _, id := range sortedKeys(w.f.uses().users) {
		kind := w.f.typeOf(id)
		if !w.f.work.take(1) {
			return
		}
		if deliveries[kind] == nil || w.f.names().count[kind] < 2 {
			continue
		}
		lost := w.f.lostNames(id)
		w.oldNamesOf(id, slices.DeleteFunc(w.f.oldNames(id), func(d delivery) bool { return slices.Contains(lost, d) }))
	}
	coming := map[string]bool{}
	w.f.work.take(len(w.linked))
	for id := range w.linked {
		coming[id] = true
	}
	for _, q := range w.inTurn() {
		if !w.f.work.take(1 + len(q.brings.ids)) {
			return
		}
		for _, id := range q.brings.ids {
			coming[id] = true
		}
	}
	for _, id := range sortedKeys(coming) {
		kind := w.f.typeOf(id)
		if !w.f.work.take(1) {
			return
		}
		if deliveries[kind] == nil || w.f.names().count[kind] < 2 || len(w.f.uses().users[id]) > 0 {
			continue
		}
		w.oldNamesOf(id, w.f.oldNames(id))
	}
}

func (w *proposals) oldNamesOf(id string, names []delivery) {
	stated := mapOf(w.f.resource(id)["settings"])
	for _, d := range names {
		if stated[d.detail] != d.name {
			t := thing{"resources", id}
			w.names[t] = append(w.names[t], wanted{name{d.name, source{t.section, id, d.detail}}, []ref{{0, byThen}}})
		}
	}
}

// none is no offer.
var none = ref{0, -1}

// way are offers of which each brings the same: those that are listed, or those for the
// default of each target that states nothing of a resource.
// It is late where a composition that the resource itself states has to go as well.
type way struct {
	of     string
	offers []oneOf
	late   bool
}

// defaultWay is a way of defaults, of which there is one for each resource and each case.
type defaultWay struct {
	of   string
	late bool
}

// byDefault returns the one offer that stands for the defaults of the targets that state nothing
// of a resource. What follows from them for it is asked for in several places.
func (w *proposals) byDefault(id string, late bool) ref {
	r, known := w.ofDefault[defaultWay{id, late}]
	if !known {
		r = w.anyOf(way{of: id, late: late})
		w.ofDefault[defaultWay{id, late}] = r
	}
	return r
}

// oneOf is an offer that is enough, or is after another one. Of the two it is the one that
// waits.
type oneOf struct{ offer, after ref }

// anyOf returns the one offer that stands for a way.
func (w *proposals) anyOf(one way) ref {
	w.ways = append(w.ways, one)
	return ref{-len(w.ways), 0}
}

// sortedThings returns the keys of a map in one order, for a loop that counts work or keeps
// what it finds.
func sortedThings[V any](m map[thing]V) []thing {
	out := make([]thing, 0, len(m))
	for t := range m {
		out = append(out, t)
	}
	slices.SortFunc(out, compareThings)
	return out
}
