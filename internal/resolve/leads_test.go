package resolve

import (
	"encoding/json"
	"io/fs"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/paulxiep/caravan/internal/edit"
)

const (
	onCompose   = "runtime: docker-compose"
	alone       = "services: {c: {image: x}}\n" // of the entry c, and of no other
	including   = "include: [o.yaml]\n" + alone
	composeOnly = "targets: {t: {" + onCompose + "}}\n"
)

// leadCases are definitions whose fixes lead to other findings, for each lead that no
// case of a rule shows. The wagon X has the name of the wagon that a fix gives a service,
// or a provider c with a service. So a finding about X is about another wagon than the
// one that is mended.
var leadCases = slices.Concat([]inputCase{
	{name: "a use that becomes one of a volume", text: head + "entries: {a: {uses: [no]}, b: {uses: [no], singleton: false}, c: {uses: [q, no, {resource: none, access: read}]}}\nresources: {q: {type: queue}, v: {type: volume, size_gib: 1}}\n" + composeOnly,
		compose: "services: {a: {image: x, scale: 2}, b: {image: x}, c: {image: x}}\n"},
	{name: "no singleton, with a volume and two replicas", text: head + "entries: {a: {uses: [v], singleton: false}}\nresources: {v: {type: volume, size_gib: 1}}\n" + composeOnly,
		compose: "services: {a: {image: x, scale: 2}}\n"},
	{name: "an access that another item has", text: head + "entries: {a: {uses: [{resource: q, access: consumer}, {resource: q, access: read}]}}\nresources: {q: {type: queue}}\n" + composeOnly,
		compose: "services: {a: {image: x}}\n"},
	{name: "a queue that another trigger has", text: head + "entries: {a: {triggers: [{queue: {from: q}}, {queue: {from: no}}]}}\nresources: {q: {type: queue}}\n" + composeOnly,
		compose: "services: {a: {image: x}}\n"},
	{name: "a port of the author's choice beside a variable", text: head + "entries: {a: {triggers: [{http: {}}]}}\ntargets: {t: {" + onCompose + "}, u: {" + onCompose + "}}\n",
		compose: "services: {a: {image: x, expose: [80, 81, '${P}']}}\n"},

	{name: "a provider of callers with other code", text: head + "entries: {a: {path: a}, b: {path: b}}\nseams: {W: {provider: no, callers: [b]}}\n" + composeOnly,
		compose: "services: {a: {image: x}, b: {image: x}}\n"},
	{name: "a caller with other code beside one that is none", text: head + "entries: {a: {path: a}, b: {path: b, language: kotlin}}\nseams: {W: {provider: a, callers: [b, no]}}\n" + composeOnly,
		compose: "services: {a: {image: x}, b: {image: x}}\n"},
	{name: "a language of the author's choice", text: head + "entries: {a: {path: a}, b: {path: a, language: go}}\nseams: {W: {provider: b, callers: [a]}}\n" + apartOf("a: external", "W: container"),
		compose: "services: {b: {image: x}}\n"},
	{name: "two local buckets of one name, once one is no longer managed", text: head + "entries: {c: {uses: [x_y, x-y]}}\nresources: {x_y: {type: bucket, composition: cloud-managed}, x-y: {type: bucket}}\n" +
		"targets: {t: {" + onCompose + "}}\n"},
	{name: "a name that only the local bucket gives", text: head + "entries: {c: {uses: [a, b, k]}}\nresources: {a: {type: bucket, composition: cloud-managed, settings: {endpoint: SAME}}, b: {type: bucket}, k: {type: cache, settings: {url: SAME}}}\n" +
		"targets: {t: {" + onCompose + "}}\n"},
	{name: "engines with the names of wagons", text: head + "entries: {c: {language: go}}\nresources: {q: {type: cache, variant: minio}, r: {type: cache}}\nseams: {Redis: {callers: []}}\n" +
		"targets: {t: {" + onCompose + ", default_composition: cloud-managed, composition: {q: oss-local}, seams: {Redis: container}}, u: {" + onCompose + ", default_composition: cloud-managed, composition: {r: {mode: oss-local, variant: minio}}, seams: {Redis: container}}}\n",
		compose: alone},

	{name: "a key that becomes an entry", text: head + "entries: {a: {singleton: true, triggers: [{http: {port: 81}}]}, b: {triggers: [{http: {}}]}, c: {language: go}, d: {}}\nseams: {W: {provider: c, interface: i}}\n" + apartOf("no: container", "W: container"),
		compose: "services: {a: {image: x, scale: 2, expose: [80]}, b: {image: x, expose: ['${P}']}, c: {image: x}}\n"},
	{name: "a key that becomes an entry, perhaps included", text: head + "entries: {a: {}}\n" + apartOf("no: container", ""), compose: including},
	{name: "a key that becomes an entry, with no file", text: head + "entries: {a: {}}\ntargets: {t: {runtime: aws, region: r, entries: {no: container}}}\n"},
	{name: "a key that becomes a wagon, with no file", text: head + "entries: {c: {language: go}}\nseams: {W: {}}\ntargets: {t: {runtime: aws, region: r, entries: {}, seams: {No: container}}}\n"},
	{name: "a key that becomes a function", text: head + "entries: {c: {language: go}}\nseams: {W: {}}\n" + apartOf("", "No: function"), compose: alone},
	{name: "a key that becomes a resource", text: head + "entries: {c: {language: go}}\nresources: {q: {type: cache}}\nseams: {Redis: {}}\n" +
		"targets: {t: {" + onCompose + ", region: r, creds_passthrough: true, default_composition: cloud-managed, composition: {no: oss-local}, seams: {Redis: container}}, u: {" + onCompose + ", composition: {no: {variant: minio}}}}\n",
		compose: alone},
	{name: "a key that takes an engine away", text: head + "entries: {c: {language: go}}\nresources: {q: {type: cache}}\nseams: {Redis: {}}\n" +
		"targets: {t: {" + onCompose + ", composition: {no: cloud-managed}, seams: {Redis: container}}}\n", compose: including},
},
	settingCases,
	refusedCases,
	from(shutting{&noting{files: fstest.MapFS{"here/x": {}, "shut/x": {}, "go/go.mod": {}, "two/go.mod": {}, "two/Cargo.toml": {}}}},
		withAndWithout("a path of other code", "entries: {a: {path: gone}, b: {path: gone, language: go}, c: {path: here, language: go}, d: {path: gone, language: python}}\n"+
			"seams: {V: {provider: a, callers: [c], interface: i, service_name: s}, W: {provider: a, callers: [b]}, X: {provider: c, callers: [], service_name: s}}\n"+
			apartOf("", "V: container, X: container"))),
	from(fstest.MapFS{"here/x": {}},
		withAndWithout("a path that two entries had", "entries: {a: {path: gone, language: go}, b: {path: gone, language: go}, c: {path: here, language: go}}\n"+
			"seams: {W: {provider: b, callers: [a], interface: i, service_name: s}, X: {provider: c, callers: [], service_name: s}, Y: {provider: b, callers: []}, Z: {provider: a, callers: [c], interface: i, service_name: s}}\n"+
			apartOf("", "W: container, X: container, Y: container, Z: container"))),
	withAndWithout("a provider of a wagon placed apart", "entries: {a: {path: a}, b: {path: b, language: kotlin}, c: {path: c, language: go}}\n"+
		"seams: {W: {provider: no, callers: [], service_name: s}, X: {provider: c, callers: [], service_name: s}}\n"+apartOf("", "W: container, X: container")),
	withAndWithout("a caller of a wagon placed apart", "entries: {a: {path: a}, b: {path: a}, c: {path: c, language: go}}\n"+
		"seams: {W: {provider: a, callers: [b, no], service_name: s}, X: {provider: c, callers: [], service_name: s}}\n"+apartOf("b: external", "W: container, X: container")),
	withAndWithout("callers of a wagon that is placed apart elsewhere", "entries: {a: {path: a, language: go}, c: {path: c, language: go}}\n"+
		"seams: {W: {provider: a, interface: i, service_name: s}, X: {provider: c, callers: [], service_name: s}}\n"+apartOf("", "W: container, X: container")),
	withAndWithout("a service name where there was none", "entries: {c: {language: go}}\n"+
		"seams: {V: {service_name: redis}, W"+strings.Repeat("a", maxServiceName)+": {}, X: {service_name: w}}\n"+apartOf("", "V: container, W"+strings.Repeat("a", maxServiceName)+": container, X: container")),
	withAndWithout("a service name that another wagon has too", "entries: {c: {language: go}}\nresources: {q: {type: cache}}\nseams: {W: {service_name: redis}, X: {service_name: redis}}\n"+
		"targets: {t: {"+onCompose+", seams: {W: container, X: container}}, u: {"+onCompose+", default_composition: cloud-managed, seams: {W: container, X: container}}}\n"),
	withAndWithout("a function that is placed apart", "entries: {a: {path: a}, b: {path: b}, c: {path: c, language: go}}\n"+
		"seams: {V: {provider: a, callers: [b], interface: i, function_stage: f}, W: {provider: a, callers: [], service_name: s}, X: {provider: c, callers: [], service_name: s}}\n"+
		apartOf("", "V: function, W: function, X: container")),
	withAndWithout("a key that becomes a wagon", "entries: {a: {path: a}, c: {path: c, language: go}}\n"+
		"seams: {W: {provider: a, callers: [], service_name: s}, X: {provider: c, callers: [], service_name: s}}\n"+apartOf("", "No: container, X: container")),
)

// twoSecrets are two secrets that are delivered under one name.
const twoSecrets = "secrets: {k: {name: KEY}, l: {name: KEY}}\n"

// settingCases are the leads to findings about the names of settings. The entry c would
// get two settings of one name, and so would what is served with its code.
var settingCases = []inputCase{
	{name: "a use that brings a setting", text: head + "entries: {c: {uses: [k, no]}}\nresources: {q: {type: queue}}\nsecrets: {k: {name: QUEUE_URL}}\n" + composeOnly, compose: alone},
	{name: "a queue that brings a setting", text: head + "entries: {c: {uses: [k], triggers: [{queue: {from: no}}]}}\nresources: {q: {type: queue}}\nsecrets: {k: {name: QUEUE_URL}}\n" + composeOnly, compose: alone},
	{name: "a variant that brings a setting", text: head + "entries: {c: {uses: [k, q]}}\nresources: {q: {type: queue, variant: minio}}\nsecrets: {k: {name: QUEUE_URL}}\n" + composeOnly, compose: alone},
	{name: "a variant on a target that brings a setting", text: head + "entries: {c: {uses: [k, q]}}\nresources: {q: {type: queue}}\nsecrets: {k: {name: QUEUE_URL}}\n" +
		"targets: {t: {" + onCompose + ", composition: {q: {variant: minio}}}}\n", compose: alone},
	{name: "a name that three settings have", text: head + "entries: {c: {uses: [k, l, m]}}\nsecrets: {k: {name: KEY}, l: {name: KEY}, m: {name: KEY}}\n" +
		"targets: {t: {" + onCompose + "}, u: {" + onCompose + "}}\n", compose: alone},
	{name: "a resource that brings a setting", text: head + "entries: {c: {uses: [k, b]}}\nresources: {b: {type: bucket, composition: cloud-managed}}\nsecrets: {k: {name: S3_ENDPOINT_URL}}\n" +
		"targets: {t: {" + onCompose + ", composition: {no: oss-local}}}\n", compose: alone},
	{name: "a resource that becomes a local bucket", text: head + "entries: {c: {}}\nresources: {b_c: {type: bucket, composition: cloud-managed}, b-c: {type: bucket}}\n" +
		"targets: {t: {" + onCompose + ", composition: {no: oss-local}}}\n", compose: alone},
	{name: "a variant of a bucket with the name of another", text: head + "entries: {c: {}}\nresources: {b_c: {type: bucket}, b-c: {type: bucket, variant: redis}}\n" + composeOnly, compose: alone},
	{name: "a variant on a target of a bucket with the name of another", text: head + "entries: {c: {}}\nresources: {b_c: {type: bucket}, b-c: {type: bucket}}\n" +
		"targets: {t: {" + onCompose + ", composition: {b-c: {variant: redis}}}}\n", compose: alone},
	{name: "a key that becomes an entry with two settings", text: head + "entries: {c: {uses: [k, l]}}\n" + twoSecrets + apartOf("no: container", ""), compose: alone},
	{name: "a key that becomes an entry with the name of a wagon", text: head + "entries: {a: {}, c: {path: c, language: go}}\nseams: {W: {provider: c, callers: [], service_name: a}}\n" + apartOf("no: external", "W: container"), compose: alone},
	{name: "a key that becomes a wagon with two settings", text: head + "entries: {c: {language: go, uses: [k, l]}}\n" + twoSecrets + "seams: {W: {}}\n" + apartOf("", "No: container"), compose: alone},
	{name: "a wagon placed with two settings", text: head + "entries: {c: {language: rust, uses: [k, l]}}\n" + twoSecrets + "seams: {W: {}}\n" + apartOf("", "W: function"), compose: alone},

	{name: "a provider with two settings", text: head + "entries: {a: {path: a, language: go}, c: {path: c, language: go, uses: [k, l]}}\n" + twoSecrets +
		"seams: {W: {provider: no, callers: [c]}}\n" + apartOf("", "W: container"), compose: alone},
	{name: "a caller of a provider with two settings", text: head + "entries: {a: {path: a, language: go}, c: {path: c, language: go, uses: [k, l]}}\n" + twoSecrets +
		"seams: {W: {provider: c, callers: [no], interface: i}}\n" + apartOf("", "W: container"), compose: alone},
	{name: "callers of a provider with two settings", text: head + "entries: {a: {path: a, language: go}, c: {path: c, language: go, uses: [k, l]}}\n" + twoSecrets +
		"seams: {W: {provider: c, interface: i}}\n" + apartOf("", "W: container"), compose: alone},
	{name: "a path of a provider with two settings", text: head + "entries: {a: {path: here, language: go}, c: {path: gone, language: go, uses: [k, l]}}\n" + twoSecrets +
		"seams: {W: {provider: c, callers: [a], interface: i}}\n" + apartOf("", "W: container"), compose: alone, files: []string{"here/x"}},
	{name: "a provider of two wagons alike", text: head + "entries: {c: {}}\nseams: {HTTPServer: {callers: [c]}, HttpServer: {provider: no, callers: []}}\n" + composeOnly, compose: alone},
	{name: "a caller of two wagons alike", text: head + "entries: {c: {}}\nseams: {HTTPServer: {provider: c}, HttpServer: {provider: c, callers: [no]}}\n" + composeOnly, compose: alone},
	{name: "a caller of two wagons alike, with another provider", text: head + "entries: {b: {}, c: {}}\nseams: {HTTPServer: {provider: c, callers: []}, HttpServer: {provider: b, callers: [no]}}\n" + composeOnly, compose: "services: {b: {image: x}, c: {image: x}}\n"},
}

// apartOf is a Compose target t with the entries and the placements of wagons given, and
// a target p that has neither.
func apartOf(entries, wagons string) string {
	return "targets: {p: {" + onCompose + ", entries: {}}, t: {" + onCompose + ", entries: {" + entries + "}, seams: {" + wagons + "}}}\n"
}

// withAndWithout is a definition with a compose file that is whole, and with one that
// includes another.
func withAndWithout(name, text string) []inputCase {
	return []inputCase{
		{name: name, text: head + text, compose: alone},
		{name: name + ", with include", text: head + text, compose: including},
	}
}

// from returns cases with the source tree they are checked with.
func from(source fs.FS, cases []inputCase) []inputCase {
	for i := range cases {
		cases[i].source = source
	}
	return cases
}

// fixesOf returns the fixes of the one finding of a code, with a value chosen, and the
// definition they are followed from.
func fixesOf(t *testing.T, text string, in Inputs, code string) (start, Finding, []Fix) {
	t.Helper()
	r := Check(loaded(t, text), in, EveryTarget())
	i := slices.IndexFunc(r.Findings, func(f Finding) bool { return f.Code.String() == code })
	if i < 0 || len(r.Findings[i].Fixes) == 0 {
		t.Fatalf("no fix for %s in %s", code, r.Diagnostics.Text())
	}
	var out []Fix
	for _, f := range r.Findings[i].Fixes {
		out = append(out, tried(t, in, f)...)
	}
	return startOf(t, text, in), r.Findings[i], out
}

// with returns a fix that also sets a value the fix does not tell of.
func with(f Fix, pointer string, value any) Fix {
	f.Edits = append(slices.Clone(f.Edits), edit.Edit{Action: edit.Set, Pointer: pointer, Value: value})
	return f
}

// refusedFor fails unless following a fix came to a finding that is not announced, about
// a thing and a target.
func refusedFor(t *testing.T, err error, words ...string) {
	t.Helper()
	if err == nil {
		t.Error("the fix passes")
		return
	}
	for _, w := range append(words, "does not announce") {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("not refused for %q: %v", w, err)
		}
	}
}

// A code that a fix announces is announced for one thing. The same code about another
// thing, which the fix has no part in, is refused.
func TestLeadOfAnotherThing(t *testing.T) {
	text := head + "entries: {a: {uses: [no]}, b: {}}\nresources: {disk: {type: volume, size_gib: 1}}\n" + local
	for _, c := range []struct{ name, services, other string }{
		{"not announced for b", "services: {a: {image: x}, b: {image: x, scale: 2}}\n", "b"},
		{"announced for a, and not for b", "services: {a: {image: x, scale: 2}, b: {image: x, scale: 2}}\n", "b"},
	} {
		from, about, fixes := fixesOf(t, text, inputCase{compose: c.services}.inputs(), "definition.unknown-reference")
		if err := from.follow(t, about, fixes[0], nil); err != nil {
			t.Errorf("%s, the control: %v", c.name, err)
		}
		refusedFor(t, from.followAnyEdits(t, about, with(fixes[0], "/entries/b/singleton", true), nil), "compose.replicas", "{entry b replicas}")
	}
}

// The same code about another part of the same thing is refused as well.
func TestLeadOfAnotherPart(t *testing.T) {
	text := head + "entries: {a: {uses: [no, q]}}\nresources: {disk: {type: volume, size_gib: 1}, q: {type: queue}}\n" + local
	from, about, fixes := fixesOf(t, text, inputCase{compose: "services: {a: {image: x}}\n"}.inputs(), "definition.unknown-reference")
	twice := fixes[0]
	twice.Edits = append(slices.Clone(twice.Edits), edit.Edit{Action: edit.Add, Pointer: "/entries/a/uses", Value: "q"})
	refusedFor(t, from.followAnyEdits(t, about, twice, nil), "definition.duplicate-item", "{entry a uses q}")
}

// A code that a fix announces for its own target is refused on another one, for the same
// thing.
func TestLeadOnAnotherTarget(t *testing.T) {
	text := head + "entries: {a: {}, c: {}}\ntargets: {dev: {" + onCompose + ", entries: {no: container}}, prod: {" + onCompose + ", entries: {c: container}}}\n"
	from, about, fixes := fixesOf(t, text, inputCase{compose: alone}.inputs(), "definition.unknown-reference")
	if about.Target != "dev" || idWritten(fixes[0]) != "a" {
		t.Fatalf("the finding is %+v", about)
	}
	if err := from.follow(t, about, fixes[0], nil); err != nil {
		t.Errorf("the control: %v", err)
	}
	refusedFor(t, from.followAnyEdits(t, about, with(fixes[0], "/targets/prod/entries/a", "container"), nil), "compose.service-missing", "{entry a service}", `"prod"`)
}

// The callers of a wagon are read on every target. Mending them for one target gives the
// wagon a service on another, and the fix says so.
func TestLeadOnEveryTarget(t *testing.T) {
	text := head + "entries: {a: {path: a, language: go}, b: {path: b, language: go}}\nseams: {W: {provider: a, interface: i}}\n" +
		"targets: {dev: {" + onCompose + ", entries: {}}, prod: {" + onCompose + ", entries: {}, seams: {W: container}}}\n"
	from, about, fixes := fixesOf(t, text, inputCase{compose: alone}.inputs(), "definition.caller-outside-code-set")
	if about.Target != "dev" {
		t.Fatalf("the finding is %+v", about)
	}
	var seen leadsSeen
	if err := from.follow(t, about, fixes[0], &seen); err != nil {
		t.Error(err)
	}
	if one := seen.seen[&leadsOf.CallersInside[2]]; one == nil || one.targets != 1 {
		t.Errorf("the wagon has no finding on the other target: %v", seen.seen)
	}
	// The same lead for the fix's own target alone.
	narrow := fixes[0]
	narrow.Leads = listOf(peerLeads(SameID, ReachedID, SameTarget)...)
	refusedFor(t, from.follow(t, about, narrow, nil), "compose.service-missing", "{wagon W service}", `"prod"`)
}

// The ports that a test chooses for a trigger are one that the service has and, where a
// variable leaves open which it has, one that the file does not show.
func TestChosenPort(t *testing.T) {
	in := inputCase{compose: "services: {a/b: {image: x, expose: ['${P}', '81-90', 80]}}\n"}.inputs()
	f := Fix{Edits: []edit.Edit{{Action: edit.Set, Pointer: "/entries/a~1b/triggers/0/http/port", Choose: true}}, Choices: listOf(Choice{What: "the port"})}
	got := tried(t, in, f)
	if len(got) != 2 || got[0].Edits[0].Value != json.Number("81") || got[1].Edits[0].Value != json.Number("9000") || got[0].Edits[0].Choose {
		t.Errorf("got %+v", got)
	}
	settled := inputCase{compose: "services: {a/b: {image: x, expose: [8080, 80]}}\n"}.inputs()
	if got := tried(t, settled, f); len(got) != 1 || got[0].Edits[0].Value != json.Number("8080") {
		t.Errorf("got %+v", got)
	}
}

// Two items with one name are two faults about one thing. A fix for the first that mends
// the second is refused.
func TestFixOfAnotherItem(t *testing.T) {
	text := head + "entries: {a: {uses: [no, no]}}\nresources: {q: {type: queue}}\n" + local
	from, about, fixes := fixesOf(t, text, inputCase{compose: "services: {a: {image: x}}\n"}.inputs(), "definition.unknown-reference")
	if about.Pointer != "/entries/a/uses/0" {
		t.Fatalf("the finding is %+v", about)
	}
	if err := from.follow(t, about, fixes[0], nil); err != nil {
		t.Errorf("the control: %v", err)
	}
	other := fixes[0]
	other.Edits = []edit.Edit{{Action: edit.Set, Pointer: "/entries/a/uses/1", Value: "q"}}
	if err := from.follow(t, about, other, nil); err == nil || !strings.Contains(err.Error(), "still there") {
		t.Errorf("the other item is mended: %v", err)
	}
}

// A fault that is made at one place while the same is mended at another is a new one.
func TestFaultThatChangesItsPlace(t *testing.T) {
	text := head + "entries: {a: {uses: [no], triggers: [{http: {port: 9}}, {http: {port: 80}}]}}\nresources: {q: {type: queue}}\n" + local
	from, about, fixes := fixesOf(t, text, inputCase{compose: "services: {a: {image: x, expose: [80]}}\n"}.inputs(), "definition.unknown-reference")
	if err := from.follow(t, about, fixes[0], nil); err != nil {
		t.Errorf("the control: %v", err)
	}
	mended := with(fixes[0], "/entries/a/triggers/0/http/port", json.Number("80"))
	if err := from.followAnyEdits(t, about, mended, nil); err != nil {
		t.Errorf("with the first alone: %v", err)
	}
	refusedFor(t, from.followAnyEdits(t, about, with(mended, "/entries/a/triggers/1/http/port", json.Number("7")), nil), "compose.port", "/entries/a/triggers/1/http/port")
}

// The language of a caller of another wagon is no matter of a fix for the callers of one.
func TestLeadOfAnotherWagonsCallers(t *testing.T) {
	text := head + "entries: {a: {path: a}, b: {path: a}, z: {path: z}}\nseams: {W: {provider: a, callers: [b, no]}, X: {provider: z, callers: []}}\n" +
		"targets: {t: {" + onCompose + ", entries: {b: external}, seams: {W: container}}, u: {" + onCompose + ", entries: {}}}\n"
	from, about, fixes := fixesOf(t, text, inputCase{compose: "services: {a: {image: x}, z: {image: x}}\n"}.inputs(), "definition.unknown-reference")
	var seen leadsSeen
	if err := from.follow(t, about, fixes[0], &seen); err != nil || len(seen.seen) != 1 {
		t.Errorf("the control: %v, %v", err, seen.seen)
	}
	refusedFor(t, from.followAnyEdits(t, about, with(fixes[0], "/targets/u/seams", map[string]any{"X": "container"}), nil), "definition.language-required", "{entry z language}", `"u"`)
}

// A text that a fix writes and that is no id, such as a placement, is not taken for the
// id of a thing whose id is the same word.
func TestLeadOfWhatIsNoID(t *testing.T) {
	text := head + "entries: {a: {language: rust}, container: {}}\nseams: {W: {provider: a, callers: []}, X: {provider: container, callers: []}}\n" +
		"targets: {t: {" + onCompose + ", seams: {W: function}}}\n"
	from, about, fixes := fixesOf(t, text, inputCase{compose: "services: {a: {image: x}, container: {image: x}}\n"}.inputs(), "definition.placement-not-legal")
	i := slices.IndexFunc(fixes, func(f Fix) bool { return f.Edits[0].Value == "container" })
	if i < 0 {
		t.Fatalf("no fix writes the placement: %+v", fixes)
	}
	if err := from.follow(t, about, fixes[i], nil); err != nil {
		t.Errorf("the control: %v", err)
	}
	refusedFor(t, from.followAnyEdits(t, about, with(fixes[i], "/targets/t/seams/X", "container"), nil), "definition.language-required", "{entry container language}", `"t"`)
}

// A default target brings what a check of that target finds, and nothing else.
func TestLeadOfASelectedTarget(t *testing.T) {
	for name, line := range map[string]string{"definition.target-required": "", "definition.unknown-target": "default_target: no\n"} {
		text := head + line + "entries: {a: {}}\ntargets: {t: {runtime: docker-compose, backend: {bucket: b, lock_table: l}, entries: {}}, u: {runtime: docker-compose, region: r, entries: {}}}\n"
		in := inputCase{compose: "services: {other: {image: x}}\n"}.inputs()
		from := startWith(t, text, in, OneTarget(""))
		if len(from.found) != 1 || from.found[0].Code.String() != name || len(from.found[0].Fixes) != 1 {
			t.Fatalf("%s: got %q", name, told(from.found))
		}
		about, fixes := from.found[0], tried(t, in, from.found[0].Fixes[0])
		if len(fixes) != 2 {
			t.Fatalf("%s: %d targets to choose", name, len(fixes))
		}
		for i, comes := range []int{1, 0} {
			var seen leadsSeen
			err := from.follow(t, about, fixes[i], &seen)
			times := 0
			if one := seen.seen[&leadsOf.DefaultTarget[0]]; one != nil {
				times = one.times
			}
			if err != nil || times != comes {
				t.Errorf("%s, the control: %v, and %d findings come, not %d", name, err, times, comes)
			}
		}
		quiet := fixes[0]
		quiet.Leads = List[Lead]{}
		refusedFor(t, from.follow(t, about, quiet, nil), "definition.region-required")
		// On the target that is selected, and about the definition.
		refusedFor(t, from.followAnyEdits(t, about, with(fixes[1], "/targets/u/entries/a", "container"), nil), "compose.service-missing", `"u"`)
		refusedFor(t, from.followAnyEdits(t, about, with(fixes[1], "/entries/a/uses", []any{"no"}), nil), "definition.unknown-reference", "{entry a uses no}")
		// On the target that is not selected, which the call does not check.
		refusedFor(t, from.followAnyEdits(t, about, with(fixes[1], "/targets/t/seams", map[string]any{"V": "container"}), nil), "with every target checked", `"t"`)
	}
}

// What the edits of a fix do to the places they do not write.
func TestMoves(t *testing.T) {
	tree := treeOf(loaded(t, head+"entries: {a: {uses: [p, q, r, s], triggers: [{http: {}}, {http: {port: 1}}]}, b: {}}\ntargets: {t: {runtime: aws, composition: {no: {variant: redis}, a10: oss-local}}}\n"))
	remove := func(pointer string) edit.Edit { return edit.Edit{Action: edit.Remove, Pointer: pointer} }
	set := func(pointer string, v any) edit.Edit { return edit.Edit{Action: edit.Set, Pointer: pointer, Value: v} }
	const gone = "gone"
	for _, c := range []struct {
		name    string
		renames bool
		edits   []edit.Edit
		want    map[string]string
	}{
		{"an item is taken out", false, []edit.Edit{remove("/entries/a/uses/1")}, map[string]string{
			"/entries/a/uses/0": "/entries/a/uses/0", "/entries/a/uses/1": gone, "/entries/a/uses/2": "/entries/a/uses/1", "/entries/a/uses/3/access": "/entries/a/uses/2/access",
			"/entries/a/uses": "/entries/a/uses", "/entries/a/triggers/1": "/entries/a/triggers/1", "": ""}},
		{"two items are taken out", false, []edit.Edit{remove("/entries/a/uses/2"), remove("/entries/a/uses/0")}, map[string]string{
			"/entries/a/uses/1": "/entries/a/uses/0", "/entries/a/uses/3": "/entries/a/uses/1", "/entries/a/uses/2": gone}},
		{"the first trigger is taken out", false, []edit.Edit{remove("/entries/a/triggers/0")}, map[string]string{
			"/entries/a/triggers/1/http/port": "/entries/a/triggers/0/http/port", "/entries/a/triggers/0/http": gone}},
		{"a member gets another name", true, []edit.Edit{remove("/targets/t/composition/no"), set("/targets/t/composition/a", edit.Freeze(map[string]any{"variant": "redis"}))}, map[string]string{
			"/targets/t/composition/no": "/targets/t/composition/a", "/targets/t/composition/no/variant": "/targets/t/composition/a/variant", "/targets/t/composition/nor": "/targets/t/composition/nor"}},
		{"a member is taken out, and another one set", false, []edit.Edit{remove("/targets/t/composition/no"), set("/targets/t/composition/a", "oss-local")}, map[string]string{
			"/targets/t/composition/no": gone, "/targets/t/composition/no/variant": gone, "/targets/t/composition/a10": "/targets/t/composition/a10"}},
		{"a value is replaced", false, []edit.Edit{set("/entries/a/uses/1", "x")}, map[string]string{"/entries/a/uses/1": "/entries/a/uses/1", "/entries/a/uses/2": "/entries/a/uses/2"}},
	} {
		moved := moves(tree, Fix{Renames: c.renames, Edits: c.edits})
		for from, want := range c.want {
			got, stays := moved(from)
			if !stays {
				got = gone
			}
			if got != want {
				t.Errorf("%s: %q is at %q, not at %q", c.name, from, got, want)
			}
		}
	}
}
