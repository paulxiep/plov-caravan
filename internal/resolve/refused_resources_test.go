package resolve

import (
	"slices"
	"strings"
	"testing"
)

// unused is a resource beside an entry that does not use it.
func unused(resource, target string) string {
	return "entries: {web: {}}\nresources: {it: {" + resource + "}}\n" + onOne(target)
}

// A resource is refused whether or not anything uses it, once for each key.
func TestRefusedResources(t *testing.T) {
	const noEngine = "lacks resource it: no local engine"
	onKey := func(key string) []string { return []string{onT1.localEngine("it", key)} }
	kv := []string{onT1.noType("kv", "it")}
	backend := []string{onT1.backend()}
	judgeRefused(t, []refusedCase{
		{
			name:   "a local engine that nothing uses, beside a target that has one",
			text:   "entries: {web: {}}\nresources: {it: {type: cache}}\ntargets: {t: {" + onAWS + "}, here: {" + onPlain + "}}\n",
			want:   onKey("/resources/it"),
			states: map[string]string{"t": noEngine, "here": "usable"},
		},
		{name: "the same engine, used", text: usesOne("cache", "") + onOne(onAWS), want: onKey("/resources/it"), states: onT(noEngine)},
		{name: "local by the target", text: unused("type: cache", onAWS+", default_composition: oss-local"), want: onKey("/targets/t/default_composition")},
		{name: "local by its own key", text: unused("type: cache, composition: oss-local", onAWS+onManaged), want: onKey("/resources/it/composition")},
		{name: "local by the override", text: unused("type: cache", onAWS+onManaged+", composition: {it: oss-local}"), want: onKey("/targets/t/composition/it")},
		{name: "local by the mode of the override", text: unused("type: queue", onAWS+onManaged+", composition: {it: {mode: oss-local, variant: rabbitmq}}"), want: onKey("/targets/t/composition/it/mode")},

		{name: "two properties of a queue", text: unused("type: queue, retention: 4d, max_message_bytes: 1024", onPlain), want: []string{onT1.property("it", "retention"), onT1.property("it", "max_message_bytes")}},
		{name: "two properties of a database", text: unused("type: db.sql, version: '16', extensions: [vector]", onAWS+onManaged), want: []string{onT1.property("it", "version"), onT1.property("it", "extensions")}},
		{name: "a property of what someone supplies", text: unused("type: queue, retention: 4d", onPlain+onManaged), want: []string{onT1.property("it", "retention")}},
		{name: "a public bucket", text: unused("type: bucket, public_read: true", onPlain), want: []string{onT1.property("it", "public_read")}, states: onT("built")},
		{name: "a private bucket", text: unused("type: bucket, public_read: false", onPlain), states: onT("usable")},
		{name: "no extension", text: unused("type: db.sql, extensions: []", onPlain), states: onT("usable")},

		// A type that no target has is not told to be managed.
		{name: "a local kv on aws", text: unused("type: kv", onAWS), want: kv, noEdit: kv},
		{name: "a managed kv on aws", text: unused("type: kv", onAWS+onManaged), want: kv, noEdit: kv},
		{name: "a kv that is used", text: usesOne("kv", "") + onOne(onPlain), want: kv, noEdit: kv},
		{name: "a volume on aws", text: unused("type: volume, size_gib: 1", onAWS), want: []string{onT1.noType("volume", "it")}},

		{name: "no backend on aws", text: "entries: {web: {}}\n" + onOne("runtime: aws, region: eu-west-1"), want: backend, states: onT("built")},
		{name: "no backend with passed credentials", text: unused("type: queue", onStated+", creds_passthrough: true"+onManaged), want: backend, states: onT("built")},
		{name: "no backend where nothing is created", text: unused("type: queue", onStated+onManaged), states: onT("usable")},
	})
}

// The engine in effect is refused where it was decided.
func TestRefusedEngineInEffect(t *testing.T) {
	const lacks = "lacks resource db: no such engine"
	const first, second = refusedOn("first"), refusedOn("second")
	database := func(variant, override string) string {
		return "entries: {web: {uses: [db]}}\nresources: {db: {type: db.sql, variant: " + variant + "}}\n" +
			onBoth(onPlain, ", composition: {db: {variant: "+override+"}}", "")
	}
	judgeRefused(t, []refusedCase{
		{name: "mysql in both places", text: database("mysql", "mysql"), want: []string{first.overridden("db"), second.property("db", "variant")}, states: statesOf(lacks, lacks)},
		{name: "postgres over mysql", text: database("mysql", "postgres"), want: []string{second.property("db", "variant")}, states: statesOf("usable", lacks)},
		{name: "mysql over postgres", text: database("postgres", "mysql"), want: []string{first.overridden("db")}, states: statesOf(lacks, "usable")},
		{name: "postgres", text: database("postgres", "postgres"), states: statesOf("usable", "usable")},
	})
}

func TestRefusedEntriesOfTargets(t *testing.T) {
	web := func(keys, target string) string { return "entries: {web: {" + keys + "}}\n" + onOne(target) }
	http, singleton := []string{onT1.http("web", 0)}, []string{onT1.singleton("web")}
	const ofHTTP, one = "triggers: [{http: {}}]", "singleton: true"
	// The code of web runs as a serving side on a target that leaves web out.
	side := "entries: {web: {path: app, language: rust, singleton: true, triggers: [{http: {}}]}, cli: {path: app, language: rust}}\n" +
		"seams: {Billing: {provider: web, callers: [cli]}}\n" + onOne(onAWS+", seams: {Billing: container}, entries: {cli: container}")
	judgeRefused(t, []refusedCase{
		{name: "no entry on aws", text: web("", onAWS+", entries: {}"), want: []string{onT1.noEntry()}, states: onT("built")},
		{name: "no entry and a serving side on aws", text: providedBy("rust", onAWS+", seams: {Billing: container}, entries: {}"), want: []string{onT1.noEntry()}},
		{name: "no entry on a compose target", text: web("", onPlain+", entries: {}"), states: onT("usable")},
		{name: "every entry on aws", text: web("", onAWS), states: onT("usable")},
		{name: "an http trigger on aws", text: web(ofHTTP, onAWS), want: http, noEdit: http, states: onT("built")},
		{name: "an http trigger on a compose target", text: web(ofHTTP, onPlain), states: onT("usable")},
		{name: "a singleton on aws", text: web(one, onAWS), want: singleton, noEdit: singleton, states: onT("built")},
		{name: "a singleton on a compose target", text: web(one, onPlain), states: onT("usable")},
		{name: "no singleton on aws", text: web("singleton: false", onAWS), states: onT("usable")},
		{name: "both, where only the serving side runs", text: side, states: onT("usable")},
	})
}

// What is asked for on an entry is refused where the target has the entry, and what breaks
// a rule is found either way.
func TestRefusedEntriesThatTargetsLeaveOut(t *testing.T) {
	text := func(held bool, target string) string {
		entries := "other: container"
		if held {
			entries += ", web: container"
		}
		return "entries: {other: {}, web: {triggers: [{cron: {schedule: '0 9 * * 1', path: /daily}}, {queue: {from: jobs, batch: 100}}], uses: [{resource: it, access: read}]}}\n" +
			"resources: {jobs: {type: queue}, it: {type: bucket}}\n" + onOne(target+", entries: {"+entries+"}")
	}
	faulty := strings.NewReplacer("access: read", "access: producer", "'0 9 * * 1'", "'61 9 * * 1', timezone: Mars")
	faults := []string{
		notOfType("producer"),
		wrote("definition.cron-schedule", "", OfTrigger, "web", "cron /daily", "/entries/web/triggers/0/cron/schedule"),
		wrote("definition.cron-timezone", "", OfTrigger, "web", "cron /daily", "/entries/web/triggers/0/cron/timezone"),
	}
	cron := onT1.cron("web", 0, "/daily")
	refused := func(access string) []string {
		return []string{cron, onT1.batch("web", 1, "jobs"), onT1.access("web", 0, "it "+access)}
	}
	var cases []refusedCase
	for _, on := range []struct{ name, target string }{{"compose", onPlain}, {"aws", onAWS + onManaged}} {
		cases = append(cases,
			refusedCase{name: "left out of " + on.name, text: text(false, on.target), states: onT("usable")},
			refusedCase{name: "held by " + on.name, text: text(true, on.target), want: refused("read"), noEdit: []string{cron}, states: onT("built")},
			refusedCase{name: "faults left out of " + on.name, text: faulty.Replace(text(false, on.target)), want: faults},
			refusedCase{name: "faults held by " + on.name, text: faulty.Replace(text(true, on.target)), want: slices.Concat(faults, refused("producer"))})
	}
	for name, entries := range map[string]string{"left out": "other: container", "held": "other: container, web: container"} {
		cases = append(cases, refusedCase{
			name: "a resource of an entry " + name,
			text: "entries: {other: {}, web: {uses: [it]}}\nresources: {it: {type: queue, retention: 4d}}\n" + onOne(onPlain+", entries: {"+entries+"}"),
			want: []string{onT1.property("it", "retention")},
		})
	}
	judgeRefused(t, cases)
}

// What is refused of an entry that is also placed external is told beside it.
func TestRefusedBesideExternal(t *testing.T) {
	text := func(trigger, placement string) string {
		return "entries: {web: {" + trigger + "}}\n" + onOne(onPlain+", entries: {web: "+placement+"}")
	}
	const daily = "triggers: [{cron: {schedule: '0 9 * * 1', path: /daily}}]"
	external, cron := onT1.externalEntry("web"), onT1.cron("web", 0, "/daily")
	judgeRefused(t, []refusedCase{
		{name: "neither", text: text("", "container"), states: onT("usable")},
		{name: "external", text: text("", "external"), want: []string{external}, states: onT("built")},
		{name: "refused", text: text(daily, "container"), want: []string{cron}, states: onT("built")},
		{name: "both", text: text(daily, "external"), want: []string{external, cron}, states: onT("built")},
	})
}
