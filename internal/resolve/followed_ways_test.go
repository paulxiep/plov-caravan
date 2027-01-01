package resolve

import (
	"slices"
	"strings"
	"testing"
)

// wayCase is a definition for which an obvious change leads to something else.
type wayCase struct {
	refusedCase
	// then is the definition after that change, with all its findings. It is empty where
	// the change is the one that is offered.
	then     string
	thenWant []string
	// of is the finding of want whose ways out are looked at, and ways has what is found
	// after each of them, in any order. With no ways there must be none to take.
	of   string
	ways [][]string
}

func wayCases() []wayCase {
	const inSet, outside = "{provider: web, interface: billing, callers: [web]}", "{provider: web, interface: billing, callers: [web, far]}"
	wagon := func(language, other, seam, target string) string {
		return "entries: {web: {path: app, language: " + language + "}, " + other + "}\nseams: {Billing: " + seam + "}\n" + onOne(target)
	}
	const far, kt = "far: {path: far, language: rust}", "kt: {path: app, language: kotlin}"
	const beyond = "other: {path: other, language: rust}"
	across, unread, python := onT1.wagon("across-code-sets"), onT1.interfaceUnread(), onT1.wagon("python-provider-apart")
	kotlin, external := onT1.wagon("caller-no-sdk"), onT1.wagon("external")
	function, caller := onT1.wagon("function-provider"), onT1.wagon("function-caller")
	store := onT1.store("token")
	queue, db := onT1.localEngine("it", "/targets/t/composition/it/mode"), onT1.overridden("it")
	first, second := onT1.localEngine("a", "/resources/a"), onT1.localEngine("b", "/resources/b")
	needed := wrote("definition.interface-required", "", OfWagon, "Billing", "interface", "/seams/Billing")
	beside := onT1.access("web", 1, "jobs producer")
	received := onT1.access("web", 1, "jobs consumer")
	local := onT1.localEngine("it", "/resources/it/composition")
	volume := onT1.noType("volume", "it")
	mount, read := onT1.access("web", 0, "it mount"), onT1.access("web", 0, "it read")
	mysql := "entries: {web: {}}\nresources: {it: {type: db.sql, variant: mysql}}\n"

	return []wayCase{
		{refusedCase: refusedCase{name: "callers of other code taken out", text: wagon("rust", far, outside, onApart), want: []string{across}},
			then: wagon("rust", far, inSet, onApart), thenWant: []string{unread}, of: across, ways: [][]string{{unread}}},
		{refusedCase: refusedCase{name: "a volume named alone", text: usesOne("volume", "mount") + onOne(onPlain), want: []string{mount, volume}},
			then: usesOne("volume", "") + onOne(onPlain), thenWant: []string{volume}, of: mount, ways: [][]string{{volume}}},
		{refusedCase: refusedCase{name: "an override that says local", text: usesOne("cache", "") + onOne(onAWS+", composition: {it: oss-local}"), want: []string{onT1.localEngine("it", "/targets/t/composition/it")}},
			then: usesOne("cache", "") + onOne(onAWS+onManaged+", composition: {it: oss-local}"), thenWant: []string{onT1.localEngine("it", "/targets/t/composition/it")},
			of: onT1.localEngine("it", "/targets/t/composition/it"), ways: [][]string{nil}},
		{refusedCase: refusedCase{name: "an id that is no name of a setting", text: withSecret("token", "{from: store, id: /app/token}", onAWS), want: []string{store}},
			of: store, ways: [][]string{nil}},
		{refusedCase: refusedCase{name: "Python within callers of other code", text: wagon("python", far, outside, onApart), want: []string{across, python}},
			then: wagon("python", far, outside, onPlain), thenWant: []string{wrote("definition.caller-outside-code-set", "t", OfWagon, "Billing", "callers", "/seams/Billing/callers")}, of: python},
		{refusedCase: refusedCase{name: "two engines by one default", text: "entries: {web: {uses: [a, b]}}\nresources: {a: {type: cache}, b: {type: queue}}\n" + onOne(onAWS), want: []string{first, second}},
			then: "entries: {web: {uses: [a, b]}}\nresources: {a: {type: cache}, b: {type: queue}}\n" + onOne(onAWS+onManaged)},
		{refusedCase: refusedCase{name: "an interface that a caller needs", text: wagon("rust", kt, "{provider: web, interface: billing, callers: [kt]}", onApart), want: []string{noSDK("kt"), kotlin}},
			then: wagon("rust", kt, "{provider: web, callers: [kt]}", onApart), thenWant: []string{noSDK("kt"), needed, kotlin}, of: kotlin, ways: [][]string{{unread}}},
		{refusedCase: refusedCase{name: "Go in a container in place of a function", text: wagon("go", beyond, "{provider: web, callers: [web]}", onFunction), want: []string{function, caller}},
			then: wagon("go", beyond, "{provider: web, callers: [web]}", onAWS+", seams: {Billing: container}"), thenWant: []string{onT1.wagon("provider-apart")},
			of: function, ways: [][]string{nil}},
		{refusedCase: refusedCase{name: "an access beside the id", text: strings.Replace(namedBeside("", onPlain), "consumer", "producer", 1), want: []string{beside}},
			then: strings.Replace(namedBeside("", onPlain), "{resource: jobs, access: consumer}", "jobs", 1), thenWant: []string{wrote("definition.duplicate-item", "", OfEntry, "web", "uses jobs", "/entries/web/uses/1")},
			of: beside, ways: [][]string{nil}},
		{refusedCase: refusedCase{name: "a stage with no function left", text: wagon("go", beyond, "{provider: web, callers: [], function_stage: serve}", onFunction), want: []string{function}},
			then: wagon("go", beyond, "{provider: web, callers: [], function_stage: serve}", onAWS), thenWant: []string{wrote("definition.key-without-effect", "", OfWagon, "Billing", "function_stage", "/seams/Billing/function_stage")}},
		{refusedCase: refusedCase{name: "an external entry with no service", text: "entries: {web: {}}\n" + onOne(onPlain+", entries: {web: external}"), compose: "services: {other: {image: shop}}\n", want: []string{onT1.externalEntry("web")}},
			then: "entries: {web: {}}\n" + onOne(onPlain+", entries: {web: container}"), thenWant: []string{wrote("compose.service-missing", "t", OfEntry, "web", "service", "/entries/web")},
			of: onT1.externalEntry("web"), ways: [][]string{{wrote("compose.service-missing", "t", OfEntry, "web", "service", "/entries/web")}}},
		{refusedCase: refusedCase{name: "a mode with an engine beside it", text: usesOne("queue", "") + onOne(onAWS+", composition: {it: {mode: oss-local, variant: rabbitmq}}"), want: []string{queue}},
			then: usesOne("queue", "") + onOne(onAWS+", composition: {it: {mode: cloud-managed, variant: rabbitmq}}"), thenWant: []string{wrote("definition.variant-not-legal", "t", OfResource, "it", "variant", "/targets/t/composition/it/variant")},
			of: queue, ways: [][]string{nil}},
		{refusedCase: refusedCase{name: "an override over the same engine", text: mysql + onOne(onPlain+", composition: {it: {variant: mysql}}"), want: []string{db}},
			then: mysql + onOne(onPlain), thenWant: []string{onT1.property("it", "variant")}, of: db, ways: [][]string{nil}},
		{refusedCase: refusedCase{name: "a local and a managed queue", text: twoOf("a, b", "queue", "", ", composition: cloud-managed", onHybrid), want: []string{onT1.selectors("web", "queue")}},
			then: twoOf("a, b", "queue", ", variant: redis-streams", ", composition: cloud-managed", onHybrid), thenWant: []string{onT1.selectors("web", "queue")}},
		{refusedCase: refusedCase{name: "every caller taken out", text: wagon("go", beyond, "{provider: web, callers: [web]}", onFunction), want: []string{function, caller}},
			then: wagon("go", beyond, "{provider: web, callers: []}", onFunction), thenWant: []string{function}, of: caller, ways: [][]string{{function}}},
		{refusedCase: refusedCase{name: "an engine that another target runs", want: []string{local}, states: map[string]string{"here": "usable"},
			text: "entries: {web: {uses: [it]}}\nresources: {it: {type: cache, composition: oss-local}}\ntargets: {t: {" + onAWS + "}, here: {" + onPlain + "}}\n"},
			of: local, ways: [][]string{nil}},

		// Where a placement is offered, and where it is not.
		{refusedCase: refusedCase{name: "a function for a caller that cannot call one", text: calledOn("cli: {path: app, language: go}", "{provider: web, callers: [cli]}", onFunction), want: []string{caller}},
			of: caller, ways: [][]string{nil, nil}},
		{refusedCase: refusedCase{name: "an external wagon in Rust", text: providedBy("rust", onExternal), want: []string{external}}, of: external, ways: [][]string{nil, nil}},
		{refusedCase: refusedCase{name: "an external wagon in Python", text: providedBy("python", onExternal), want: []string{external}}, of: external, ways: [][]string{nil}},
		{refusedCase: refusedCase{name: "an external wagon in Go with a caller of other code", text: wagon("go", far, outside, onExternal), want: []string{external, across}}, of: external},

		// What the author names, and a target with nothing on it.
		{refusedCase: refusedCase{name: "no backend", text: "entries: {web: {}}\n" + onOne("runtime: aws, region: eu-west-1"), want: []string{onT1.backend()}}, of: onT1.backend(), ways: [][]string{nil}},
		{refusedCase: refusedCase{name: "no entry", text: "entries: {web: {}}\n" + onOne(onAWS+", entries: {}"), want: []string{onT1.noEntry()}}, of: onT1.noEntry(), ways: [][]string{nil, nil}},

		// What the name alone gives.
		{refusedCase: refusedCase{name: "receiving beside the id and a trigger", text: namedBeside(fromJobs, onHybrid+onManaged), want: []string{received}}, of: received, ways: [][]string{nil}},
		{refusedCase: refusedCase{name: "receiving beside the id alone", text: namedBeside("", onHybrid+onManaged), want: []string{received}}, of: received},
		{refusedCase: refusedCase{name: "reading a queue", text: usesOne("queue", "read") + onOne(onPlain), want: []string{notOfType("read"), read}}, of: read, ways: [][]string{nil}},
		{refusedCase: refusedCase{name: "reading a queue, by the rule", text: usesOne("queue", "read") + onOne(onPlain), want: []string{notOfType("read"), read}}, of: notOfType("read"), ways: [][]string{nil}},
	}
}

// Each of these has the findings that the change leads to, and its ways out lead to what
// is expected and change nothing on a target that the finding is not about.
func TestFollowedWaysOut(t *testing.T) {
	for _, c := range wayCases() {
		t.Run(c.name, func(t *testing.T) {
			r := c.check(t)
			c.judge(t, r)
			if c.then != "" {
				after := c.refusedCase
				after.text, after.want, after.states = c.then, c.thenWant, nil
				after.judge(t, after.check(t))
			}
			if c.of == "" {
				return
			}
			d := loaded(t, head+c.text)
			in := Inputs{Compose: composeFor(d)}
			if c.compose != "" {
				in.Compose.Data = []byte(c.compose)
			}
			i := slices.Index(toldWhole(r.Findings), c.of)
			if i < 0 {
				t.Fatalf("there is no %s", c.of)
			}
			var got, want []string
			from := startOf(t, head+c.text, in)
			for _, f := range r.Findings[i].Fixes {
				// What the author chooses leads to the same, whatever it is.
				f = tried(t, in, f)[0]
				next, err := from.made(t, f)
				if err != nil {
					t.Error(err)
					continue
				}
				got = append(got, wayTold(toldWhole(next.found)))
				after := Check(next.d, in, EveryTarget())
				for target, was := range r.built {
					if target != r.Findings[i].Target && !strings.HasPrefix(c.of, "definition.") && givenBytes(t, was) != givenBytes(t, after.built[target]) {
						t.Errorf("%+v changes the target %s", f.Edits, target)
					}
				}
			}
			for _, way := range c.ways {
				want = append(want, wayTold(way))
			}
			same(t, got, want)
		})
	}
}

// wayTold writes the findings after a way out.
func wayTold(found []string) string {
	if len(found) == 0 {
		return "nothing"
	}
	return strings.Join(slices.Sorted(slices.Values(found)), "; ")
}
