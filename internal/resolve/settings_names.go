package resolve

import (
	"fmt"

	"github.com/paulxiep/caravan/definition"
	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/naming"
)

// settingsOfUnits: each setting of a process has a name of its own. A name that is reserved
// has a finding already, whatever else goes by it.
func (c *check) settingsOfUnits(p *plan) {
	for _, u := range p.units {
		if !c.work.take(len(u.Settings)) {
			return
		}
		for i := 0; i < len(u.Settings); {
			name, n := u.Settings[i].Name, 1
			for i+n < len(u.Settings) && u.Settings[i+n].Name == name {
				n++
			}
			if n > 1 && !naming.Reserved(name) {
				c.sameSetting(p.t, u, u.Settings[i:i+n])
			}
			i += n
		}
	}
}

// sameSetting refuses settings of one unit that have one name. The finding stands at one
// that the author can give another: a name that is written before one that is not, and else
// the last of them. The region of a bucket comes last, since several can give it.
func (c *check) sameSetting(t *TargetFacts, u unit, all []Setting) {
	if !c.work.take(len(all)) {
		return
	}
	var where place
	var things []string
	shown := true
	for _, s := range all {
		at := c.placeOf(t, u, s)
		if at.of != "" && (at.stated && !where.stated && !at.several || !at.region && at.stated == where.stated || where.of == "") {
			where = at
		}
		shown = shown && c.nameShown(at)
		if len(things) < maxNamed {
			things = append(things, c.thing(s))
		}
	}
	if more := len(all) - len(things); more > 0 {
		things = append(things, fmt.Sprintf("%d more", more))
	}
	name := all[0].Name
	told := "one name"
	if shown {
		told = "the one name " + quote(name)
	}
	who := c.words.the(OfEntry, u.entry)
	if u.Kind == UnitServingSide {
		who = "the process that serves " + c.words.the(OfWagon, u.Seam)
	}
	a := advice{rule: "each setting of a process has a name that no other has"}
	at := value("")
	if where.of != "" {
		at = value(where.pointer)
		a.rule += "; " + where.rule()
		a.fixes = where.renamed(leadsOf.SettingName...)
	}
	c.raise(diag.SettingsCollision, t.id, u.about("setting "+name), at,
		fmt.Sprintf("on %s, %s gets %d settings under %s: %s", c.words.the(OfTarget, t.id), who, len(all), told, join(things, "and")), a)
}

// thing says what a setting delivers.
func (c *check) thing(s Setting) string {
	switch s.of.kind {
	case ofDetail:
		return quote(s.of.detail) + " of " + c.words.the(OfResource, s.of.id)
	case ofSecret:
		return c.words.the(OfSecret, s.of.id)
	case ofSelector:
		return "the engine of what it uses of the type " + quote(s.of.detail)
	case ofPeers:
		return "the addresses of the wagons that it calls"
	case ofTargetRegion:
		return "the region of the target"
	case ofCallerRegion:
		return "the region that whoever runs the target supplies"
	}
	return "the region of the local bucket engine"
}

// place is where the name of a setting is decided. It is empty for one that Caravan names.
type place struct {
	section, of, detail string
	pointer             string // of the name, or of the thing where it has none
	stated              bool
	apart               bool // the thing has a map of names
	region              bool // it is the region of a bucket
	several             bool // more than one bucket gives it, so no single edit takes it away
}

func (c *check) placeOf(t *TargetFacts, u unit, s Setting) place {
	switch s.of.kind {
	case ofDetail:
		return c.placeOfDetail(s.of.id, s.of.detail)
	case ofSecret:
		return c.placeOfSecret(s.of.id)
	case ofTargetRegion, ofEngineRegion:
		return c.placeOfRegion(t, u, s)
	}
	return place{}
}

// placeOfRegion finds the bucket that gives a unit its region under a name. The region that a
// compose file gets for all it runs has its name from no bucket, and one can only follow it.
func (c *check) placeOfRegion(t *TargetFacts, u unit, s Setting) place {
	if s.Name == naming.RegionSetting && s.of.kind == ofTargetRegion && t.runtime == definition.RuntimeDockerCompose {
		return place{}
	}
	resources := c.facts.entries[u.entry].ties.resources
	if !c.work.take(len(resources)) {
		return place{}
	}
	var where place
	for _, one := range resources {
		if r := c.facts.resources[one.resource]; r.Type != definition.ResourceBucket || r.name("region").setting != s.Name {
			continue
		}
		if where.of != "" {
			where.several = true
			continue
		}
		where = c.placeOfDetail(one.resource, "region")
		where.region = true
	}
	return where
}

func (c *check) placeOfDetail(resource, detail string) place {
	r := c.facts.resources[resource]
	at := place{section: "resources", of: resource, detail: detail, pointer: at("resources", resource), stated: r.name(detail).stated, apart: c.d.Resources[resource].Settings != nil}
	if at.stated {
		at.pointer += "/settings/" + detail
	}
	return at
}

func (c *check) placeOfSecret(id string) place {
	at := place{section: "secrets", of: id, pointer: at("secrets", id), stated: c.facts.secrets[id].stated}
	if at.stated {
		at.pointer += "/name"
	}
	return at
}

// nameShown says whether a finding may tell a name that is decided at a place. One that is
// made from an id tells the id.
func (c *check) nameShown(at place) bool {
	switch {
	case at.of == "":
		return true
	case at.stated:
		return c.words.view.Value(at.pointer, "").Shown()
	}
	return c.words.view.Key(at.pointer).Shown()
}

func (p place) rule() string {
	if p.section == "secrets" {
		return `"name" gives a secret another one than its id does`
	}
	return `"settings" gives the details of a resource others than they have without it`
}

// otherName is what the author is asked for.
const otherName = "a setting name that nothing else has"

// renamed is the fix that gives what is at a place another name.
func (p place) renamed(leads ...Lead) []Fix {
	whole := at(p.section, p.of)
	switch {
	case p.several:
		return nil
	case p.stated:
		return choosing(p.pointer, Choice{What: otherName}, leads...)
	case p.section == "secrets":
		return choosing(whole+"/name", Choice{What: otherName}, leads...)
	case p.apart:
		return choosing(whole+"/settings/"+p.detail, Choice{What: otherName}, leads...)
	}
	// There is no map yet to add a name to.
	return choosing(whole+"/settings", Choice{What: fmt.Sprintf("a map that gives %s %s", quote(p.detail), otherName)}, leads...)
}

// namesOfBuckets: two buckets of the local engine have two names there.
func (c *check) namesOfBuckets(p *plan) {
	alike := c.facts.alikeBuckets
	if !c.work.take(len(alike)) {
		return
	}
	for _, name := range sortedKeys(alike) {
		if !c.work.take(len(alike[name])) {
			return
		}
		first := ""
		for _, id := range alike[name] {
			switch {
			case p.provided[id].mode != modeLocal:
			case first == "":
				first = id
			default:
				at := key(at("resources", id))
				told := "one name"
				if c.words.view.Key(at.pointer).Shown() {
					told = "the one name " + quote(name)
				}
				c.raise(diag.SettingsCollision, p.t.id, Subject{Kind: OfResource, ID: id, Part: "bucket"}, at,
					fmt.Sprintf("on %s, %s and %s would be buckets under %s in the local engine", c.words.the(OfTarget, p.t.id), c.words.the(OfResource, first), c.words.the(OfResource, id), told),
					advice{rule: `the name of a local bucket is the id of the resource with "-" for each "_", so two buckets that are local on one target have ids that differ in more than that`})
			}
		}
	}
}

// detailsOfSettings: a resource names settings for details that its type has. One that
// the resource does not deliver on a target, as the managed form of a type can lack one, is
// no fault.
func detailsOfSettings(c *check) {
	for _, id := range c.facts.resourceIDs {
		stated, r := c.d.Resources[id].Settings, c.facts.resources[id]
		if !c.work.take(1 + len(stated)) {
			return
		}
		for detail := range stated {
			if r.name(detail).detail != "" {
				continue
			}
			p := key(at("resources", id, "settings", detail))
			var has []string
			for _, n := range r.names {
				has = append(has, n.detail)
			}
			rule := "a resource of " + c.typeOf(id, r.Type) + " has no details to name"
			switch len(has) {
			case 0:
			case 1:
				rule = "the only detail of " + c.typeOf(id, r.Type) + " is " + list(has, "and")
			default:
				rule = "the details of " + c.typeOf(id, r.Type) + " are " + list(has, "and")
			}
			c.raise(diag.SettingsUnknownDetail, "", Subject{Kind: OfResource, ID: id, Part: "settings " + detail}, p,
				fmt.Sprintf(`%s states a setting name for %s, which is not a detail of its type`, c.words.the(OfResource, id), c.words.keyOr(p.pointer, "something")),
				advice{rule: rule, before: rule + ": ", fixes: removing(p.pointer)})
		}
	}
}

// reservedSettings: no resource and no secret takes a name that has a meaning of its own in
// each process, whether the name is written or made from an id.
func reservedSettings(c *check) {
	if !c.work.take(workOfNames*len(c.facts.resourceIDs) + len(c.facts.secretIDs)) {
		return
	}
	for _, id := range c.facts.resourceIDs {
		names := c.facts.resources[id].names
		var made []detailName // from the id
		for _, n := range names {
			switch {
			case !naming.Reserved(n.setting):
			case n.stated:
				c.reserved(OfResource, id, "settings "+n.detail, quote(n.detail)+" of "+c.words.the(OfResource, id), n.setting, c.placeOfDetail(id, n.detail), 1)
			default:
				made = append(made, n)
			}
		}
		if len(made) > 0 {
			c.reserved(OfResource, id, "settings", quote(made[0].detail)+" of "+c.words.the(OfResource, id), made[0].setting, c.placeOfDetail(id, made[0].detail), len(made))
		}
	}
	for _, id := range c.facts.secretIDs {
		if name := c.facts.secrets[id].setting; naming.Reserved(name) {
			c.reserved(OfSecret, id, "name", c.words.the(OfSecret, id), name, c.placeOfSecret(id), 1)
		}
	}
}

// reserved refuses a reserved name of a thing. Where several names are made from one id, no
// single edit mends them all.
func (c *check) reserved(kind Kind, id, part, thing, name string, at place, names int) {
	told := "a reserved name"
	if c.nameShown(at) {
		told = "the reserved name " + quote(name)
	}
	a := advice{rule: `"PORT" and each name that begins with "CARAVAN_RPC_" tell a process how it listens and how it reaches wagons, so nothing else is delivered under them; ` + at.rule()}
	if names == 1 {
		a.fixes = at.renamed()
	}
	c.raise(diag.SettingsCollision, "", Subject{Kind: kind, ID: id, Part: part}, value(at.pointer), fmt.Sprintf("%s would be delivered under %s", thing, told), a)
}

// suffixOf is what the name of a wagon comes to in the names of the settings about it: its
// words in capital letters, joined by "_".
func suffixOf(wagon string) string { return naming.UpperSnake(kebab(wagon)) }

// suffixesOfWagons: the wagons that one process knows, since its code provides or calls
// them, have settings under names of their own. The finding is at the later wagon.
func suffixesOfWagons(c *check) {
	if !c.work.take(len(c.facts.wagonIDs)) {
		return
	}
	alike := map[string][]string{}
	for _, id := range c.facts.wagonIDs {
		suffix := suffixOf(id)
		alike[suffix] = append(alike[suffix], id)
	}
	for _, suffix := range sortedKeys(alike) {
		if len(alike[suffix]) < 2 {
			continue
		}
		known := knownBy{of: map[string]string{}}
		for _, id := range alike[suffix] {
			w := c.d.Seams[id]
			if !c.work.take(1 + len(w.Callers)) {
				return
			}
			other, entry := known.add(id, c.entriesOf(id), w.Callers == nil, c.facts.entryIDs)
			if other == "" {
				continue
			}
			p := key(at("seams", id))
			c.raise(diag.SettingsCollision, "", Subject{Kind: OfWagon, ID: id, Part: "suffix"}, p,
				fmt.Sprintf("%s provides or calls both %s and %s, and the settings about the two would have the same names", c.words.the(OfEntry, entry), c.words.the(OfWagon, other), c.words.the(OfWagon, id)),
				advice{rule: `the settings about a wagon have its name in capital letters, with "_" between its words, so two wagons that one entry provides or calls have names that differ in more than the case of their letters; rename one of them, here and in the code`})
		}
	}
}

// entriesOf returns the entries that a wagon names and that are there: its provider, and
// the callers that it lists.
func (c *check) entriesOf(wagon string) []string {
	var out []string
	if provider, ok := c.facts.wagons[wagon].Provider.Get(); ok {
		out = append(out, provider)
	}
	for _, caller := range c.d.Seams[wagon].Callers {
		if _, ok := c.facts.entries[caller]; ok {
			out = append(out, caller)
		}
	}
	return out
}

// knownBy has the first wagon that each entry knows, of some that are alike.
type knownBy struct {
	of map[string]string
	// all is the first wagon that every entry calls, and first the first that any entry
	// knows, with that entry.
	all, first, entry string
}

// add notes who knows a wagon, and returns one before it that an entry knows too, with the
// entry. With every, all entries call it.
func (k *knownBy) add(wagon string, entries []string, every bool, all []string) (other, entry string) {
	if every && len(all) > 0 {
		entries = append(entries, all[0])
	}
	switch {
	case every && k.first != "":
		other, entry = k.first, k.entry
	case k.all != "" && len(entries) > 0:
		other, entry = k.all, entries[0]
	}
	for _, e := range entries {
		if before, ok := k.of[e]; !ok {
			k.of[e] = wagon
		} else if other == "" && before != wagon {
			other, entry = before, e
		}
		if k.first == "" {
			k.first, k.entry = wagon, e
		}
	}
	if every && k.all == "" {
		k.all = wagon
	}
	return other, entry
}
