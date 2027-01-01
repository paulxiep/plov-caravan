package resolve

import (
	"fmt"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/display"
)

// composeText checks a definition of the entries given, on one Compose target, with a
// compose file.
func composeText(t *testing.T, entries, target, services string) Result {
	t.Helper()
	d := loaded(t, head+entries+"targets: {t: {runtime: docker-compose"+target+"}}\n")
	in := Inputs{Compose: &ComposeFile{Name: "compose.yaml", Data: []byte(services)}}
	return Check(d, in, EveryTarget())
}

// A peer needs the service of its provider to be there. How many replicas and which
// ports that service has are matters of the provider's own entry, where a target runs it.
func TestPeerNeedsPresenceAlone(t *testing.T) {
	entries := "entries: {a: {language: rust, singleton: true, triggers: [{http: {port: 81}}]}}\nseams: {W: {callers: []}}\n"
	const missing, undecided = "compose.service-missing !/seams/W@t", "compose.undecided !/seams/W@t"
	const two, included, none = "services: {a: {image: x, scale: 2}}\n", "include: [o.yaml]\nservices: {b: {image: x}}\n", "services: {b: {image: x}}\n"
	for _, c := range []struct {
		target, services string
		want             []string
	}{
		{", entries: {}, seams: {W: container}", two, nil},
		{", entries: {a: external}, seams: {W: container}", two, []string{"target.external /targets/t/entries/a@t"}},
		{", entries: {a: external}", none, []string{"target.external /targets/t/entries/a@t"}},
		{", entries: {}, seams: {W: container}", included, []string{undecided, "compose.undecided /seams/W@t"}},
		{", entries: {}, seams: {W: container}", none, []string{missing}},
		// The control: the entry runs.
		{", entries: {a: container}, seams: {W: container}", two, []string{"compose.replicas /entries/a/singleton@t", "compose.port /entries/a/triggers/0/http/port@t"}},
		{", entries: {a: container}, seams: {W: container}", included, []string{"compose.replicas /entries/a/singleton@t", "compose.undecided /seams/W@t"}},
	} {
		same(t, told(composeText(t, entries, c.target, c.services).Findings), c.want)
	}
}

// A text of the compose file that is in more than one place is not said, and no advice
// is made from it. The control states the same plainly.
func TestSharedComposeText(t *testing.T) {
	port := "entries: {a: {triggers: [{http: {}}]}}\n"
	one := "entries: {a: {triggers: [{http: {port: 9}}]}}\n"
	single := "entries: {a: {singleton: true}}\n"
	for _, c := range []struct{ name, entries, services, control, never string }{
		{"a port by an alias", one, "x-s: &s 4444\nservices: {a: {expose: [*s ]}}\n", "services: {a: {expose: [4444]}}\n", "4444"},
		{"ports by an alias", port, "x-s: &s 4444\nservices: {a: {expose: [*s , 80]}}\n", "services: {a: {expose: [4444, 80]}}\n", "4444"},
		{"a port by a merge", one, "x-s: &s {expose: [4444]}\nservices: {a: {<<: *s }}\n", "services: {a: {expose: [4444]}}\n", "4444"},
		{"a port that is stated twice", one, "x-s: &s 4444\nservices: {a: {expose: [4444, *s ]}}\n", "services: {a: {expose: [4444, 4444]}}\n", "4444"},
		{"a count by an alias", single, "x-s: &s 4444\nservices: {a: {scale: *s }}\n", "services: {a: {scale: 4444}}\n", "4444"},
		{"a count by a merge", single, "x-s: &s {scale: 4444}\nservices: {a: {<<: *s }}\n", "services: {a: {scale: 4444}}\n", "4444"},
		{"a port of the environment", one, "services: {a: {environment: {PIN: &p 4711}, expose: [*p ]}}\n", "services: {a: {environment: {PIN: 4711}, expose: [4711]}}\n", "4711"},
		{"a count of the environment", single, "services: {a: {environment: {PIN: &p 4711}, scale: *p }}\n", "services: {a: {environment: {PIN: 4711}, scale: 4711}}\n", "4711"},
		{"a name by a merge", single, "x-env: &e {hunter2: }\nservices: {<<: *e }\n", "services: {hunter2: {}}\n", "hunter2"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, control := composeText(t, c.entries, "", c.services), composeText(t, c.entries, "", c.control)
			if len(r.Findings) != 1 || len(control.Findings) != 1 || r.Findings[0].Code != control.Findings[0].Code {
				t.Fatalf("got %s\nand %s", r.Diagnostics.Text(), control.Diagnostics.Text())
			}
			if strings.Contains(r.Diagnostics.Text(), c.never) || strings.Contains(fmt.Sprint(r.Findings[0].Fixes), c.never) {
				t.Errorf("%s is said: %s", c.never, r.Diagnostics.Text())
			}
			if !strings.Contains(control.Diagnostics.Text(), c.never) {
				t.Errorf("the control does not say %s: %s", c.never, control.Diagnostics.Text())
			}
		})
	}
}

// Two ports are more than one, whatever else a service may have.
func TestSeveralPortsBesideSomethingOpen(t *testing.T) {
	entries := "entries: {a: {triggers: [{http: {}}]}}\n"
	const several, open = "compose.port /entries/a/triggers/0/http@t", "compose.undecided /entries/a/triggers/0/http@t"
	for service, want := range map[string]string{
		"expose: [80, 81, '${P}']": several, "expose: [80, 81], extends: b": several, "expose: ['80-90', '${P}']": several,
		"expose: [80, '${P}']": open, "expose: [80, 80, '${P}']": open, "expose: [80], extends: b": open, "expose: ['${P}']": open,
	} {
		r := composeText(t, entries, "", "services: {b: {image: x}, a: {image: x, "+service+"}}\n")
		same(t, told(r.Findings), []string{want})
		if strings.Contains(r.Diagnostics.Text(), " 0") {
			t.Errorf("a port that is a variable is a number: %s", r.Diagnostics.Text())
		}
	}
}

// What a hint says of the replicas mends the service: each case has the service as the
// hint would make it, which has no finding.
func TestHintsOfReplicasMend(t *testing.T) {
	for _, c := range []struct{ service, hint, mended string }{
		{"deploy: {mode: '${M}', replicas: 1}", `in the compose file, write "replicated" in place of the variable in "deploy.mode"`, "deploy: {mode: replicated, replicas: 1}"},
		{"deploy: {mode: '${M}'}", `in the compose file, write "replicated" in place of the variable in "deploy.mode", with one replica`, "deploy: {mode: replicated, replicas: 1}"},
		{"deploy: {mode: '${M}', replicas: '${N}'}", `in the compose file, write the number 1 in place of the variable in "deploy.replicas", and write "replicated" in place of the variable in "deploy.mode"`, "deploy: {mode: replicated, replicas: 1}"},
		{"deploy: {replicas: '${N}'}", `in the compose file, write the number 1 in place of the variable in "deploy.replicas"`, "deploy: {replicas: 1}"},
		{"scale: '${N}'", `in the compose file, write the number 1 in place of the variable in "scale"`, "scale: 1"},
		{"scale: 1, deploy: {replicas: '${N}'}", `in the compose file, write the number 1 in place of the variable in "deploy.replicas"`, "scale: 1, deploy: {replicas: 1}"},
		{"scale: 0, deploy: {replicas: '${N}'}", `in the compose file, write the number 0 in place of the variable in "deploy.replicas"`, "scale: 0, deploy: {replicas: 0}"},
		{"scale: '${N}', deploy: {replicas: '${N}'}", `in the compose file, write the number 1 in place of the variable in "deploy.replicas", and write the number 1 in place of the variable in "scale"`, "scale: 1, deploy: {replicas: 1}"},
		{"deploy: {mode: global}", `in the compose file, state "deploy.mode" as "replicated", with one replica`, "deploy: {mode: replicated, replicas: 1}"},
		{"deploy: {mode: global, replicas: 1}", `in the compose file, state "deploy.mode" as "replicated"`, "deploy: {mode: replicated, replicas: 1}"},
		{"extends: b", `in the compose file, state "scale" as 1, "deploy.replicas" as 1 and "deploy.mode" as "replicated" on the service itself`, "extends: b, scale: 1, deploy: {mode: replicated, replicas: 1}"},
		{"extends: b, deploy: {replicas: 1}", `in the compose file, state "scale" as 1 and "deploy.mode" as "replicated" on the service itself`, "extends: b, scale: 1, deploy: {mode: replicated, replicas: 1}"},
		{"extends: b, deploy: {mode: replicated}", `in the compose file, state "scale" as 1 and "deploy.replicas" as 1 on the service itself`, "extends: b, scale: 1, deploy: {mode: replicated, replicas: 1}"},
		{"extends: b, deploy: {replicas: '${N}'}", `in the compose file, state "scale" as 1, "deploy.replicas" as 1 and "deploy.mode" as "replicated" on the service itself`, "extends: b, scale: 1, deploy: {mode: replicated, replicas: 1}"},
		{"extends: b, scale: '${N}'", `in the compose file, state "scale" as 1, "deploy.replicas" as 1 and "deploy.mode" as "replicated" on the service itself`, "extends: b, scale: 1, deploy: {mode: replicated, replicas: 1}"},
		{"scale: 2", `in the compose file, state one replica in "scale"`, "scale: 1"},
	} {
		on := func(service string) Result {
			return composeText(t, "entries: {a: {singleton: true}}\n", "", "services: {b: {image: x}, a: {image: x, "+service+"}}\n")
		}
		r := on(c.service)
		same(t, told(r.Findings), []string{"compose.replicas /entries/a/singleton@t"})
		if got := r.Diagnostics[0].Hint; got != c.hint {
			t.Errorf("%s:\ngot  %s\nwant %s", c.service, got, c.hint)
		}
		same(t, told(on(c.mended).Findings), nil)
	}
	// None is no more than one.
	for _, service := range []string{"scale: 0", "deploy: {replicas: 0}"} {
		same(t, told(composeText(t, "entries: {a: {singleton: true}}\n", "", "services: {a: {image: x, "+service+"}}\n").Findings), nil)
	}
}

// The words around the fixes are those for the fixes that are left.
func TestWordsOfTheFixesThatAreLeft(t *testing.T) {
	const target = "targets: {t: {runtime: docker-compose, entries: {}}}\n"
	for _, c := range []struct{ name, text, hint string }{
		{"both triggers can go", "entries: {a: {triggers: [{http: {port: 80}}, {http: {}}]}}\n",
			"the two state different things, so decide which one stays: remove trigger 1, or remove trigger 2"},
		{"one of them has an anchor", "entries: {a: {triggers: [{http: {port: &p 80}}, {http: {}}, {queue: {from: q, batch: *p }}]}}\nresources: {q: {type: queue}}\n",
			"the two state different things; if the other is the one to keep, remove trigger 2"},
		{"the id can go, and the source cannot change", "entries: {a: {}}\nsecrets: {s: {from: env, id: x}}\n",
			`remove "id"; to read the secret from a store is not supported yet`},
		{"the source has an anchor", "entries: {a: {}}\nsecrets: {r: {from: &f env}, s: {from: *f , id: x}}\n", `remove "id"; to read the secret from a store is not supported yet`},
	} {
		r := every(t, loaded(t, head+c.text+target))
		if len(r.Diagnostics) != 1 {
			t.Fatalf("%s: got %s", c.name, r.Diagnostics.Text())
		}
		if got := r.Diagnostics[0].Hint; got != c.hint {
			t.Errorf("%s:\ngot  %s\nwant %s", c.name, got, c.hint)
		}
	}
}

// A hint at shared text gives the rule, and why it gives no edit.
func TestReasonAtSharedText(t *testing.T) {
	plain := "entries: {a: {uses: [q, {resource: q, access: read}]}}\nresources: {q: {type: queue}}\n" + local
	shared := strings.Replace(plain, "uses: ", "uses: &u ", 1)
	const refused = "target.access-level /entries/a/uses/1/access@local"
	one, other := whatElse(t, every(t, loaded(t, head+plain)), refused).Diagnostics, whatElse(t, every(t, loaded(t, head+shared)), refused).Diagnostics
	if len(one) != 1 || len(other) != 1 || strings.Contains(one[0].Hint, display.EditReachesFurther) || !strings.HasSuffix(other[0].Hint, "; "+display.EditReachesFurther) {
		t.Errorf("got %s\nand %s", one.Text(), other.Text())
	}
	// A hint that is a rule wherever it stands, and one about the compose file.
	for _, c := range []struct{ entries, services string }{
		{"entries: {a: {language: &l kotlin}, b: {language: *l }}\nseams: {W: {provider: a, callers: [], interface: i}}\n", "services: {a: {image: x}, b: {image: x}}\n"},
		{"entries: {a: &a {}, b: *a }\n", "services: {b: {image: x}}\n"},
	} {
		if r := composeText(t, c.entries, "", c.services); len(r.Findings) != 1 || !strings.HasSuffix(r.Diagnostics[0].Hint, "; "+display.EditReachesFurther) {
			t.Errorf("got %s", r.Diagnostics.Text())
		}
	}
}

func TestSameQueueTriggers(t *testing.T) {
	for batch, want := range map[string]string{"1": "the two state the same: remove trigger 2", "2": "the two state different things, so decide which one stays: remove trigger 1, or remove trigger 2"} {
		d := loaded(t, head+"entries: {a: {triggers: [{queue: {from: q}}, {queue: {from: q, batch: "+batch+"}}]}}\nresources: {q: {type: queue}}\n"+local)
		r := every(t, d)
		if batch != "1" {
			r = whatElse(t, r, "target.queue-batch /entries/a/triggers/1/queue/batch@local")
		}
		if len(r.Diagnostics) != 1 || r.Diagnostics[0].Hint != want {
			t.Errorf("batch %s: %s", batch, r.Diagnostics.Text())
		}
	}
}

// Two peers of one name, and a peer with the name of an engine, need no compose file to
// be seen.
func TestNamesWithoutAFile(t *testing.T) {
	d := loaded(t, head+"entries: {a: {language: rust}}\nresources: {q: {type: cache}}\nseams: {Redis: {}, V: {service_name: w}, W: {}, X: {}}\ntargets: {t: {runtime: docker-compose, seams: {Redis: container, V: container, W: container, X: container}}}\n")
	names := []string{"name-collision /seams/Redis@t", "name-collision /seams/W@t"}
	for name, c := range map[string]struct {
		file  *ComposeFile
		other string
	}{
		"absent":    {nil, "compose.required /targets/t@t"},
		"malformed": {&ComposeFile{Name: "compose.yaml", Data: []byte("services: 1\n")}, "compose.syntax /services"},
	} {
		t.Run(name, func(t *testing.T) {
			same(t, told(Check(d, Inputs{Compose: c.file}, EveryTarget()).Findings), append([]string{c.other}, names...))
		})
	}
}

// An entry with one alias below it keeps its name in what is said of all else below it.
// The control writes the name itself as an alias.
func TestEntryKeepsItsName(t *testing.T) {
	text := func(name string) string {
		return "caravan: \"0.1\"\nname: &k shop-api\noutput_dir: &o src\nentries: {" + name + ": {path: *o , language: rust, singleton: false, uses: [zz, v, v, {resource: q, access: read}], " +
			"triggers: [{http: {port: 9}}, {http: {}}, {queue: {from: v}}, {cron: {schedule: x, path: /t, timezone: Mars}}]}}\n" +
			"resources: {q: {type: queue}, v: {type: cache}}\ntargets: {t: {runtime: docker-compose}}\n"
	}
	in := inputCase{compose: "services: {shop-api: {image: x, expose: [80, 81]}}\n", files: []string{"src/Cargo.toml"}}.inputs()
	r := Check(loaded(t, text("shop-api")), in, EveryTarget())
	if len(r.Findings) < 10 {
		t.Errorf("only %d findings", len(r.Findings))
	}
	for _, f := range r.Findings {
		if d := f.Diagnostic; !strings.HasPrefix(f.Pointer, "/entries/shop-api/") || d.Pointer != f.Pointer || !strings.Contains(d.Message, `the entry "shop-api"`) {
			t.Errorf("the name is not kept: %s %s", d.Pointer, d.Text())
		}
	}
	control := Check(loaded(t, text("*k ")), in, EveryTarget())
	same(t, told(control.Findings), told(r.Findings))
	for _, f := range control.Findings {
		if d := f.Diagnostic; d.Pointer != "/entries" || strings.Contains(d.Text(), "shop-api") {
			t.Errorf("the name is said: %s %s", d.Pointer, d.Text())
		}
	}
}

// A wagon placed apart whose provider is no entry says nothing of the code its callers
// have, and hides no other fault.
func TestUnknownProviderOfAWagonPlacedApart(t *testing.T) {
	text := "entries: {a: {path: a, language: rust, uses: [{resource: q, access: read}]}, b: {path: b, language: rust}}\nresources: {q: {type: queue}}\nseams: {W: {provider: %s, callers: [a, b]}}\n"
	const services, target = "services: {a: {image: x}, b: {image: x}, w: {image: x}}\n", ", seams: {W: container}"
	const access, level = "access-not-allowed /entries/a/uses/0/access", "target.access-level /entries/a/uses/0/access@t"
	same(t, told(composeText(t, fmt.Sprintf(text, "zz"), target, services).Findings), []string{access, level, "unknown-reference /seams/W/provider"})
	same(t, told(composeText(t, fmt.Sprintf(text, "a"), target, services).Findings), []string{access, level, "interface-required /seams/W", "target.across-code-sets /targets/t/seams/W@t"})
}

// A hint about the call says nothing of the text of the definition, whatever is shared in it.
func TestReasonNotForTheCall(t *testing.T) {
	d := loaded(t, head+"entries: {a: {}}\ntargets: {local: &t {runtime: docker-compose}, other: *t }\n")
	r := Check(d, Inputs{}, OneTarget("x"))
	if len(r.Diagnostics) != 1 || r.Diagnostics[0].Code != diag.DefinitionUnknownTarget.String() || strings.Contains(r.Diagnostics[0].Hint, display.EditReachesFurther) {
		t.Errorf("got %s", r.Diagnostics.Text())
	}
}

// The edit that leaves a wagon only the callers with its provider's code is told with
// what it costs: the callers are read on every target.
func TestNarrowingCallersSaysItsCost(t *testing.T) {
	r := every(t, loaded(t, head+"entries: {a: {path: a, language: rust}, b: {path: b, language: rust}}\nseams: {W: {provider: a, interface: w.yaml}}\n"+local))
	const want = `list in "callers" only entries that share the provider's code, which takes the wagon from its other callers on every target that has them; the other way, to place the wagon apart, is not supported yet for a caller with other code`
	if len(r.Diagnostics) != 1 || r.Diagnostics[0].Code != diag.DefinitionCallerOutsideCodeSet.String() || r.Diagnostics[0].Hint != want {
		t.Errorf("got %s", r.Diagnostics.Text())
	}
}

// With three triggers of a kind, taking the first out leaves the third beside the second.
// So only the second is told that the first could go.
func TestThirdTriggerOfAKind(t *testing.T) {
	const decide, other = "the two state different things, so decide which one stays: remove trigger 1, or remove trigger 2",
		"the two state different things; if the other is the one to keep, remove trigger 3"
	for triggers, refused := range map[string][]string{
		"[{http: {port: 80}}, {http: {port: 81}}, {http: {port: 82}}]":                     nil,
		"[{queue: {from: q}}, {queue: {from: q, batch: 5}}, {queue: {from: q, batch: 7}}]": {"target.queue-batch /entries/a/triggers/1/queue/batch@local", "target.queue-batch /entries/a/triggers/2/queue/batch@local"},
	} {
		text := head + "entries: {a: {triggers: " + triggers + "}}\nresources: {q: {type: queue}}\n" + local
		in := Inputs{Compose: &ComposeFile{Name: "compose.yaml", Data: []byte("services: {a: {image: x, expose: [80, 81, 82]}}\n")}}
		got := whatElse(t, Check(loaded(t, text), in, EveryTarget()), refused...)
		if len(got.Findings) != 2 || got.Findings[0].Diagnostic.Hint != decide || got.Findings[1].Diagnostic.Hint != other {
			t.Fatalf("%s: got %s", triggers, got.Diagnostics.Text())
		}
		if first, second := len(got.Findings[0].Fixes), len(got.Findings[1].Fixes); first != 2 || second != 1 {
			t.Errorf("%s: the findings have %d and %d fixes", triggers, first, second)
		}
		for _, f := range got.Findings {
			for _, fix := range f.Fixes {
				if err := follow(t, text, in, f, fix); err != nil {
					t.Errorf("%s: %s\nthe fix %+v: %v", triggers, f.Diagnostic.Text(), fix.Edits, err)
				}
			}
		}
	}
}
