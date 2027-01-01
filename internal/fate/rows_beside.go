package fate

import (
	"slices"

	"github.com/paulxiep/caravan/internal/diag"
)

// A local bucket beside something managed is given other settings than the old format gave it:
// a client of the cloud provider would have read the ones of the local engine.

// engineRegion is the region of the local bucket engine, which the old format gave every entry
// with a local bucket.
const engineRegion = "us-east-1"

// besideFacts are the entries with a local bucket beside something managed on one target, each
// with the zones of those targets, and the zones of all of them together.
type besideFacts struct {
	entries []string
	of      map[string]zoneSet
	any     zoneSet
}

// besideRowFacts are what the two rows look at: a bucket beside a queue, without credentials, and
// one beside anything.
type besideRowFacts struct{ region, keys besideFacts }

func (f *file) beside() *besideRowFacts {
	if f.besideKnown != nil {
		return f.besideKnown
	}
	z := f.zones()
	b := &besideRowFacts{besideFacts{of: map[string]zoneSet{}, any: z.none()}, besideFacts{of: map[string]zoneSet{}, any: z.none()}}
	f.besideKnown = b
	note := func(facts *besideFacts, entry string, in zoneSet) {
		if in.any() {
			facts.entries, facts.of[entry] = append(facts.entries, entry), in
			facts.any.include(in)
		}
	}
	for _, entry := range f.code().ids {
		if !f.work.take(1) {
			return b
		}
		if f.uses().types[use{entry, "bucket"}] == 0 || !f.mixOf(entry).bucket.any() {
			continue
		}
		if !f.work.take(4 * z.looks()) {
			return b
		}
		on := f.zonesWith(entry)
		note(&b.region, entry, both(on, z.plain, f.mixOf(entry).bucket, f.mixOf(entry).queue))
		note(&b.keys, entry, both(on, f.mixOf(entry).bucket, f.besideOf(entry).managed).without(z.cloud))
	}
	return b
}

// pairsBeside are the pairs of a target and an entry on it, by one of those facts. in says on
// which targets the row looks.
func pairsBeside(facts func(*besideRowFacts) *besideFacts, in condition) *pairs {
	return &pairs{
		target: condition{in.name, func(f *file, p place) bool {
			// A target with no runtime, or with one that is none, is not taken for a compose file here.
			return runtimeOf(mapOf(p.value)) == compose && in.met(f, p) && f.isIn(facts(f.beside()).any, p.key)
		}},
		entries: func(f *file) []string { return slices.Clone(facts(f.beside()).entries) },
		skips:   func(f *file, p place, entry string) bool { return !f.isIn(facts(f.beside()).of[entry], p.key) },
		// Targets that are alike otherwise can list different entries.
		listed: func(p place) (map[string]any, bool) {
			entries, states := mapOf(p.value)["entries"]
			return mapOf(entries), states
		},
	}
}

// isIn says whether a target is in one of some zones.
func (f *file) isIn(z zoneSet, target string) bool {
	zone, there := f.zones().of[target]
	return there && z != nil && z.has(zone)
}

var besideRows = []row{
	{
		id: "bucket-region", at: "/targets/*", about: aboutValue, code: diag.FateDefaultChanged,
		message: `"AWS_REGION" of {} is now the region of this target, where one is stated, and no longer "us-east-1": the entry uses a local bucket beside a managed queue`,
		rule:    `an entry with a local bucket and a managed queue gets the region of the target, or that of whoever runs the compose file where the target states none`,
		when:    condition{`the target is docker-compose without "creds_passthrough", its "region" is not "us-east-1", and an entry on it uses a bucket that is local there and a queue that is managed there`, nil},
		pairs: pairsBeside(func(b *besideRowFacts) *besideFacts { return &b.region }, condition{`the target is docker-compose without "creds_passthrough", and its "region" is not "us-east-1"`, func(f *file, p place) bool {
			return mapOf(p.value)["region"] != engineRegion
		}}),
		advise: adviseRegion,
	},
	{
		id: "bucket-keys", at: "/targets/*", about: aboutValue, code: diag.FateDefaultChanged,
		message: `Caravan no longer supplies the local bucket's access keys to {}, because it also uses a managed resource`,
		rule:    `an entry gets the access keys of a local bucket only where all resources that it uses are local`,
		when:    condition{`the target is docker-compose, and an entry on it uses a bucket that is local there and a resource that is managed there`, nil},
		pairs:   pairsBeside(func(b *besideRowFacts) *besideFacts { return &b.keys }, condition{name: `the target is docker-compose`}),
		advise: func(f *file, h hit) advice {
			return tell("if your code connects to the local engine directly, configure that client separately; no edit of the definition restores these two settings for this entry")
		},
	},
}

// adviseRegion offers the region that the entries had only where it overwrites nothing, and
// where no other finding asks for one.
func adviseRegion(f *file, h hit) advice {
	target := mapOf(h.value)
	switch {
	case !isEmpty(target["region"]):
		return tell(`a managed queue needs the region that it is in, so nothing has to change here where that is the one that this target states`)
	case mapOf(target["backend"]) != nil:
		return tell(`this target states no region, so Caravan gives the entry none; state the region that the managed queue is in, which the "backend" of the target needs as well`)
	}
	a := do(offering(`state "us-east-1" as the "region" of this target`, set(h.pointer()+at("region"), engineRegion)))
	a.after = phraseOf(` to keep what the entry got, since Caravan gives it no region now; a queue in another region needs that region here instead, and "region" can stay out where whoever runs the compose file supplies "AWS_REGION"`)
	return a
}

// losesKeys says whether an entry has a local bucket beside something managed on a target,
// whether the target lists it or not.
func (f *file) losesKeys(entry, target string) bool {
	return f.isIn(both(f.mixOf(entry).bucket, f.besideOf(entry).managed), target)
}
