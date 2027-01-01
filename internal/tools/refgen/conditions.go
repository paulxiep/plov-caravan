package main

import (
	"fmt"
	"slices"
	"strings"

	"github.com/paulxiep/caravan/definition"
	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/naming"
	"github.com/paulxiep/caravan/internal/resolve"
)

// What is told here is how the resolver decides, in words. The resolver is code and not a table, so
// conditions_test.go asks it about a definition on each side of each condition.

// link names a heading of the reference.
func link(title string) string {
	return "[" + title + "](#" + strings.ReplaceAll(strings.ToLower(title), " ", "-") + ")"
}

// notes add to what the schema says of a key. The schema says what the format takes, and these
// what holds of it today. A key that the schema does not have is an error.
func notes() map[string]string {
	out := map[string]string{
		"resources.*.composition": "A target can override it, see " + link("How a resource is provided") + ".",
		"resources.*.variant":     "A target can override it, see " + link("How a resource is provided") + ". One that no target runs is refused, see " + link("What is refused today") + ".",
		"targets.*.backend":       "Some targets have to state it today, see " + link("What a target has to state") + ".",
		"targets.*.region":        "Some targets have to state it, see " + link("What a target has to state") + ".",
	}
	for _, key := range resolve.ReferenceUnapplied() {
		out["resources.*."+key] = "No target applies it yet, see " + link("What is refused today") + "."
	}
	return out
}

func needsPart(p *page) {
	p.heading(3, "What a target has to state")
	p.para("The schema leaves these keys optional, and `caravan validate` asks for them by the kind of target.")
	passing := code("docker-compose") + " with " + code("creds_passthrough")
	p.table([]string{"Key", "Needed on", "Can be left out on"}, [][]string{
		{code("region"), code("aws") + "; " + passing + "; " + code("docker-compose") + " with a " + code("backend"), code("docker-compose") + " with neither"},
		{code("backend"), code("aws") + "; " + passing + ". The format takes its absence as a local file, which is not supported yet", code("docker-compose") + " without " + code("creds_passthrough")},
	})
	p.para("`creds_passthrough: true` is for a `docker-compose` target on which at least one resource is `cloud-managed` and a local container gets the credentials.")
}

// precedencePart tells which of the places that can state something of a resource goes first.
func precedencePart(p *page) {
	p.para("A resource is `oss-local` or `cloud-managed` on a target. That, and its engine, are each taken from the first place that states it:")
	p.table([]string{"", "Composition", "Engine"}, [][]string{
		{"1", "the target's `composition.<id>`, as a word or as its `mode`", "the `variant` of the target's `composition.<id>`"},
		{"2", "the `composition` of the resource", "the `variant` of the resource"},
		{"3", "the target's `default_composition`", "the first engine of the type"},
		{"4", "`oss-local`", ""},
	})
	p.para("An override that has only a `variant` leaves the composition to the next places, and one that has only a `mode` leaves the engine. " +
		"A `cloud-managed` queue or bucket is the cloud provider's own: what the resource says of its engine is for local targets, and an override can give it none.")
}

// regionCases are the facts that the region of a process follows from, in words.
var regionCases = []struct {
	target, process string
	facts           naming.RegionFacts
}{
	{"`aws`", "any", naming.RegionFacts{Stated: true, Anything: true}},
	{"`docker-compose` with `creds_passthrough`", "one that gets any other setting, or serves a wagon", naming.RegionFacts{Compose: true, Passthrough: true, Stated: true, Anything: true}},
	{"`docker-compose` without it", "one with no local bucket", naming.RegionFacts{Compose: true, Anything: true}},
	{"`docker-compose` without it", "one with a local bucket, and no managed queue", naming.RegionFacts{Compose: true, Anything: true, LocalBucket: true}},
	{"`docker-compose` without it, with a `region`", "one with a local bucket and a managed queue", naming.RegionFacts{Compose: true, Stated: true, Anything: true, LocalBucket: true, ManagedQueue: true}},
	{"`docker-compose` without it, with no `region`", "one with a local bucket and a managed queue", naming.RegionFacts{Compose: true, Anything: true, LocalBucket: true, ManagedQueue: true}},
}

func regionPart(p *page) {
	p.heading(3, "Region")
	p.para("A client of the cloud provider reads its region from `%s`. It is also the name for the `region` of the only bucket of a definition.", naming.RegionSetting)
	words := map[naming.Region]string{
		naming.NoRegion: "none", naming.RegionOfTarget: "the target's `region`", naming.RegionOfCaller: "from whoever runs the target",
		naming.RegionOfEngine: code(resolve.ReferenceEngineRegion) + ", that of the local engine",
	}
	var out [][]string
	for _, c := range regionCases {
		r := naming.RegionsOf(c.facts)
		out = append(out, []string{c.target, c.process, words[r.Own], words[r.Bucket]})
	}
	p.table([]string{"Target", "Process", "`" + naming.RegionSetting + "` of its own", "The `region` of each of its buckets"}, out)
	p.para("Where a process has `%s` of its own, the region of a bucket that goes by that name adds nothing.", naming.RegionSetting)
}

func peersPart(p *page) {
	p.heading(3, "Wagons a process calls")
	p.para("`%s` says how a process reaches each wagon that it calls, by the name of the interface. "+
		"A wagon is in it for the entries that its `callers` list, and for every entry where it has no `callers`. "+
		"An entry that calls none does not get the setting. What serves a wagon gets what the provider's entry does.", resolve.ReferencePeersSetting)
	p.table([]string{"The wagon is placed", "Mode", "Address"}, [][]string{
		{"`inproc`, or not listed by the target", "`inproc`", "none"},
		{"`container`", "`http`", "the wagon's `service_name`"},
		{"`function`", "`function`", "the wagon's `service_name`"},
	})
}

// languagesThat returns the languages with an SDK that a test holds for, in words.
func languagesThat(is func(resolve.LanguageReference) bool) string {
	var out []string
	for _, l := range resolve.ReferenceLanguages() {
		if is(l) {
			out = append(out, l.Language)
		}
	}
	return codes(out, "none")
}

// refusedWhen tells when a target gives each code: on which targets, where the table cannot say it
// in one word, and when.
func refusedWhen() map[diag.Code]struct{ on, when string } {
	type told = struct{ on, when string }
	engines := func(t resolve.TypeReference) (out []string) {
		for _, v := range t.Variants {
			if !runs(resolve.ReferenceProvisions(), t.Type, v) && len(t.Variants) > 1 {
				out = append(out, string(v))
			}
		}
		return out
	}
	var notRun []string
	for _, t := range resolve.ReferenceTypes() {
		notRun = append(notRun, engines(t)...)
	}
	return map[diag.Code]told{
		diag.TargetExternal:            {"", "an entry that the target lists, or a wagon, is placed `external`"},
		diag.TargetSecretStore:         {"", "a secret has `from: store`, also when nothing uses it"},
		diag.TargetSecretNotDelivered:  {"", "an entry has a secret in its `uses`, and it is on the target or provides a wagon that the target serves apart"},
		diag.TargetAccessLevel:         {"", "an entry has an item with `access` in its `uses`, whatever the access, and it is on the target or provides a wagon that the target serves apart"},
		diag.TargetHTTPTrigger:         {"", "an entry on the target has an `http` trigger"},
		diag.TargetSingleton:           {"", "an entry on the target has `singleton: true`"},
		diag.TargetVolume:              {"", "the definition has a `volume`, also when nothing uses it"},
		diag.TargetCron:                {"", "an entry on the target has a `cron` trigger"},
		diag.TargetKV:                  {"", "the definition has a `kv`, also when nothing uses it"},
		diag.TargetQueueBatch:          {"", "a `queue` trigger of an entry on the target has a `batch` other than 1"},
		diag.TargetPythonProviderApart: {"", "the language of the wagon's provider is `python`"},
		diag.TargetProviderApart: {"", "the language of the wagon's provider is one of " +
			languagesThat(func(l resolve.LanguageReference) bool { return !l.RunsApart && l.Language != "python" })},
		diag.TargetFunctionProvider: {"", "the language of the wagon's provider is one of " +
			languagesThat(func(l resolve.LanguageReference) bool { return !l.ServesFunction })},
		diag.TargetAcrossCodeSets: {"", "a caller of the wagon has other code than its provider, also one that is not on the target: " +
			"two entries have the same code only when both state the same `path`. Or the wagon states `interface`, and every caller has the provider's code and an SDK"},
		diag.TargetProviderNoSDK: {"", "the language of the wagon's provider has no SDK"},
		diag.TargetFunctionCaller: {"", "the language of a caller whose code runs on the target is one of " +
			languagesThat(func(l resolve.LanguageReference) bool { return !l.CallsFunction })},
		diag.TargetCallerNoSDK: {"", "the language of a caller whose code runs on the target has no SDK"},
		diag.TargetLocalEngine: {"", "a resource is `oss-local` there, as it is when nothing says otherwise, also when nothing uses it. A `kv` and a `volume` have codes of their own"},
		diag.TargetNoEntry:     {"", "`entries` of the target is an empty map"},
		diag.TargetSelectorConflict: {"", fmt.Sprintf("one process uses two queues, or two buckets, that need different values of `%s` or `%s`, such as a local and a managed one",
			naming.Selector(string(definition.ResourceQueue)), naming.Selector(string(definition.ResourceBucket)))},
		diag.TargetResourceProperty: {"", "a resource, used or not, has " + unapplied() + "; or its engine on the target is one that no target runs: " + codes(notRun, "none")},
		diag.TargetStateBackend:     {"`aws`; `docker-compose` with `creds_passthrough`", "the target states no `backend`"},
	}
}

// unapplied tells the keys of a resource that no target applies, with the values that ask for
// nothing and are not refused.
func unapplied() string {
	var out []string
	for _, key := range resolve.ReferenceUnapplied() {
		switch key {
		case "extensions":
			out = append(out, "`extensions` with at least one item")
		case "public_read":
			out = append(out, "`public_read: true`")
		default:
			out = append(out, code(key))
		}
	}
	return strings.Join(slices.Concat([]string{strings.Join(out[:len(out)-1], ", ")}, out[len(out)-1:]), " or ")
}
