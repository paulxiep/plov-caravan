package resolve

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/definition"
)

const oneService = "services: {a: {image: shop, expose: [80]}}\n"

// composeCases are the cases of the rules that read the compose file.
func composeCases() []inputCase {
	on := func(target string) string { return "targets: {t: {" + target + "}}\n" }
	compose := "runtime: docker-compose"
	missing, undecided, replicas, byVolume := "compose.service-missing !/entries/a@t", "compose.undecided !/entries/a@t", "compose.replicas /entries/a/singleton@t", "compose.replicas /entries/a/uses/0@t"
	noVolume := "target.volume /resources/v/type@t"
	out := []inputCase{
		{name: "no file on Compose", text: head + "entries: {a: {}}\n" + on(compose+", entries: {}"), want: []string{"compose.required /targets/t@t"}},
		{name: "no file, an entry on aws", text: head + "entries: {a: {}}\n" + on("runtime: aws, backend: {bucket: b, lock_table: l}, region: r"), want: []string{"compose.required /targets/t@t"}},
		{name: "no file, a wagon on aws", text: head + "entries: {a: {language: rust}}\nseams: {W: {}}\n" + on("runtime: aws, backend: {bucket: b, lock_table: l}, region: r, entries: {}, seams: {W: container}"), want: []string{"compose.required /targets/t@t", "target.no-entry /targets/t/entries@t"}},
		{name: "no file and none needed", text: head + "entries: {a: {}}\n" + on("runtime: aws, backend: {bucket: b, lock_table: l}, region: r, entries: {a: external}"), want: []string{"target.external /targets/t/entries/a@t"}},
		{name: "an empty file", text: head + "entries: {a: {}}\n" + on(compose), compose: "\n", want: []string{"compose.syntax "}},
		{name: "a malformed file", text: head + "entries: {a: {}}\n" + on(compose), compose: "services:\n  a: {image: [}\n", want: []string{"compose.syntax "}},
		{name: "a service that lacks", text: head + "entries: {a: {}, b: {}}\n" + on(compose), compose: "services: {b: {image: x}}\n", want: []string{missing}},
		{name: "an entry left out", text: head + "entries: {a: {}, b: {}}\n" + on(compose+", entries: {b: container}"), compose: "services: {b: {image: x}}\n"},
		{name: "an external entry", text: head + "entries: {a: {triggers: [{http: {}}]}}\n" + on(compose+", entries: {a: external}"), compose: "services: {b: {image: x}}\n", want: []string{"target.external /targets/t/entries/a@t"}},
	}

	// One verdict for each state of a service.
	states := []struct{ name, compose, ordinary, singleton string }{
		{"missing", "services: {b: {image: x}}\n", missing, missing},
		{"perhaps included", "include: [o.yaml]\nservices: {b: {image: x}}\n", undecided, replicas},
		{"missing, with an include of nothing", "include: []\nservices: {b: {image: x}}\n", missing, missing},
		{"no replica", "services: {a: {image: x, scale: 0}}\n", "", ""},
		{"one replica", "services: {a: {image: x, deploy: {replicas: 1}}}\n", "", ""},
		{"one by scale", "services: {a: {image: x, scale: 1}}\n", "", ""},
		{"two replicas", "services: {a: {image: x, deploy: {replicas: 2}}}\n", "", replicas},
		{"none stated", "services: {a: {image: x}}\n", "", ""},
		{"a variable", "services: {a: {image: x, deploy: {replicas: '${N}'}}}\n", "", replicas},
		{"global", "services: {a: {image: x, deploy: {mode: global}}}\n", "", replicas},
		{"extends", "services: {b: {image: x}, a: {extends: b, deploy: {replicas: 1}}}\n", "", replicas},
		// The other count could come from b, and Docker Compose does not always refuse two that differ.
		{"extends, one count", "services: {b: {image: x}, a: {extends: b, deploy: {mode: replicated, replicas: 1}}}\n", "", replicas},
		{"extends, all three", "services: {b: {image: x}, a: {extends: b, scale: 1, deploy: {mode: replicated, replicas: 1}}}\n", "", ""},
		{"include, none stated", "include: [o.yaml]\nservices: {a: {image: x}}\n", "", replicas},
		{"include, one count", "include: [o.yaml]\nservices: {a: {image: x, scale: 1}}\n", "", replicas},
		{"include, all three", "include: [o.yaml]\nservices: {a: {image: x, scale: 1, deploy: {mode: replicated, replicas: 1}}}\n", "", ""},
		{"two numbers", "services: {a: {image: x, scale: 1, deploy: {replicas: 2}}}\n", "compose.syntax", "compose.syntax"},
	}
	for _, s := range states {
		for _, e := range []struct{ name, text, want string }{
			{"an ordinary entry", "entries: {a: {}}\n", s.ordinary},
			{"a singleton", "entries: {a: {singleton: true}}\n", s.singleton},
			{"a user of a volume", "entries: {a: {uses: [v]}}\nresources: {v: {type: volume, size_gib: 1}}\n", s.singleton},
		} {
			c := inputCase{name: e.name + ", " + s.name, text: head + e.text + on(compose), compose: s.compose}
			if e.want == "compose.syntax" {
				c.want = []string{"compose.syntax /services/a/scale"}
			} else if e.want != "" {
				c.want = []string{e.want}
				if e.want == replicas && strings.HasPrefix(e.name, "a user") {
					c.want = []string{byVolume}
				}
			}
			if strings.HasPrefix(e.name, "a user") {
				c.want = append(c.want, noVolume)
			}
			out = append(out, c)
		}
	}
	volume := "resources: {v: {type: volume, size_gib: 1}}\n"
	for name, singleton := range map[string]string{"left out": "", "true": ", singleton: true"} {
		out = append(out, inputCase{name: "a volume and one replica, singleton " + name,
			text: head + "entries: {a: {uses: [v]" + singleton + "}}\n" + volume + on(compose), compose: "services: {a: {image: x, scale: 1}}\n", want: []string{noVolume}})
	}
	out = append(out, inputCase{name: "a volume and one replica, singleton false",
		text: head + "entries: {a: {uses: [v], singleton: false}}\n" + volume + on(compose), compose: "services: {a: {image: x, scale: 1}}\n",
		want: []string{"key-without-effect !/entries/a/singleton", noVolume}})

	// Ports.
	for _, p := range []struct{ name, http, service, want string }{
		{"one, none stated", "{}", "ports: ['8080:80']", ""},
		{"none, none stated", "{}", "", "compose.port /entries/a/triggers/0/http@t"},
		{"several, none stated", "{}", "ports: ['8080:80'], expose: [81]", "compose.port /entries/a/triggers/0/http@t"},
		{"the one stated", "{port: 81}", "ports: ['8080:80'], expose: [81]", ""},
		{"another than stated", "{port: 8080}", "ports: ['8080:80']", "compose.port /entries/a/triggers/0/http/port@t"},
		{"in a range", "{port: 82}", "expose: ['80-90']", ""},
		{"a variable, none stated", "{}", "ports: ['8080:80', '${P}']", "compose.undecided /entries/a/triggers/0/http@t"},
		{"a variable, stated beside it", "{port: 80}", "ports: ['8080:80', '${P}']", ""},
		{"a variable, not shown", "{port: 81}", "ports: ['8080:80', '${P}']", "compose.undecided /entries/a/triggers/0/http/port@t"},
		{"extends", "{port: 81}", "extends: b", "compose.undecided /entries/a/triggers/0/http/port@t"},
	} {
		c := inputCase{name: "ports: " + p.name, text: head + "entries: {a: {triggers: [{http: " + p.http + "}]}}\n" + on(compose),
			compose: "services: {b: {image: x}, a: {image: x, " + p.service + "}}\n"}
		if p.want != "" {
			c.want = []string{p.want}
		}
		out = append(out, c)
	}
	both := inputCase{name: "a port and replicas of one service", text: head + "entries: {a: {singleton: true, triggers: [{http: {port: 81}}]}}\n" + on(compose),
		compose: "services: {a: {image: x, scale: 2, expose: [80]}}\n", want: []string{replicas, "compose.port /entries/a/triggers/0/http/port@t"}}
	out = append(out, both)

	// The services and names of peers.
	entries := "entries: {a: {path: a, language: rust}, b: {path: a, language: rust}, x: {path: x, language: rust}}\n"
	apart := compose + ", entries: {}, seams: {W: container}"
	for _, p := range []struct{ name, wagon, rest, target, compose, want string }{
		{"the provider's service lacks", "callers: []", "", apart, "services: {x: {image: x}}\n", "compose.service-missing !/seams/W@t"},
		{"the provider's service is there", "callers: []", "", apart, "services: {a: {image: x}}\n", ""},
		{"no callers, a name taken", "callers: []", "", apart, "services: {a: {image: x}, w: {image: x}}\n", "name-collision /seams/W@t"},
		{"callers off the target, no service", "callers: [b]", "", apart, "services: {x: {image: x}}\n", "compose.service-missing !/seams/W@t"},
		{"callers off the target, a name taken", "callers: [b]", "", apart, "services: {a: {image: x}, w: {image: x}}\n", "name-collision /seams/W@t"},
		{"the provider calls itself", "callers: [a]", "", apart, "services: {a: {image: x}, w: {image: x}}\n", "name-collision /seams/W@t"},
		{"across by its callers", "interface: i, callers: [b, x]", "", apart, "services: {w: {image: x}}\n", "target.across-code-sets /targets/t/seams/W@t"},
		{"across by default", "interface: i", "", apart, "services: {w: {image: x}}\n", "target.across-code-sets /targets/t/seams/W@t"},
		{"the provider's own name", "callers: [], service_name: a", "", apart, "services: {a: {image: x}}\n", "name-collision /seams/W/service_name@t"},
		{"perhaps an included service", "callers: []", "", apart, "include: [o.yaml]\nservices: {a: {image: x}}\n", "compose.undecided /seams/W@t"},
		{"external beside its name", "callers: []", "", compose + ", entries: {}, seams: {W: external}", "services: {w: {image: x}}\n", "target.external /targets/t/seams/W@t"},
		{"a function beside its name", "callers: []", "", "runtime: aws, backend: {bucket: b, lock_table: l}, region: r, entries: {b: container}, seams: {W: function}", "services: {b: {image: x}, w: {image: x}}\n", ""},
		{"a refused placement beside its name", "callers: []", "", compose + ", entries: {}, seams: {W: function}", "services: {w: {image: x}}\n", "placement-not-legal /targets/t/seams/W@t"},
		{"the name of an engine", "callers: [], service_name: redis", "resources: {q: {type: cache}}\n", apart, "services: {a: {image: x}}\n", "name-collision /seams/W/service_name@t"},
		{"the name of an engine, with include", "callers: [], service_name: redis", "resources: {q: {type: queue}}\n", apart, "include: [o.yaml]\nservices: {a: {image: x}}\n", "name-collision /seams/W/service_name@t"},
		{"the name of an engine that is managed", "callers: [], service_name: redis", "resources: {q: {type: cache, composition: cloud-managed}}\n", apart, "services: {a: {image: x}}\n", ""},
		{"an engine the file declares", "callers: []", "resources: {q: {type: cache}, r: {type: queue}}\n", apart, "services: {a: {image: x}, redis: {image: redis}}\n", ""},
	} {
		c := inputCase{name: "peers: " + p.name, text: head + entries + p.rest + "seams: {W: {provider: a, " + p.wagon + "}}\n" + on(p.target), compose: p.compose}
		if p.want != "" {
			c.want = []string{p.want}
		}
		out = append(out, c)
	}
	return append(out,
		inputCase{name: "a wagon Redis beside a local cache", text: head + "entries: {a: {language: rust}}\nresources: {q: {type: cache}}\nseams: {Redis: {}}\n" + on(compose+", seams: {Redis: container}"),
			compose: oneService, want: []string{"name-collision /seams/Redis@t"}},
		inputCase{name: "two peers of one name", text: head + "entries: {a: {language: rust}}\nseams: {V: {service_name: w}, W: {}}\n" + on(compose+", seams: {V: container, W: container}"),
			compose: oneService, want: []string{"name-collision /seams/W@t"}},
		inputCase{name: "one service for an entry and its peers", text: head + "entries: {a: {language: rust}}\nseams: {V: {}, W: {}}\n" + on(compose+", seams: {V: container, W: container}"),
			compose: "services: {b: {image: x}}\n", want: []string{missing}},
	)
}

// No hint about a singleton says to state that it is none, and each says what fits
// the reason.
func TestHintsOfReplicas(t *testing.T) {
	want := map[string]string{
		"a variable": "in place of the variable", "global": `as "replicated", with one replica`, "extends": "on the service itself",
		"perhaps included": "declare the service in this file", "two replicas": "state one replica",
		"extends, one count": `state "scale" as 1 on the service itself`, "include, none stated": "on the service itself",
		"include, one count": `state "deploy.replicas" as 1 and "deploy.mode" as "replicated" on the service itself`,
	}
	seen := 0
	for _, c := range composeCases() {
		for _, f := range Check(loaded(t, c.text), c.inputs(), EveryTarget()).Findings {
			if f.Code.String() != "compose.replicas" {
				continue
			}
			if strings.Contains(f.Diagnostic.Hint, "false") || strings.Contains(f.Diagnostic.Hint, `"singleton"`) || len(f.Fixes) > 0 {
				t.Errorf("%s: %s", c.name, f.Diagnostic.Hint)
			}
			if _, state, ok := strings.Cut(c.name, ", "); ok {
				seen++
				if !strings.Contains(f.Diagnostic.Hint, want[state]) {
					t.Errorf("%s: %s", c.name, f.Diagnostic.Hint)
				}
			}
		}
	}
	if seen < 2*len(want) {
		t.Errorf("only %d findings were looked at", seen)
	}
}

// The services a target needs and the names it takes come from one fact, how a
// wagon is served. With the fact changed under them, both rules follow it.
func TestOneServingFact(t *testing.T) {
	d := loaded(t, head+"entries: {a: {language: rust}, b: {language: rust}}\nseams: {V: {provider: a, callers: []}, W: {provider: b, callers: []}}\ntargets: {t: {runtime: docker-compose, entries: {}, seams: {V: container, W: container}}}\n")
	// The service of a lacks, and the name of W is taken.
	in := Inputs{Compose: &ComposeFile{Name: "compose.yaml", Data: []byte("services: {b: {image: x}, w: {image: x}}\n")}}
	run := func(change func(*TargetFacts)) []string {
		c := &check{d: d, in: in, work: &work{left: maxWork}, words: wordsFor(d)}
		c.facts = deriveFacts(d, nil, c.work)
		c.facts.deriveTargets(d, []string{"t"}, c.work)
		c.readCompose()
		target, _ := c.facts.Target("t")
		change(target)
		for _, rule := range append(slices.Clone(composeRules), namesOfPeers) {
			rule(c, target)
		}
		return told(ordered(c.findings))
	}
	same(t, run(func(*TargetFacts) {}), []string{"compose.service-missing !/seams/V@t", "name-collision /seams/W@t"})
	same(t, run(func(f *TargetFacts) {
		for _, wagon := range []string{"V", "W"} {
			f.serving[wagon] = known(Serving{Side: DerivedSide}, Origin{})
		}
	}), nil)
	// And the other way: the wagons are not placed at all, and the fact says peers.
	target := d.Targets["t"]
	target.Seams = map[string]definition.WagonPlacement{"V": definition.WagonInProcess, "W": definition.WagonInProcess}
	d.Targets["t"] = target
	same(t, run(func(*TargetFacts) {}), nil)
	same(t, run(func(f *TargetFacts) {
		for _, wagon := range []string{"V", "W"} {
			f.serving[wagon] = known(Serving{Side: DerivedSide, Peer: true}, Origin{})
		}
	}), []string{"compose.service-missing !/seams/V@t", "name-collision /seams/W@t"})
}

// A name whose text stands in more than one place is not told.
func TestSharedServiceName(t *testing.T) {
	d := loaded(t, head+"entries: {a: {}}\n"+local)
	for text, told := range map[string]bool{
		"services: {marker: {image: x}}\n":                  true,
		"x-name: &n marker\nservices:\n  *n : {image: x}\n": false,
	} {
		r := Check(d, Inputs{Compose: &ComposeFile{Name: "compose.yaml", Data: []byte(text)}}, EveryTarget())
		same(t, subjects(r.Findings), []string{"compose.service-missinglocal{entry a service}"})
		if strings.Contains(r.Diagnostics.Text(), "marker") != told {
			t.Errorf("got %s", r.Diagnostics.Text())
		}
	}
}

// The reader of the compose file stops at its limit, so how many findings there
// are in all is not known then.
func TestCutBesideManyFaultsOfTheFile(t *testing.T) {
	d := loaded(t, head+"entries: {a: {}}\ntargets: {t: {runtime: aws, backend: {bucket: b, lock_table: l}}}\n")
	for n, want := range map[int]string{101: "not everything was looked at, so there may be more findings than those shown", 100: "2 more findings are not shown", 99: ""} {
		text := "services:\n"
		for i := range n {
			text += fmt.Sprintf("  s%d: 1\n", i) // no service is a number
		}
		r := Check(d, Inputs{Compose: &ComposeFile{Name: "compose.yaml", Data: []byte(text)}}, EveryTarget())
		notice, region := "", false
		for _, f := range r.Diagnostics {
			switch f.Code {
			case "definition.findings-cut":
				notice = f.Message
			case "definition.region-required":
				region = true
			}
		}
		if notice != want || len(r.Diagnostics) != 100 {
			t.Errorf("%d faults: %d diagnostics and the notice %q, the region among them: %v", n, len(r.Diagnostics), notice, region)
		}
	}
}
