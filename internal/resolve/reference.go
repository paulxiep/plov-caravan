package resolve

import (
	"maps"
	"slices"

	"github.com/paulxiep/caravan/definition"
	"github.com/paulxiep/caravan/internal/diag"
)

// Read access to the tables, for the public reference of the format, so that the
// reference cannot say something else than what is done. Everything returned is a
// copy.

// TypeReference is what a type of resource has.
type TypeReference struct {
	Type definition.ResourceType
	// Variants are the engines that "variant" can name. The first is the default.
	Variants        []definition.Variant
	LocalEngineOnly bool
	Accesses        []definition.Access
	// Keys are the keys that belong to some types only, and to this one.
	Keys []string
}

// ReferenceTypes returns the types of resources, in the order in which they are told.
func ReferenceTypes() []TypeReference {
	var out []TypeReference
	for _, t := range types {
		r := TypeReference{Type: t, Variants: slices.Clone(variants[t]), LocalEngineOnly: localEngineOnly[t], Accesses: slices.Clone(accesses[t])}
		for _, k := range typedKeys {
			if slices.Contains(k.types, t) {
				r.Keys = append(r.Keys, k.key)
			}
		}
		out = append(out, r)
	}
	return out
}

// PlacementReference is where a kind of target can place an entry and a wagon.
type PlacementReference struct {
	Runtime definition.Runtime
	Entries []definition.EntryPlacement
	Wagons  []definition.WagonPlacement
}

// ReferencePlacements returns the kinds of target, sorted.
func ReferencePlacements() []PlacementReference {
	var out []PlacementReference
	for _, runtime := range slices.Sorted(maps.Keys(placements)) {
		p := placements[runtime]
		out = append(out, PlacementReference{Runtime: runtime, Entries: slices.Clone(p.entries), Wagons: slices.Clone(p.wagons)})
	}
	return out
}

// LanguageReference is what the SDK of a language can do beyond what every SDK does.
type LanguageReference struct {
	Language                                 string
	RunsApart, ServesFunction, CallsFunction bool
}

// ReferenceLanguages returns the languages that have an SDK.
func ReferenceLanguages() []LanguageReference {
	var out []LanguageReference
	for _, l := range sdkLanguages {
		s := sdks[l]
		out = append(out, LanguageReference{Language: l, RunsApart: s.runsApart, ServesFunction: s.servesFunction, CallsFunction: s.callsFunction})
	}
	return out
}

// The ways in which a resource comes to be on a target.
const (
	ReferenceLocal    = "local"
	ReferenceCreated  = "created"
	ReferenceSupplied = "supplied"
)

// ReferenceMode returns how a resource comes to be on a kind of target, by the same function that
// decides it for a definition, and nothing where the target cannot have it.
func ReferenceMode(runtime definition.Runtime, passthrough bool, composition definition.Composition) string {
	m, ok := (&TargetFacts{runtime: runtime, passthrough: passthrough}).modeOf(composition)
	if !ok {
		return ""
	}
	return modeNames[m]
}

var modeNames = map[mode]string{modeLocal: ReferenceLocal, modeProvisioned: ReferenceCreated, modeSupplied: ReferenceSupplied}

// Where the value of a detail comes from.
const (
	ReferenceFromResource = "resource"
	ReferenceFromCaller   = "caller"
	ReferenceFromRegion   = "region"
)

// DeliveryReference is one detail that a mode delivers.
type DeliveryReference struct {
	Detail, From string
	// AmongLocal says that only a unit whose resources are all local gets it.
	AmongLocal bool
}

// ProvisionReference is one row of the table of modes.
type ProvisionReference struct {
	Type definition.ResourceType
	Mode string
	// Engines are those that "variant" can choose from. With none the engine is Managed.
	Engines []definition.Variant
	Managed string
	Details []DeliveryReference
}

// ReferenceProvisions returns the table of modes, by type and then by mode.
func ReferenceProvisions() []ProvisionReference {
	froms := map[comesFrom]string{fromOutput: ReferenceFromResource, fromCaller: ReferenceFromCaller, fromRegion: ReferenceFromRegion}
	var out []ProvisionReference
	for _, t := range types {
		for _, m := range slices.Sorted(maps.Keys(modes[t])) {
			row := modes[t][m]
			r := ProvisionReference{Type: t, Mode: modeNames[m], Engines: slices.Clone(row.engines), Managed: row.managed}
			for _, d := range row.details {
				r.Details = append(r.Details, DeliveryReference{Detail: d.detail, From: froms[d.from], AmongLocal: d.amongLocal})
			}
			out = append(out, r)
		}
	}
	return out
}

// RefusalReference is one row of the table of what is refused.
type RefusalReference struct {
	Code diag.Code
	// On is the kind of target that refuses it. When empty, each does.
	On definition.Runtime
	// Wagons are the placements of a wagon that the row asks about, if it is about one.
	Wagons []definition.WagonPlacement
}

// ReferenceRefusals returns the rows of the table, in its order.
func ReferenceRefusals() []RefusalReference {
	var out []RefusalReference
	for _, r := range rows {
		out = append(out, RefusalReference{Code: r.code, On: r.on, Wagons: slices.Clone(r.places)})
	}
	return out
}

// ReferenceUnapplied returns the keys of a resource that no target applies yet, in the order in
// which they are looked at.
func ReferenceUnapplied() []string {
	var out []string
	for _, k := range asked {
		out = append(out, k.key)
	}
	return out
}

// ReferenceEngineRegion is the region of the local bucket engine, which is always the same.
const ReferenceEngineRegion = engineRegion

// ReferencePeersSetting is the setting that has how a process reaches the wagons that it calls.
const ReferencePeersSetting = peersSetting
