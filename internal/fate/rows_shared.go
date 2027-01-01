package fate

import (
	"slices"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/edit"
	"github.com/paulxiep/caravan/internal/naming"
)

// delivery is a connection detail of a resource with the setting name that the old format
// delivered it under, whichever resource of the type an entry used.
type delivery struct{ detail, name string }

// bucketSetting is the old name for the name of a bucket. The old format gave a local one none.
const bucketSetting = "S3_BUCKET"

// deliveries has the details of each type. A kv was delivered under no name. The access
// key of a bucket was delivered for a local engine alone, so it is in localDeliveries.
var (
	deliveries = map[string][]delivery{
		"db.sql": {{"url", "DATABASE_URL"}},
		"queue":  {{"url", "QUEUE_URL"}},
		"bucket": {{"bucket", bucketSetting}, {"endpoint", "S3_ENDPOINT_URL"}, {"region", "AWS_REGION"}},
		"cache":  {{"url", "REDIS_URL"}},
		"search": {{"url", "OPENSEARCH_URL"}},
	}
	localDeliveries = map[string][]delivery{
		"bucket": {{"access_key_id", "AWS_ACCESS_KEY_ID"}, {"secret_access_key", "AWS_SECRET_ACCESS_KEY"}},
	}
)

// sharedFacts are what follows from several resources of one type.
type sharedFacts struct {
	// byType has the resources of each type, sorted.
	byType map[string][]string
	// others has the used resources that the last one by name of their type stood in for on
	// some managed target, with that one.
	others map[string]string
}

func (f *file) shared() *sharedFacts {
	if f.sharedKnown != nil {
		return f.sharedKnown
	}
	s := &sharedFacts{byType: map[string][]string{}, others: map[string]string{}}
	f.sharedKnown = s
	resources := f.section("resources")
	f.work.take(len(resources))
	for _, id := range sortedKeys(resources) {
		if kind := f.typeOf(id); deliveries[kind] != nil {
			s.byType[kind] = append(s.byType[kind], id)
		}
	}
	var types []string
	for _, kind := range sortedKeys(s.byType) {
		if len(s.byType[kind]) > 1 {
			types = append(types, kind)
		}
	}
	if len(types) == 0 {
		return s
	}
	seen := map[string]bool{}
	targets := f.section("targets")
	for _, t := range sortedKeys(targets) {
		target := f.target(t)
		if runtime := runtimeOf(target); runtime != fargate && runtime != aws && !passes(target) {
			continue
		}
		// Targets that override nothing differ in their default alone.
		if len(mapOf(target["composition"])) == 0 {
			by := defaultOf(target)
			if seen[by] {
				continue
			}
			seen[by] = true
		}
		for _, kind := range types {
			last := ""
			for _, id := range slices.Backward(s.byType[kind]) {
				if !f.work.take(1) {
					return s
				}
				if f.compositionOn(target, id) != managed {
					continue
				}
				if last == "" {
					last = id
				} else if _, known := s.others[id]; !known && len(f.uses().users[id]) > 0 {
					s.others[id] = last
				}
			}
		}
	}
	return s
}

// oldNames returns the details of a resource that had a name of its type, whatever name each has
// now.
func (f *file) oldNames(id string) []delivery {
	kind := f.typeOf(id)
	names := slices.Clone(deliveries[kind])
	if localDeliveries[kind] != nil && f.isLocalSomewhere(id) {
		names = append(names, localDeliveries[kind]...)
	}
	return names
}

// movedNames returns those old names of a resource beside another one of its type that its details
// no longer have. "settings" can state the old name, and the name that follows from the id can be
// the same.
func (f *file) movedNames(id string) []delivery {
	if known, there := f.movedKnown[id]; there {
		return known
	}
	if f.movedKnown == nil {
		f.movedKnown = map[string][]delivery{}
	}
	now := f.givenBy(thing{"resources", id})
	names := slices.DeleteFunc(f.oldNames(id), func(d delivery) bool {
		return slices.ContainsFunc(now, func(n name) bool { return n.source.detail == d.detail && n.setting == d.name })
	})
	f.movedKnown[id] = names
	return names
}

// lostFacts are the details of a resource that no longer have their old names, with who gets each
// where "settings" state it, and the first entries, by name, that get one of them so.
type lostFacts struct {
	names []delivery
	keep  []string
	who   []shares // of each name
}

// lostNames returns the details of a resource that no longer have their old names: the
// format keeps those for the only resource of a type, and "settings" can state them. One that
// no entry is given is not lost, and neither is a name that each of them has without it.
func (f *file) lostNames(id string) []delivery { return slices.Clone(f.lost(id).names) }

func (f *file) lost(id string) *lostFacts {
	if known := f.lostKnown[id]; known != nil {
		return known
	}
	users := f.uses().users[id]
	if len(users) == 0 || len(f.shared().byType[f.typeOf(id)]) < 2 {
		return &lostFacts{}
	}
	if f.lostKnown == nil {
		f.lostKnown = map[string]*lostFacts{}
	}
	names := f.movedNames(id)
	l := &lostFacts{}
	f.lostKnown[id] = l
	if len(names) == 0 {
		return l
	}
	who := make([]shares, len(names))
	// Each entry of the only detail that most types have gets it wherever it is.
	varies := f.typeOf(id) == "bucket"
	for _, entry := range users {
		if len(l.keep) == mostKept && !varies {
			break
		}
		on := f.zonesWith(entry)
		if !on.any() {
			continue // on no target, so that each that is looked at further has some outcome
		}
		gets := false
		for i, d := range names {
			who[i].note(entry, on, f.broughtTo(on, entry, id, d), f.zones().regional)
			gets = gets || who[i].last.gets.any()
		}
		if gets {
			l.keep = keep(l.keep, entry)
		}
		if !f.work.take(len(names) * f.zones().looks()) {
			break
		}
		stillAlike(who)
	}
	l.names, l.who = names, who
	if lacks := func(s shares) bool { return len(s.gets) == 0 }; slices.ContainsFunc(who, lacks) {
		l.names, l.who = nil, nil
		for i, s := range who {
			if !lacks(s) {
				l.names, l.who = append(l.names, names[i]), append(l.who, s)
			}
		}
	}
	return l
}

// alsoUses returns the entries that use a resource and another one of its type, by "uses"
// or by a queue trigger, which gives its settings too.
func (f *file) alsoUses(id string) []string {
	var out []string
	uses, kind := f.uses(), f.typeOf(id)
	if !f.work.take(len(uses.users[id])) {
		return nil
	}
	for _, entry := range uses.users[id] {
		if uses.types[use{entry, kind}] > 1 {
			out = append(out, entry)
		}
	}
	return out
}

// whichOfTheType asks for what no file says of an entry that gets the settings of two
// resources of one type.
const whichOfTheType = `decide which resource the code reads under the old name, state the name in its "settings", and read the other one under its new name`

var sharedRows = []row{
	{
		id: "shared-type-name", at: "/resources/*", about: aboutValue, code: diag.FateDefaultChanged,
		when: condition{`an entry uses the resource, another has its type, and "settings" does not state the old names`, func(f *file, p place) bool {
			return len(f.lostNames(p.key)) > 0
		}},
		message: `several resources share this type, and the current setting names of this one differ from these defaults of the type: {}`,
		named: func(f *file, p place) string {
			var names []string
			for _, d := range f.lostNames(p.key) {
				names = append(names, d.name)
			}
			return join(names, "and")
		},
		rule: `the only resource of a type has the plain setting names of the type, and any other has names that begin with its id, unless "settings" states them`,
		advise: func(f *file, h hit) advice {
			a := adviseOldNames(f, h)
			a.notice = &notice{
				overlapping: overlapping{thing{"resources", h.key}, f.uses().users[h.key]},
				found:       phraseOf("; as it is, "),
			}
			return a
		},
	},
	{
		id: "shared-type-value", at: "/resources/*", about: aboutValue, code: diag.FateDefaultChanged,
		when: condition{"an entry uses the resource, and on a target another managed one of its type comes last by name", func(f *file, p place) bool {
			return f.shared().others[p.key] != ""
		}},
		message: "each entry that uses this resource now gets its address, where it got the address of another resource of the type on a managed target",
		rule:    "each entry gets the address of the resource that it uses",
		advise: func(f *file, h hit) advice {
			a := tell(with("before, every entry got the address of the last managed resource of the type by name, here {}, so what they wrote is there; ", f.theThing("resources", f.shared().others[h.key])))
			a.notice = &notice{
				overlapping: overlapping{thing{"resources", h.key}, f.uses().users[h.key]},
				found:       phraseOf("now "),
				otherwise:   phraseOf("nothing has to change here"),
			}
			return a
		},
	},
}

// adviseOldNames says how the entries that use a resource get the plain names of its type.
func adviseOldNames(f *file, h hit) advice {
	lost, both := f.lostNames(h.key), f.alsoUses(h.key)
	settings := h.value.(map[string]any)["settings"]
	value := map[string]any{}
	taken, wrong := false, settings != nil && mapOf(settings) == nil
	for _, d := range lost {
		value[d.detail] = d.name
		_, there := mapOf(settings)[d.detail]
		taken = taken || there
	}
	under := h.pointer() + at("settings")
	users := f.theListed("entries", f.uses().users[h.key])
	read := with(`: decide which names the code of the entries that use it{} reads`, users)
	// stating asks without an offer for names that may be the old ones.
	stating := func(before, asked phrase) advice {
		a := ask(before)
		a.after = asked
		for _, d := range lost {
			a.binds = append(a.binds, binding{name{d.name, source{"resources", h.key, d.detail}}, inWords})
		}
		return a
	}
	switch {
	case wrong:
		return stating(phraseOf(`"settings" has to hold the name of each detail under its key`), read)
	case taken:
		return stating(phraseOf(`its "settings" gives these details other names, which had no effect before`), read)
	case len(both) > 0:
		return stating(with(`some entries use another resource of the type as well{}, and an entry can have a name from one source only`, f.theListed("entries", both)), phraseOf(`: `+whichOfTheType))
	}
	var edits []edit.Edit
	if settings != nil {
		for _, d := range lost {
			edits = append(edits, set(under+at(d.detail), d.name))
		}
	} else {
		edits = append(edits, set(under, value))
	}
	a := do(offering(func() string {
		var members []string
		for _, d := range lost {
			members = append(members, quote(d.detail)+" as "+quote(d.name))
		}
		return `state under "settings" of the resource ` + join(members, "and")
	}, edits...))
	a.after = phraseOf(func() string {
		return " to use these names for the entries that use it" + f.listed("entries", f.lost(h.key).keep) + f.sayGains(h.key)
	})
	return a
}

// oldName is a name of the old format that an entry does not get of a resource, since that is not
// the only one of its type, with the zones of the targets on which it gets the detail itself.
type oldName struct {
	name string
	in   zoneSet
}

// renamedFor returns those of an entry, on the targets that have it and on those that would if they
// listed it. A region that comes from elsewhere under that name is not one, and neither is what the
// old format did not give: what a trigger alone brings, and the name of a local bucket.
func (f *file) renamedFor(entry string) []oldName {
	if known, there := f.renamedKnown[entry]; there {
		return known
	}
	if f.renamedKnown == nil {
		f.renamedKnown = map[string][]oldName{}
	}
	var out []oldName
	for _, id := range f.uses().of[entry] {
		if !f.work.take(1) {
			return nil
		}
		if len(f.shared().byType[f.typeOf(id)]) < 2 {
			continue
		}
		for _, d := range f.movedNames(id) {
			if !f.work.take(2 * f.zones().looks()) {
				return nil
			}
			in := f.deliveredIn(f.zones().all(), entry, id, d.detail)
			switch d.name {
			case naming.RegionSetting:
				if plain := f.plainRegionOf(entry); plain.any != nil {
					in = in.without(plain.any)
				}
			case bucketSetting:
				in = in.without(f.modesOf(id).local)
			}
			i := slices.IndexFunc(out, func(r oldName) bool { return r.name == d.name })
			if i < 0 {
				out = append(out, oldName{d.name, in})
			} else {
				out[i].in.include(in)
			}
		}
	}
	f.renamedKnown[entry] = out
	return out
}

// renamedOn returns the old names that an entry does not get back when a target lists it.
func (f *file) renamedOn(entry, target string) []string {
	var names []string
	for _, r := range f.renamedFor(entry) {
		if f.isIn(r.in, target) {
			names = append(names, r.name)
		}
	}
	return names
}
