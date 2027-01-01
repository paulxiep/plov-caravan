package resolve

import (
	"slices"

	"github.com/paulxiep/caravan/definition"
	"github.com/paulxiep/caravan/internal/naming"
)

// mode is how a resource comes to be on a target.
type mode uint8

const (
	// modeLocal is an engine that the target runs beside the entries.
	modeLocal mode = iota + 1
	// modeProvisioned is a service of the cloud provider that Caravan creates.
	modeProvisioned
	// modeSupplied is one that whoever runs the target has, and gives the values of.
	modeSupplied
)

// modeOf returns the mode of a resource, and false for a local one on a target that runs
// no engine.
func (t *TargetFacts) modeOf(composition definition.Composition) (mode, bool) {
	compose := t.runtime == definition.RuntimeDockerCompose
	switch {
	case composition == definition.CompositionLocal:
		return modeLocal, compose
	case compose && !t.passthrough:
		return modeSupplied, true
	}
	return modeProvisioned, true
}

// comesFrom says where the value of a detail comes from.
type comesFrom uint8

const (
	fromOutput comesFrom = iota + 1 // of the resource, once it is there
	fromCaller                      // whoever runs the target
	fromRegion                      // the region that the unit is given, see naming.RegionsOf
)

// delivery is one detail that a mode delivers.
type delivery struct {
	detail string
	from   comesFrom
	// amongLocal says that only a unit gets it whose resources are all local. The keys of
	// the local bucket engine go by the names that a client of the cloud provider reads
	// its own from, and would keep it from what is managed.
	amongLocal bool
}

// provided is one row of the table: what a resource of a type is in a mode.
type provided struct {
	// engines are those that "variant" can choose from. With none the engine is the
	// managed one, whatever "variant" says.
	engines []definition.Variant
	managed string
	details []delivery
}

// modes is the table of what each type is in each mode. What is not here Caravan has no
// way to provide. Nothing else decides where a setting comes from. The names of the
// settings, which of them are secret and what a selector holds are data of their own, see
// the package naming.
var modes = map[definition.ResourceType]map[mode]provided{
	definition.ResourceBucket: {
		modeLocal: {engines: []definition.Variant{definition.VariantMinIO}, details: []delivery{
			{detail: "bucket", from: fromOutput}, {detail: "endpoint", from: fromOutput}, {detail: "region", from: fromRegion},
			{detail: "access_key_id", from: fromOutput, amongLocal: true}, {detail: "secret_access_key", from: fromOutput, amongLocal: true}}},
		modeProvisioned: {managed: "s3", details: []delivery{{detail: "bucket", from: fromOutput}, {detail: "region", from: fromRegion}}},
		modeSupplied:    {managed: "s3", details: allFrom(fromCaller, "bucket")},
	},
	definition.ResourceQueue: {
		modeLocal:       {engines: []definition.Variant{definition.VariantRedisStreams, definition.VariantRabbitMQ}, details: allFrom(fromOutput, "url")},
		modeProvisioned: {managed: "sqs", details: allFrom(fromOutput, "url")},
		modeSupplied:    {managed: "sqs", details: allFrom(fromCaller, "url")},
	},
	definition.ResourceSQL:    alike([]definition.Variant{definition.VariantPostgres}, "url", "host", "port", "database", "user", "password"),
	definition.ResourceCache:  alike([]definition.Variant{definition.VariantRedis}, "url"),
	definition.ResourceSearch: alike([]definition.Variant{definition.VariantOpenSearch}, "url"),
}

func allFrom(from comesFrom, details ...string) []delivery {
	var out []delivery
	for _, d := range details {
		out = append(out, delivery{detail: d, from: from})
	}
	return out
}

// alike are the rows of a type that has the same engines and details in every mode.
func alike(engines []definition.Variant, details ...string) map[mode]provided {
	return map[mode]provided{
		modeLocal:       {engines: engines, details: allFrom(fromOutput, details...)},
		modeProvisioned: {engines: engines, details: allFrom(fromOutput, details...)},
		modeSupplied:    {engines: engines, details: allFrom(fromCaller, details...)},
	}
}

// provision is how one resource is provided on a target. It has a mode only where the
// table has a row for it.
type provision struct {
	mode        mode
	row         provided
	engine      string
	composition definition.Composition
	// selector is what the setting holds that tells a process its engine, or nil for a type
	// that has no such setting.
	selector *string
}

// provisionOf looks a resource up in the table, and returns what the target lacks for it.
// With neither, its engine is not settled.
func (t *TargetFacts) provisionOf(resource string) (provision, []lackKind) {
	kind := t.shared.resources[resource].Type
	rows, ok := modes[kind]
	if !ok {
		return provision{}, []lackKind{lacksType}
	}
	composition, _ := t.Composition(resource).Get()
	var lacks []lackKind
	m, ok := t.modeOf(composition)
	if !ok {
		lacks = append(lacks, lacksLocalEngine)
	}
	row := rows[m]
	engine := row.managed
	if len(row.engines) > 0 {
		variant, settled := t.Variant(resource).Get()
		if !settled {
			return provision{}, lacks
		}
		if !slices.Contains(row.engines, variant) {
			lacks = append(lacks, lacksEngine)
		}
		engine = string(variant)
	}
	if len(lacks) > 0 {
		return provision{}, lacks
	}
	p := provision{mode: m, row: row, engine: engine, composition: composition}
	if value, ok := naming.SelectorValue(string(kind), engine); ok {
		p.selector = &value
	}
	return p, nil
}
