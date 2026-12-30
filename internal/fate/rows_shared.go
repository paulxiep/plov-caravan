package fate

import (
	"slices"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/edit"
)

// delivery is a connection detail of a resource with the setting name that the old format
// delivered it under, whichever resource of the type an entry used.
type delivery struct{ detail, name string }

// deliveries has the details of each type. A kv was delivered under no name. The access
// key of a bucket was delivered for a local engine alone, so it is in localDeliveries.
var (
	deliveries = map[string][]delivery{
		"db.sql": {{"url", "DATABASE_URL"}},
		"queue":  {{"url", "QUEUE_URL"}},
		"bucket": {{"bucket", "S3_BUCKET"}, {"endpoint", "S3_ENDPOINT_URL"}, {"region", "AWS_REGION"}},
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

// lostNames returns the details of a resource that no longer have their old names: the
// format keeps those for the only resource of a type, and "settings" can state them.
func (f *file) lostNames(id string) []delivery {
	kind := f.typeOf(id)
	if len(f.uses().users[id]) == 0 || len(f.shared().byType[kind]) < 2 {
		return nil
	}
	names := deliveries[kind]
	if localDeliveries[kind] != nil && f.isLocalSomewhere(id) {
		names = append(slices.Clone(names), localDeliveries[kind]...)
	}
	stated := mapOf(f.resource(id)["settings"])
	return slices.DeleteFunc(slices.Clone(names), func(d delivery) bool { return stated[d.detail] == d.name })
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
		message: `this resource is not the only one of its type, so its settings are named after it now, and no longer after the type: {}`,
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

// adviseOldNames says how the entries that use a resource keep the names that they read.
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
	a.after = with(" to keep the names for the entries that use it{}", users)
	return a
}
