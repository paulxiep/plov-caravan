package resolve

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

// givenState says what a call has for a target: "usable", "built" for a result that
// cannot be used, "lacks" and what where something has no way to be provided, and "none"
// where a fact is not settled.
func givenState(r Result, target string) string {
	_, usable := r.Resolved(target)
	switch {
	case usable && r.built[target] == nil:
		return "usable and not built"
	case usable:
		return "usable"
	case r.built[target] != nil:
		return "built"
	case len(r.lacks[target]) > 0:
		return "lacks " + strings.Join(givenLacks(r, target), "; ")
	}
	return "none"
}

type stateCase struct {
	name, text string
	// want has the state of each target. "not usable" leaves open whether a result is
	// built, and "a result" whether it can be used.
	want map[string]string
	// finding is one that must be there, as "code@target".
	finding string
}

func onT(state string) map[string]string { return map[string]string{"t": state} }

var stateCases = []stateCase{
	// Errors, and who has them.
	{name: "no fault", text: "entries: {web: {uses: [jobs]}}\nresources: {jobs: {type: queue}}\n" + onOne(onPlain), want: onT("usable")},
	{
		name:    "a warning alone",
		text:    "entries: {web: {language: kotlin}}\nseams: {Billing: {callers: []}}\n" + onOne(onPlain),
		want:    onT("usable"),
		finding: "definition.language-no-sdk@",
	},
	{
		name:    "an error of one target, beside one with none",
		text:    "entries: {web: {}}\ntargets: {bad: {" + onPlain + ", composition: {nothing: oss-local}}, good: {" + onPlain + "}}\n",
		want:    map[string]string{"bad": "built", "good": "usable"},
		finding: "definition.unknown-reference@bad",
	},
	{
		name:    "credentials for nothing, on one target",
		text:    "entries: {web: {uses: [jobs]}}\nresources: {jobs: {type: queue}}\ntargets: {bad: {" + onStated + ", creds_passthrough: true}, good: {" + onStated + "}}\n",
		want:    map[string]string{"bad": "built", "good": "usable"},
		finding: "definition.passthrough-invalid@bad",
	},
	{
		name:    "an error of the definition",
		text:    "default_target: nowhere\nentries: {web: {}}\ntargets: {first: {" + onPlain + "}, second: {" + onPlain + "}}\n",
		want:    map[string]string{"first": "built", "second": "built"},
		finding: "definition.unknown-target@",
	},
	{
		name: "the same with a target that is there",
		text: "default_target: first\nentries: {web: {}}\ntargets: {first: {" + onPlain + "}, second: {" + onPlain + "}}\n",
		want: map[string]string{"first": "usable", "second": "usable"},
	},

	// Facts that a failed rule leaves open.
	{
		name:    "a bucket in no region, beside one in a region",
		text:    "entries: {web: {uses: [files]}}\nresources: {files: {type: bucket, composition: cloud-managed}}\ntargets: {bad: {runtime: aws}, good: {" + onAWS + "}}\n",
		want:    map[string]string{"bad": "none", "good": "usable"},
		finding: "definition.region-required@bad",
	},
	{
		name:    "a wagon whose provider is no entry",
		text:    "entries: {web: {}}\nseams: {Billing: {provider: nobody}}\ntargets: {first: {" + onPlain + "}, second: {" + onPlain + "}}\n",
		want:    map[string]string{"first": "none", "second": "none"},
		finding: "definition.unknown-reference@",
	},
	{
		name:    "an engine that the type does not have",
		text:    "entries: {web: {uses: [jobs]}}\nresources: {jobs: {type: queue, variant: minio}}\n" + onOne(onPlain),
		want:    onT("none"),
		finding: "definition.variant-not-legal@",
	},
	{
		name:    "a placement that the target does not have",
		text:    "entries: {web: {}}\nseams: {Billing: {}}\n" + onOne(onPlain+", seams: {Billing: function}"),
		want:    onT("none"),
		finding: "definition.placement-not-legal@t",
	},
	{
		name:    "a use of nothing",
		text:    "entries: {web: {uses: [nothing]}}\n" + onOne(onPlain),
		want:    onT("not usable"),
		finding: "definition.unknown-reference@",
	},
	{
		name:    "a local engine named for a managed queue",
		text:    "entries: {web: {uses: [jobs]}}\nresources: {jobs: {type: queue}}\n" + onOne(onPlain+", composition: {jobs: {mode: cloud-managed, variant: rabbitmq}}"),
		want:    onT("not usable"),
		finding: "definition.variant-not-legal@t",
	},

	// What a target has no way to provide. A resource is described whether it is used or not.
	{name: "a local engine on aws", text: "entries: {web: {uses: [jobs]}}\nresources: {jobs: {type: queue}}\n" + onOne(onAWS), want: onT("lacks resource jobs: no local engine")},
	{name: "a local engine on aws, not used", text: "entries: {web: {}}\nresources: {jobs: {type: queue}}\n" + onOne(onAWS), want: onT("lacks resource jobs: no local engine")},
	{name: "the same managed", text: "entries: {web: {uses: [jobs]}}\nresources: {jobs: {type: queue}}\n" + onOne(onAWS+onManaged), want: onT("usable")},
	{name: "a key-value store", text: "entries: {web: {uses: [flags]}}\nresources: {flags: {type: kv}}\n" + onOne(onPlain), want: onT("lacks resource flags: no such type")},
	{name: "a key-value store, not used", text: "entries: {web: {}}\nresources: {flags: {type: kv}}\n" + onOne(onPlain), want: onT("lacks resource flags: no such type")},
	{name: "a key-value store on aws, managed", text: "entries: {web: {}}\nresources: {flags: {type: kv}}\n" + onOne(onAWS+onManaged), want: onT("lacks resource flags: no such type")},
	// A managed one would not exist either, so the type is what is missing.
	{name: "a key-value store on aws, local", text: "entries: {web: {}}\nresources: {flags: {type: kv}}\n" + onOne(onAWS), want: onT("lacks resource flags: no such type")},
	{name: "a cache in its place", text: "entries: {web: {uses: [flags]}}\nresources: {flags: {type: cache}}\n" + onOne(onPlain), want: onT("usable")},
	{name: "a volume", text: "entries: {web: {uses: [disk]}}\nresources: {disk: {type: volume, size_gib: 1}}\n" + onOne(onPlain), want: onT("lacks resource disk: no such type")},
	{
		name: "two things at once",
		text: "entries: {web: {}}\nresources: {disk: {type: volume, size_gib: 1}, flags: {type: kv}}\n" + onOne(onPlain),
		want: onT("lacks resource disk: no such type; resource flags: no such type"),
	},
	{
		name: "two engines of queues in one unit",
		text: "entries: {web: {uses: [a, b]}}\nresources: {a: {type: queue}, b: {type: queue, variant: rabbitmq}}\n" + onOne(onPlain),
		want: onT("lacks entry web: two selector values"),
	},
	{
		name: "the same in the other order",
		text: "entries: {web: {uses: [b, a]}}\nresources: {a: {type: queue}, b: {type: queue, variant: rabbitmq}}\n" + onOne(onPlain),
		want: onT("lacks entry web: two selector values"),
	},
	{
		name: "the same, one by a trigger",
		text: "entries: {web: {uses: [a], triggers: [{queue: {from: b}}]}}\nresources: {a: {type: queue}, b: {type: queue, variant: rabbitmq}}\n" + onOne(onPlain),
		want: onT("lacks entry web: two selector values"),
	},
	{
		name: "a local queue and a supplied one",
		text: "entries: {web: {uses: [a, b]}}\nresources: {a: {type: queue}, b: {type: queue, composition: cloud-managed}}\n" + onOne(onPlain),
		want: onT("lacks entry web: two selector values"),
	},
	{
		name: "a local bucket and a supplied one",
		text: "entries: {web: {uses: [a, b]}}\nresources: {a: {type: bucket}, b: {type: bucket, composition: cloud-managed}}\n" + onOne(onPlain),
		want: onT("lacks entry web: two selector values"),
	},
	{
		name: "two engines in two units",
		text: "entries: {web: {uses: [a]}, worker: {uses: [b]}}\nresources: {a: {type: queue}, b: {type: queue, variant: rabbitmq}}\n" + onOne(onPlain),
		want: onT("usable"),
	},
	{
		name: "two queues of one engine",
		text: "entries: {web: {uses: [a, b]}}\nresources: {a: {type: queue, variant: rabbitmq}, b: {type: queue, variant: rabbitmq}}\n" + onOne(onPlain),
		want: onT("usable"),
	},
	{
		name: "two engines in an entry that the target leaves out",
		text: "entries: {web: {}, worker: {uses: [a, b]}}\nresources: {a: {type: queue}, b: {type: queue, variant: rabbitmq}}\n" + onOne(onPlain+", entries: {web: container}"),
		want: onT("usable"),
	},
	{name: "a wagon across, its provider off the target", text: acrossOn("caller: container", "container"), want: onT("lacks wagon Billing: no unit serves it")},
	{name: "the same, external", text: acrossOn("caller: container", "external"), want: onT("lacks wagon Billing: no unit serves it")},
	{name: "a wagon across, its provider on the target", text: acrossOn("caller: container, provider: container", "container"), want: onT("a result")},
	{
		name: "a wagon within, its provider off the target",
		text: strings.Replace(acrossOn("caller: container", "container"), "path: other", "path: app", 1), want: onT("a result"),
	},

	// A target that has no result hides nothing about anything else.
	{
		name:    "a name given twice, beside a type that is not there",
		text:    "entries: {web: {uses: [orders]}}\nresources: {orders: {type: db.sql, settings: {host: PLACE, port: PLACE}}, flags: {type: kv}}\n" + onOne(onPlain),
		want:    onT("lacks resource flags: no such type"),
		finding: "settings.collision@t",
	},

	// Names that meet leave a result to look at.
	{
		name:    "one name from two sources",
		text:    "entries: {web: {uses: [orders]}}\nresources: {orders: {type: db.sql, settings: {host: PLACE, port: PLACE}}}\n" + onOne(onPlain),
		want:    onT("built"),
		finding: "settings.collision@t",
	},
	{
		name: "two names",
		text: "entries: {web: {uses: [orders]}}\nresources: {orders: {type: db.sql, settings: {host: PLACE, port: DOOR}}}\n" + onOne(onPlain),
		want: onT("usable"),
	},
	{
		name:    "one name from two sources, on one target of two",
		text:    "entries: {web: {}, worker: {uses: [orders]}}\nresources: {orders: {type: db.sql, settings: {host: PLACE, port: PLACE}}}\ntargets: {bad: {" + onPlain + "}, good: {" + onPlain + ", entries: {web: container}}}\n",
		want:    map[string]string{"bad": "built", "good": "usable"},
		finding: "settings.collision@bad",
	},
	{
		name:    "a detail that does not exist",
		text:    "entries: {web: {uses: [orders]}}\nresources: {orders: {type: db.sql, settings: {color: PAINT}}}\n" + onOne(onPlain),
		want:    onT("built"),
		finding: "settings.unknown-detail@",
	},
	{
		name:    "two units of one name",
		text:    "entries: {billing: {language: rust}}\nseams: {Billing: {}}\n" + onOne(onAWS+", seams: {Billing: container}"),
		want:    onT("built"),
		finding: "definition.name-collision@t",
	},
}

// acrossOn is a wagon that an entry of other code calls.
func acrossOn(entries, placement string) string {
	return "entries: {caller: {path: other, language: rust}, provider: {path: app, language: rust}}\n" +
		"seams: {Billing: {provider: provider, interface: billing, callers: [caller]}}\n" +
		onOne(onPlain+", entries: {"+entries+"}, seams: {Billing: "+placement+"}")
}

func TestStateOfResults(t *testing.T) {
	for _, c := range stateCases {
		t.Run(c.name, func(t *testing.T) {
			r := givenBy(t, c.text)
			for _, target := range slices.Sorted(maps.Keys(c.want)) {
				got, want := givenState(r, target), c.want[target]
				if want == "not usable" && got != "usable" || want == "a result" && (got == "built" || got == "usable") {
					continue
				}
				if got != want {
					t.Errorf("%s is %q, not %q; the findings are %q", target, got, want, told(r.Findings))
				}
			}
			if c.finding != "" && givenCodes(r)[c.finding] != 1 {
				t.Errorf("not once %s: %q", c.finding, told(r.Findings))
			}
		})
	}
}

// What can be used is what was built.
func TestUsableIsWhatWasBuilt(t *testing.T) {
	r := givenBy(t, "entries: {web: {uses: [jobs]}}\nresources: {jobs: {type: queue}}\n"+onOne(onPlain))
	got, ok := r.Resolved("t")
	if !ok || got.Target != "t" || got.Kind != "docker-compose" || givenWhole(t, got) != givenWhole(t, gateBuilt(t, r, "t")) {
		t.Errorf("usable %v:\n%s", ok, givenWhole(t, got))
	}
}

// A result is there for a target that was selected, and for no other. One call that takes
// too much work has none.
func TestResultsOfSelection(t *testing.T) {
	d := loaded(t, head+"entries: {web: {}}\ntargets: {first: {"+onPlain+"}, second: {"+onPlain+"}}\n")
	in := Inputs{Compose: composeFor(d)}
	for _, c := range []struct {
		name          string
		r             Result
		first, second string
	}{
		{"every target", Check(d, in, EveryTarget()), "usable", "usable"},
		{"one target", Check(d, in, OneTarget("second")), "none", "usable"},
		{"no target", Check(d, in, OneTarget("third")), "none", "none"},
		{"too much work", checkWithin(d, in, EveryTarget(), 1), "none", "none"},
	} {
		if a, b := givenState(c.r, "first"), givenState(c.r, "second"); a != c.first || b != c.second {
			t.Errorf("%s: %q and %q", c.name, a, b)
		}
		if _, ok := c.r.Resolved("third"); ok {
			t.Errorf("%s: a target that is not there has a result", c.name)
		}
	}
}

// What a collision leaves holds both sides of it, and a detail that does not exist
// delivers nothing and changes nothing else.
func TestBuiltBesideErrors(t *testing.T) {
	database := func(settings string) []string {
		r := gateBuilt(t, givenBy(t, "entries: {web: {uses: [orders]}}\nresources: {orders: {type: db.sql"+settings+"}}\n"+onOne(onPlain)), "t")
		return gateSettings(gateUnit(t, r, "web"))
	}
	with := func(host, port string) []string {
		return []string{
			host + " = output orders.host: postgres",
			port + " = output orders.port: 5432",
			"DATABASE_NAME = output orders.database: orders",
			"DATABASE_PASSWORD secret = output orders.password: caravan",
			"DATABASE_URL secret = output orders.url: postgresql://caravan:caravan@postgres:5432/orders",
			"DATABASE_USER = output orders.user: caravan",
		}
	}
	same(t, database(""), with("DATABASE_HOST", "DATABASE_PORT"))
	same(t, database(", settings: {host: PLACE, port: DOOR}"), with("PLACE", "DOOR"))
	same(t, database(", settings: {host: PLACE, port: PLACE}"), with("PLACE", "PLACE"))
	same(t, database(", settings: {color: PAINT}"), with("DATABASE_HOST", "DATABASE_PORT"))

	units := gateBuilt(t, givenBy(t, "entries: {billing: {path: app, language: rust}}\nseams: {Billing: {}}\n"+onOne(onAWS+", seams: {Billing: container}")), "t").Units
	var about []string
	for _, u := range units {
		about = append(about, givenAbout(u))
	}
	same(t, about, []string{
		`billing: entry, seam "", container, code app, role ""`,
		`billing: serving-side, seam "Billing", container, code app, role "serve:Billing"`,
	})
}

// Things that have a result although no target may do them yet. Nothing is said here of
// whether the result can be used.
func TestBuiltWhateverTargetsDo(t *testing.T) {
	delivery := func(t *testing.T, r Resolved, want ...Delivery) {
		t.Helper()
		if !slices.Equal(r.Deliveries, want) {
			t.Errorf("the deliveries are %+v, not %+v", r.Deliveries, want)
		}
	}
	for _, c := range []struct{ name, language, placement, want string }{
		{"a wagon served elsewhere", "rust", "external", "external"},
		{"a wagon of a Python provider", "python", "container", "container"},
		{"the control", "rust", "container", "container"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := gateBuilt(t, givenBy(t, "entries: {web: {path: app, language: "+c.language+", uses: [jobs]}}\nseams: {Billing: {}}\nresources: {jobs: {type: queue}}\n"+
				onOne(onPlain+", seams: {Billing: "+c.placement+"}")), "t")
			same(t, []string{givenAbout(gateUnit(t, r, "billing")), givenAbout(gateUnit(t, r, "web"))}, []string{
				`billing: serving-side, seam "Billing", ` + c.want + `, code app, role "serve:Billing"`,
				`web: entry, seam "", container, code app, role ""`,
			})
			for _, unit := range []string{"billing", "web"} {
				same(t, gateSettings(gateUnit(t, r, unit)), []string{
					"CARAVAN_QUEUE_BACKEND = literal redis-streams",
					"CARAVAN_RPC_PEERS = peers Billing:http@billing",
					"QUEUE_URL secret = output jobs.url: redis://redis:6379",
				})
			}
			if len(r.Seams) != 1 || r.Seams[0].Interface != "Billing" || r.Seams[0].Provider != "web" || r.Seams[0].Placement != c.want || !slices.Equal(r.Seams[0].Callers, []string{"web"}) {
				t.Errorf("the wagons are %+v", r.Seams)
			}
			delivery(t, r)
		})
	}
	for _, c := range []struct{ name, placement, by string }{{"an entry that runs elsewhere", "external", "caller"}, {"the control", "container", "target"}} {
		t.Run("a queue for "+c.name, func(t *testing.T) {
			r := gateBuilt(t, givenBy(t, "entries: {web: {triggers: [{queue: {from: jobs, batch: 5}}]}}\nresources: {jobs: {type: queue}}\n"+
				onOne(onAWS+onManaged+", entries: {web: "+c.placement+"}")), "t")
			web := gateUnit(t, r, "web")
			same(t, []string{givenAbout(web)}, []string{`web: entry, seam "", ` + c.placement + `, its own code, role ""`})
			same(t, gateSettings(web), []string{"CARAVAN_QUEUE_BACKEND = literal sqs", "QUEUE_URL = output jobs.url"})
			same(t, gateGrants(web), []string{"jobs consumer"})
			delivery(t, r, Delivery{Queue: "jobs", Unit: "web", Batch: 5, By: c.by})
		})
	}
	for _, c := range []struct {
		name, secret, setting string
		want                  UnitSecret
	}{
		{"a secret in a store", "{from: store, id: prod/key}", "API_KEY", UnitSecret{Name: "api_key", From: "store", ID: "prod/key"}},
		{"a secret of the environment", "{name: PARTNER_TOKEN}", "PARTNER_TOKEN", UnitSecret{Name: "api_key", From: "env"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := gateBuilt(t, givenBy(t, "entries: {web: {uses: [api_key]}}\nsecrets: {api_key: "+c.secret+"}\n"+onOne(onAWS)), "t")
			same(t, gateSettings(gateUnit(t, r, "web")), []string{c.setting + " secret = secret api_key"})
			if len(r.Secrets) != 1 || !slices.Equal(r.Secrets[0].Readers, []string{"web"}) {
				t.Fatalf("the secrets are %+v", r.Secrets)
			}
			if s := r.Secrets[0]; s.Name != c.want.Name || s.From != c.want.From || s.ID != c.want.ID {
				t.Errorf("the secret is %+v, not %+v", s, c.want)
			}
		})
	}
}
