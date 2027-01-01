package resolve

import (
	"fmt"
	"math"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/definition"
	"github.com/paulxiep/caravan/internal/diag"
)

// placings are ways to place wagons, all of which are refused: how each of them is placed, and
// what the entries are that provide and call them. The first entry provides all.
var placings = map[string]struct {
	placement definition.WagonPlacement
	entry     func(i int, e *definition.Entry)
	code      diag.Code
}{
	"callers with other code": {definition.WagonContainer, func(i int, e *definition.Entry) { e.Path = new(fmt.Sprintf("x%d", i)) }, diag.TargetAcrossCodeSets},
	"a provider in Python":    {definition.WagonContainer, func(_ int, e *definition.Entry) { e.Language = new("python") }, diag.TargetPythonProviderApart},
	"a provider with no SDK":  {definition.WagonContainer, func(_ int, e *definition.Entry) { e.Language = new("kotlin") }, diag.TargetProviderNoSDK},
	"wagons of someone else":  {definition.WagonExternal, func(int, *definition.Entry) {}, diag.TargetExternal},
}

// manyPlacements has 200 entries that each call 200 wagons, and targets that each place some
// of the wagons.
func manyPlacements(targets, placed int, placement definition.WagonPlacement, entry func(int, *definition.Entry)) *definition.Definition {
	d := large(targets, 200)
	d.Seams = map[string]definition.Wagon{}
	for i := range 200 {
		d.Seams[fmt.Sprintf("W%d", i)] = definition.Wagon{Provider: new("e0"), Interface: new("i")}
		e := definition.Entry{Path: new("x"), Language: new("rust")}
		entry(i, &e)
		d.Entries[fmt.Sprintf("e%d", i)] = e
	}
	i := 0
	each(d.Targets, func(_ string, t *definition.Target) {
		t.Entries = map[string]definition.EntryPlacement{"e0": definition.EntryContainer}
		t.Seams = map[string]definition.WagonPlacement{}
		for range placed {
			t.Seams[fmt.Sprintf("W%d", i%200)] = placement
			i++
		}
	})
	return d
}

// The refusals of 1,000 targets take no more than half of the steps of a call. What such
// targets get names each caller of each wagon, which is more than one call may do, so the
// refusals run alone here. With 100 targets the whole call is within its steps.
func TestStepsOfTheRefusals(t *testing.T) {
	const targets, placed = 1000, 10
	for name, p := range placings {
		t.Run(name, func(t *testing.T) {
			count := func(found []Finding) (n int) {
				for _, f := range found {
					if f.Code == p.code {
						n++
					}
				}
				return n
			}
			d := manyPlacements(targets, placed, p.placement, p.entry)
			c := rulesAlone(d, Inputs{Compose: composeFor(d)}, math.MaxInt)
			c.work.left = maxWork / 2
			for _, id := range c.facts.targetIDs {
				one, _ := c.facts.Target(id)
				c.refuse(one)
			}
			if got := count(c.findings); c.work.exhausted() || got != targets*placed {
				t.Errorf("%d refusals, and no step is left: %t", got, c.work.exhausted())
			}
			t.Logf("%d steps for %d refusals", maxWork/2-c.work.left, targets*placed)

			d = manyPlacements(targets/10, placed, p.placement, p.entry)
			if got := count(Check(d, Inputs{Compose: composeFor(d)}, EveryTarget()).Findings); got != targets/10*placed {
				t.Errorf("a call for %d targets has %d refusals", targets/10, got)
			}
		})
	}
}

// An entry that names one thing again and again is looked at once, and not once for each
// item. Otherwise these items would take some gigabytes, with no step counted for them.
func TestManyItemsForOneThing(t *testing.T) {
	const items, most = 8000, 1 << 30
	for name, use := range map[string]definition.Use{"an access": {Grant: &definition.Grant{Resource: "b", Access: definition.AccessRead}}, "a secret": {ID: "s"}} {
		t.Run(name, func(t *testing.T) {
			d := loaded(t, head+"entries: {a: {}}\nresources: {b: {type: bucket}}\nsecrets: {s: {}}\n"+oneLocal)
			d.Entries["a"] = definition.Entry{Uses: slices.Repeat([]definition.Use{use}, items)}
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			found := every(t, d).Findings
			runtime.ReadMemStats(&after)
			if len(found) < items {
				t.Errorf("%d findings for %d items", len(found), items)
			}
			if took := after.TotalAlloc - before.TotalAlloc; took > most {
				t.Errorf("it takes %d MiB", took>>20)
			}
		})
	}
}

// manyAlike are definitions in which one thing is refused many times, and each time the ways out
// ask about something that all of them share. A part is there once for each number, in place of N.
var manyAlike = map[string]struct {
	entry, resource, override, target string
	code                              diag.Code
	fixes                             int // of each finding
}{
	"a shared queue":                           {"eN: {uses: [a, bN]}", "bN: {type: queue, variant: rabbitmq}", "", "", diag.TargetSelectorConflict, 2},
	"a shared queue beside managed ones":       {"eN: {uses: [a, bN]}", "bN: {type: queue}", "bN: cloud-managed", "", diag.TargetSelectorConflict, 2},
	"a shared queue that changes with another": {"eN: {uses: [a, bN, cN]}", "bN: {type: queue}, cN: {type: queue, variant: rabbitmq}", "", "", diag.TargetSelectorConflict, 1},
	"local engines beside other overrides":     {"", "bN: {type: queue}, cN: {type: queue}", "cN: cloud-managed", "", diag.TargetLocalEngine, 1},
	"targets without an entry":                 {"eN: {}", "", "", "uN: {" + onCloud + ", entries: {}}", diag.TargetNoEntry, 2},
}

// What many refusals ask about the same thing is worked out once, and not by each again. The
// whole call is measured, with the refusals in it, and is within the steps of a call.
func TestStepsOfManyAlike(t *testing.T) {
	for name, m := range manyAlike {
		t.Run(name, func(t *testing.T) {
			made := func(part string, n int) string {
				var all []string
				for i := range n {
					if part != "" {
						all = append(all, strings.ReplaceAll(part, "N", fmt.Sprint(i)))
					}
				}
				return strings.Join(all, ", ")
			}
			steps := func(n int) int {
				target := passing
				if m.code == diag.TargetLocalEngine {
					target = onAWS + ", default_composition: oss-local"
				}
				d := loaded(t, head+"entries: {x: {}, "+made(m.entry, n)+"}\nresources: {a: {type: queue}, z: {type: bucket, composition: cloud-managed}, "+made(m.resource, n)+"}\n"+
					"targets: {t: {"+target+", composition: {z: cloud-managed, "+made(m.override, n)+"}}, "+made(m.target, n)+"}\n")
				in := Inputs{Compose: composeFor(d)}
				c := newCheck(d, in, EveryTarget(), math.MaxInt)
				for which, r := range map[string]Result{"without a limit": c.run(EveryTarget()), "within the steps of a call": Check(d, in, EveryTarget())} {
					got := 0
					for _, f := range r.Findings {
						if f.Code == m.code && len(f.Fixes) == m.fixes {
							got++
						}
					}
					if got < n {
						t.Errorf("%s, %d of %d have %d fixes: %s", which, got, n, m.fixes, r.Diagnostics.Text()[:min(300, len(r.Diagnostics.Text()))])
					}
				}
				return math.MaxInt - c.work.left
			}
			few, many := steps(1000), steps(4000)
			if many > 5*few {
				t.Errorf("1,000 take %d steps, and 4,000 take %d", few, many)
			}
			t.Logf("%d steps, and %d", few, many)
		})
	}
}

// Where nothing is refused, what the refusals look at on a target follows what it runs. Each target
// here runs something else, or the same few, and the definition has many entries that it does not.
func TestStepsOfCleanTargets(t *testing.T) {
	const n = "N"
	each := func(count int, part string) string {
		var all []string
		for i := range count {
			all = append(all, strings.ReplaceAll(part, n, fmt.Sprint(i)))
		}
		return strings.Join(all, ", ")
	}
	callers := "[x]"
	clean := func(t *testing.T, count int, entry, target string) int {
		t.Helper()
		d := loaded(t, head+"entries: {x: {path: app, language: go}, p: {path: app, language: rust, uses: [jobs]}, "+each(count, entry)+"}\n"+
			"resources: {jobs: {type: queue}}\nseams: {W: {provider: p, callers: "+callers+"}}\ntargets: {"+each(count, target)+"}\n")
		in := Inputs{Compose: composeFor(d)}
		c := newCheck(d, in, EveryTarget(), math.MaxInt)
		for which, r := range map[string]Result{"without a limit": c.run(EveryTarget()), "within the steps of a call": Check(d, in, EveryTarget())} {
			if len(r.Findings) > 0 || len(r.built) != count {
				t.Errorf("%s, %d of %d targets have a result: %s", which, len(r.built), count, r.Diagnostics.Text()[:min(300, len(r.Diagnostics.Text()))])
			}
		}
		return math.MaxInt - c.work.left
	}
	const onCloudManaged = onAWS + ", default_composition: cloud-managed"
	for _, c := range []struct{ name, entry, target string }{
		{"one entry each", "eN: {uses: [jobs]}", "tN: {" + onCompose + ", entries: {eN: container}}"},
		{"an entry that asks for nothing", "eN: {uses: [jobs], triggers: [{queue: {from: jobs}}]}", "tN: {" + onCompose + ", entries: {x: container}}"},
		{"singletons elsewhere", "eN: {singleton: true}", "tN: {" + onCloudManaged + ", entries: {x: container}}"},
		{"what serves a wagon of an entry that is left out", "eN: {language: go, uses: [jobs]}", "tN: {" + onCompose + ", entries: {x: container}, seams: {W: container}}"},
	} {
		t.Run(c.name, func(t *testing.T) {
			few, many := clean(t, 1000, c.entry, c.target), clean(t, 4000, c.entry, c.target)
			if many > 5*few {
				t.Errorf("1,000 take %d steps, and 4,000 take %d", few, many)
			}
			t.Logf("%d steps, and %d", few, many)
		})
	}
	// These grow with targets and entries together, as what the targets get does. They have to fit
	// into a call at a size at which that alone nearly fills it. A target with no list runs every
	// entry, and those that ask for nothing cost the refusals nothing.
	t.Run("no list, and entries that ask for nothing", func(t *testing.T) {
		t.Logf("%d steps", clean(t, 430, "eN: {}", "tN: {"+onCompose+"}"))
	})
	t.Run("callers of a wagon on other targets", func(t *testing.T) {
		const count = 2500
		callers = "[x, " + each(count, "eN") + "]"
		t.Logf("%d steps", clean(t, count, "eN: {path: app, language: go}", "tN: {"+onCompose+", entries: {x: container}, seams: {W: container}}"))
	})
}

// A serving side uses the provider's code. Its target skips the provider's triggers
// when the provider itself is left out, so those triggers cost no steps per target.
func TestStepsSkipTriggersOfOmittedProvider(t *testing.T) {
	const n = 2500
	var b strings.Builder
	b.WriteString(head + "entries:\n  web: {path: app, language: go}\n  p:\n    path: app\n    language: rust\n    triggers:\n")
	for i := range n {
		fmt.Fprintf(&b, "      - cron: {schedule: '0 9 * * 1', path: /job%d}\n", i)
	}
	b.WriteString("seams: {W: {provider: p, callers: [web]}}\ntargets:\n")
	for i := range n {
		fmt.Fprintf(&b, "  t%d: {runtime: docker-compose, entries: {web: container}, seams: {W: container}}\n", i)
	}
	d := loaded(t, b.String())
	r := Check(d, Inputs{Compose: composeFor(d)}, EveryTarget())
	if len(r.Findings) != 0 || len(r.built) != n {
		t.Fatalf("built %d of %d: %s", len(r.built), n, r.Diagnostics.Text())
	}
}

// A target names the callers that it runs, in their order, whether it looks for them among the
// callers or, where that is less, among what it runs. Another entry in the same language is none.
func TestCallersThatCannotCall(t *testing.T) {
	for _, c := range []struct {
		code                        diag.Code
		language, target, placement string
	}{
		{diag.TargetFunctionCaller, "go", onCloud, "function"},
		{diag.TargetCallerNoSDK, "kotlin", onCompose, "container"},
	} {
		t.Run(c.language, func(t *testing.T) {
			told := func(callers string) string {
				entries := "p: {path: app, language: rust}"
				for _, id := range []string{"a", "n", "z", "o1", "o2", "o3", "o4", "o5", "o6"} {
					entries += ", " + id + ": {path: app, language: " + c.language + "}"
				}
				d := loaded(t, head+"entries: {"+entries+"}\nseams: {W: {provider: p, callers: ["+callers+"]}}\n"+
					"targets: {t: {"+c.target+", entries: {a: container, n: container, z: container}, seams: {W: "+c.placement+"}}}\n")
				for _, f := range Check(d, Inputs{Compose: composeFor(d)}, EveryTarget()).Findings {
					if f.Code == c.code {
						return f.Diagnostic.Text()
					}
				}
				t.Fatalf("no %s", c.code)
				return ""
			}
			few, many := told("z, a"), told("z, a, o1, o2, o3, o4, o5, o6")
			if few != many || !strings.Contains(few, `"a"`) || !strings.Contains(few, `"z"`) || strings.Contains(few, `"n"`) {
				t.Errorf("of two callers:\n%s\nof eight, two of them on the target:\n%s", few, many)
			}
			t.Log(few)
		})
	}
}
