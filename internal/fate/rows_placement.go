package fate

import (
	"path"

	"github.com/paulxiep/caravan/internal/diag"
)

var placementRows = []row{
	{
		id: "entry-lambda", at: "/targets/*/entries/*", about: aboutValue, code: diag.FateNotCarried, when: has("lambda"),
		message: `the placement "lambda" for an entry is not part of the format`,
		rule:    `an entry is placed "container", or "external", which is not supported yet, and one that the map leaves out is no part of the target`,
		advise:  advisePlacement,
	},
	{
		id: "entry-batch", at: "/targets/*/entries/*", about: aboutValue, code: diag.FateNotCarried, when: has("batch"),
		message: `the placement "batch" for an entry is not part of the format`,
		rule:    `an entry is placed "container", or "external", which is not supported yet, and one that the map leaves out is no part of the target`,
		advise:  advisePlacement,
	},
	{
		id: "entry-left-out", at: "/targets/*/entries", code: diag.FateDefaultChanged,
		message: `this map leaves out {}, which now gets no settings of its resources on this target`,
		rule:    `"entries" of a target is the whole list of its entries`,
		pairs: &pairs{
			target:  condition{"the target is docker-compose and states a map", func(f *file, p place) bool { return mapOf(p.value) != nil && runtimeOf(p.object()) == compose }},
			entries: (*file).connected,
			skips:   func(_ *file, p place, entry string) bool { _, there := mapOf(p.value)[entry]; return there },
		},
		when: condition{`the target is docker-compose, and an entry that the map leaves out uses a db.sql, queue, bucket, cache or search`, nil},
		advise: func(f *file, h hit) advice {
			a := do(offering(`list it as "container"`, set(h.pointer()+at(h.entry), "container")))
			but := ""
			if f.losesKeys(h.entry, h.names[0]) {
				but = "; the two access keys of its local bucket do not come back by any edit of the definition, because it also uses a managed resource"
			}
			names := f.renamedOn(h.entry, h.names[0])
			a.after = phraseOf(func() string {
				other := ""
				if len(names) > 0 {
					other = "; what it read as " + quoted(names, "or") + ` then has another name, because its resource is not the only one of its type, unless "settings" of the resource state the old one`
				}
				brings := "whatever it asks for then counts on this target too, and is refused where it is not supported yet"
				if len(listOf(f.entry(h.entry)["triggers"])) > 0 {
					brings = "its triggers and whatever else it asks for then count on this target too, and are refused where they are not supported yet"
				}
				return " to keep them, which also gives it the settings of its wagons" + but + other + "; " + brings + "; a map that is stated is now the whole list of the target's entries"
			})
			return a
		},
	},
	{
		id: "entries-default-fargate", at: "/targets/*/entries", about: aboutHolder, code: diag.FateDefaultChanged,
		when: condition{`the target is fargate, and "entries" is left out`, func(f *file, p place) bool {
			return !p.stated && runtimeOf(p.object()) == fargate && len(f.section("entries")) > 0
		}},
		message: `this target now deploys every entry, since it has no "entries"`,
		rule:    `without "entries" a target runs every entry as "container"`,
		advise: func(f *file, h hit) advice {
			return tell(`before, a target with no "entries" stopped with an error and was never deployed; state "entries" to deploy only some of them`)
		},
	},
	{
		id: "entries-default-compose", at: "/targets/*/entries", about: aboutHolder, code: diag.FateDefaultChanged,
		message: `{} now gets the settings of its wagons on this target, which has no "entries"`,
		rule:    `without "entries" a target runs every entry as "container"`,
		pairs: &pairs{
			target:  condition{"the target is docker-compose and states no map", func(f *file, p place) bool { return !p.stated && runtimeOf(p.object()) == compose }},
			entries: (*file).implementing,
		},
		when: condition{`the target is docker-compose, "entries" is left out, and an entry has the path of a wagon, or is the only entry beside a wagon with neither path nor provider`, nil},
		advise: func(f *file, h hit) advice {
			a := tell(`before, a target with no "entries" gave these settings to no entry, and now it runs every entry as "container"; `)
			a.notice = &notice{
				overlapping: overlapping{entries: []string{h.entry}},
				otherwise:   phraseOf("nothing has to change here, unless the entry's service in the compose file sets the same settings itself"),
			}
			return a
		},
	},
	{
		id: "wagon-lambda", at: "/targets/*/seams/*", about: aboutValue, code: diag.FateValueRenamed, when: has("lambda"),
		message: `the placement "lambda" for a wagon is now "function"`,
		rule:    `a wagon is placed "function" only on an "aws" target, and "inproc" or "container" on any`,
		advise: func(f *file, h hit) advice {
			if runtimeOf(f.targetOf(h)) != compose {
				return do(offering(`write "function"`, set(h.pointer(), "function")))
			}
			a := ask(`a docker-compose target does not take it: `,
				offering(`write "container" to run the wagon in a container of its own, which is not supported yet unless its provider is written in Rust and its callers have the provider's code`, set(h.pointer(), "container")),
				offering(`"inproc" to run it in the process of its caller`, set(h.pointer(), "inproc")))
			return a
		},
	},
}

// targetOf returns the target that a hit is in.
func (f *file) targetOf(h hit) map[string]any { return f.target(h.names[0]) }

// advisePlacement says what the old format did with an entry placed lambda or batch, which
// depends on the target.
func advisePlacement(f *file, h hit) advice {
	drop := offering("remove the entry from the map", remove(h.pointer()))
	switch runtimeOf(f.targetOf(h)) {
	case compose:
		a := do(offering(`write "container"`, set(h.pointer(), "container")))
		wagon := ""
		if f.runsWagon(h) {
			wagon = "; its wagon was not built and set up as the entry is, and is now"
		}
		a.after = phraseOf(", as which the entry ran here before" + wagon)
		return a
	case fargate, aws:
		if f.mapOn(h).deploys {
			a := do(drop)
			a.after = phraseOf(": it was not deployed here before, and is not when the map leaves it out")
			return a
		}
		return ask(`no entry of this map was deployed before; an empty map is refused on this target, and without "entries" every entry is deployed: keep the map, and `,
			offering(`write "container" for each entry that is to run here, and remove the others`, chosen(h.pointer())))
	}
	return ask("", offering(`write "container" if it is to run here`, set(h.pointer(), "container")), drop)
}

// mapFacts are what a target's map of entries, and its map of wagons beside it, say of
// every entry in them.
type mapFacts struct {
	// deploys says that an entry of the map was deployed before.
	deploys bool
	// contained has the paths of the wagons that the target places in a container.
	contained map[string]bool
}

// mapOn returns the facts of the target that a placement is on.
func (f *file) mapOn(h hit) *mapFacts {
	id := h.names[0]
	if known := f.mapsKnown[id]; known != nil {
		return known
	}
	m := &mapFacts{contained: map[string]bool{}}
	if f.mapsKnown == nil {
		f.mapsKnown = map[string]*mapFacts{}
	}
	f.mapsKnown[id] = m
	wagons := mapOf(f.targetOf(h)["seams"])
	if !f.work.take(len(h.object()) + len(wagons)) {
		return m
	}
	for _, placement := range h.object() {
		m.deploys = m.deploys || placement != "lambda" && placement != "batch"
	}
	for wagon, placement := range wagons {
		if written := textOf(mapOf(f.section("seams")[wagon])["path"]); placement == "container" && written != "" {
			m.contained[path.Clean(written)] = true
		}
	}
	return m
}

// runsWagon says whether the entry of a placement has the path of a wagon that the target
// places in a container.
func (f *file) runsWagon(h hit) bool {
	mine, ok := f.code().path[h.key]
	return ok && f.mapOn(h).contained[mine]
}

// connected returns the entries that use something that the old format gave settings for.
func (f *file) connected() []string {
	var out []string
	uses := f.uses()
	for _, id := range f.code().ids {
		for _, used := range uses.of[id] {
			if f.work.take(1) && deliveries[f.typeOf(used)] != nil {
				out = append(out, id)
				break
			}
		}
	}
	return out
}

// tiedTo returns the path of the entries that the old format tied to a wagon: its own, and
// that of the only entry there is for a wagon with none. A wagon with "provider" and no path
// is one of this format, for which nothing changes.
func (f *file) tiedTo(wagon map[string]any) (string, bool) {
	written := wagon["path"]
	_, migrated := wagon["provider"]
	if text := textOf(written); text != "" {
		return path.Clean(text), true
	}
	if ids := f.code().ids; isEmpty(written) && !migrated && len(ids) == 1 {
		p, stated := f.code().path[ids[0]]
		return p, stated
	}
	return "", false
}

// implementing returns the entries that the old format tied to a wagon.
func (f *file) implementing() []string {
	code := f.code()
	wagons := f.section("seams")
	if !f.work.take(len(wagons) + len(code.ids)) {
		return nil
	}
	tied := map[string]bool{}
	for _, wagon := range wagons {
		if p, ok := f.tiedTo(mapOf(wagon)); ok {
			tied[p] = true
		}
	}
	var out []string
	for _, id := range code.ids {
		if p, ok := code.path[id]; ok && tied[p] {
			out = append(out, id)
		}
	}
	return out
}
