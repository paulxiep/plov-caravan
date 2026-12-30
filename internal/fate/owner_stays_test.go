package fate

import (
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/edit"
)

// The secret b would leave its name, and what it is offered waits for something else. So its
// name is not free, and a is not offered it.
func TestNameOfAnOfferThatWaitsIsNotFree(t *testing.T) {
	for name, rest := range map[string]string{
		"a trigger asks for a queue":    "entries: {api: {uses: [a, b], triggers: [{queue: {from: c}}]}, web: {}}\nresources: {c: {type: cache}, jobs: {type: queue}}\nsecrets: {a: {from: env, path: B}, b: {from: env, path: QUEUE_URL}}\n",
		"a wagon asks for its provider": "entries: {api: {uses: [a, b]}, web: {}}\nresources: {db: {type: cache}}\nsecrets: {a: {from: env, path: B}, b: {from: env, path: REDIS_URL}}\nseams: {W: {impl: x, uses: [db]}}\n",
		"the entry gets an unread name": "entries: {api: {uses: [a, b, f]}, web: {}}\nresources: {f: {type: cache, settings: 5}}\nsecrets: {a: {from: env, path: B}, b: {from: env, path: FREE}}\n",
		"its new name has an owner":     "entries: {api: {uses: [a, b, c]}, web: {}}\nsecrets: {a: {from: env, path: B}, b: {from: env, path: C}, c: {from: env}}\n",
	} {
		text := "name: s\n" + rest + twoPlaced
		waits := func(id string) decision { return decision{pathOf(id), 0, nil, []string{`rename "path"`}} }
		ruledSo(t, name, text, waits("a"), waits("b"))
		saysAlike(t, name, text, waits("a"), waits("b"))
		followedSafely(t, name, text)
	}
}

// A file that is judged again gets the same answer, and so does each finding after a change
// that has nothing to do with it.
func TestJudgedAgain(t *testing.T) {
	const text = "name: s\nentries: {api: {uses: [a, b, c, e, g, h, last]}, web: {uses: [w]}}\n" +
		"secrets: {a: {from: env, path: B}, b: {from: env, path: A}, c: {from: env, path: END}, last: {from: env, name: END}, e: {from: env, path: SAME}, g: {from: env, path: SAME}, h: {from: env, path: FREE}, w: {from: env, path: A}}\n" +
		"seams: {W: {impl: x, provider: web}}\n" + twoPlaced
	both := []string{`the secret "e"`, `the secret "g"`}
	all := []decision{changedWith("a"), changedWith("b"), ownedBy("c", `the secret "last"`), contested("e", both...), contested("g", both...), offered("h"), offered("w")}
	s := ruledSo(t, "the file", text, all...)
	var hits []hit
	for _, f := range s.found {
		hits = append(hits, f.hit)
	}
	for i, again := range s.f.meet(hits) {
		if again.hint() != s.told[i].hint() || len(again.offers) != len(s.told[i].offers) {
			t.Errorf("%s: first %s\nand then %s", label(s.found[i]), s.told[i].hint(), again.hint())
		}
	}
	for i, f := range s.found {
		for k := range s.told[i].offers {
			after := s.next(t, s.edits(t, i, k))
			for _, id := range []string{"a", "b", "c", "e", "g", "h", "w"} {
				if f.names[0] == id && f.row.id == "secret-path-environment" {
					continue
				}
				if was, is := told(t, s, pathOf(id)).hint(), told(t, after, pathOf(id)).hint(); was != is {
					t.Errorf("after %s the finding of %s says\n%s\nand before\n%s", label(f), id, is, was)
				}
			}
		}
	}
	followedSafely(t, "the file", text)
}

// What one offer takes out of a list no other shown offer writes, or writes a part of.
func TestItemThatGoesIsNotWritten(t *testing.T) {
	for name, text := range map[string]string{
		"a trigger for a resource that goes":   "{entries: {api: {triggers: [{queue: {from: ev}}, {http: {path: /x}}]}}, resources: {ev: {type: stream}, jobs: {type: queue}}}",
		"a trigger that is there twice":        "{entries: {api: {triggers: [{http: {port: 1, path: /a}}, {http: {port: 1, path: /b}}]}}}",
		"a trigger with two keys and a stream": "{entries: {api: {triggers: [{queue: {from: ev}, http: {path: /x}}, {stream: {from: ev}}]}}, resources: {ev: {type: stream}, jobs: {type: queue}}}",
		"a use of a resource that goes":        "{entries: {api: {path: a, uses: [ev, key]}}, seams: {W: {path: a, uses: [ev, more]}}, resources: {ev: {type: stream}}, secrets: {key: {}, more: {}}}",
		"an unknown key in one that goes":      "{entries: {api: {triggers: [{queue: {from: ev, size: 1}}, {http: {}}]}}, resources: {ev: {type: stream}, jobs: {type: queue}}}",
	} {
		s := checked(t, text)
		taken, shown := 0, 0
		for i := range s.told {
			for k := range s.told[i].offers {
				shown++
				for _, gone := range s.told[i].offers[k].edits {
					holder, last := split(gone.Pointer)
					if _, isItem := indexOf(last); gone.Action != edit.Remove || !isItem || listAt(s.f, holder) == nil {
						continue
					}
					taken++
					for j := range s.told {
						for _, o := range s.told[j].offers {
							for _, e := range o.edits {
								if j != i && e.Action != edit.Remove && inside(e.Pointer, gone.Pointer) {
									t.Errorf("%s: %s takes %s out, and %s writes %s", name, label(s.found[i]), gone.Pointer, label(s.found[j]), e.Pointer)
								}
							}
						}
					}
				}
			}
		}
		if taken == 0 || shown < 2 {
			t.Errorf("%s: %d items go among %d offers", name, taken, shown)
		}
	}
	// The item itself, written by one offer and taken out by another.
	m := made(t, "{entries: {api: {uses: [a, b]}}}", offering("write it", set("/entries/api/uses/0", "c")), offering("take it out", remove("/entries/api/uses/0")))
	if all := m.f.meet(m.hits); len(all[0].offers) > 0 && len(all[1].offers) > 0 {
		t.Errorf("both are shown: %s, and %s", all[0].hint(), all[1].hint())
	}
}

// ring is a file with secrets of which many would get the name of another one, and what the
// rule says of each: whether its rename is offered, or the words of the reasons there are.
func ring(r *rand.Rand) (text string, offers map[string]bool, reasons map[string][]string) {
	ids := []string{"a", "b", "c", "d", "e"}[:2+r.Intn(4)]
	has, wants, secrets := map[string]string{}, map[string]string{}, []string{}
	for _, id := range ids {
		has[id] = strings.ToUpper(id)
		switch r.Intn(6) {
		case 0:
			secrets = append(secrets, id+": {from: env}")
		case 1:
			has[id] = []string{"TAKEN", "A", "B"}[r.Intn(3)]
			secrets = append(secrets, id+": {from: env, name: "+has[id]+"}")
		default:
			for wants[id] == "" || wants[id] == has[id] { // its own name would be no change
				wants[id] = []string{"A", "B", "C", "D", "TAKEN", "FREE", "MORE"}[r.Intn(7)]
			}
			secrets = append(secrets, id+": {from: env, path: "+wants[id]+"}")
		}
	}
	uses := map[string][]string{}
	for _, entry := range []string{"api", "web"} {
		for _, id := range ids {
			if r.Intn(4) > 0 {
				uses[entry] = append(uses[entry], id)
			}
		}
	}
	offers, reasons = map[string]bool{}, map[string][]string{}
	for _, id := range ids {
		if wants[id] == "" {
			continue
		}
		offers[id] = true
		for _, entry := range []string{"api", "web"} {
			if !slices.Contains(uses[entry], id) {
				continue
			}
			keeps, leaves, asks := false, false, false
			for _, other := range uses[entry] {
				if other != id {
					keeps = keeps || has[other] == wants[id] && wants[other] == ""
					leaves = leaves || has[other] == wants[id] && wants[other] != ""
					asks = asks || wants[other] == wants[id]
				}
			}
			switch {
			case keeps:
				reasons[id] = append(reasons[id], hasAnOwner)
			case leaves:
				reasons[id] = append(reasons[id], inOneGo)
			case asks:
				reasons[id] = append(reasons[id], twoAsk)
			default:
				continue
			}
			offers[id] = false
		}
	}
	return fmt.Sprintf("name: s\nentries: {api: {uses: [%s]}, web: {uses: [%s]}}\nsecrets: {%s}\n%s",
		strings.Join(uses["api"], ", "), strings.Join(uses["web"], ", "), strings.Join(secrets, ", "), twoPlaced), offers, reasons
}

// TestNamesOfManySecrets makes up such files, and holds each finding against the rule.
func TestNamesOfManySecrets(t *testing.T) {
	const files, seed = 1500 / oneIn, 17
	r := rand.New(rand.NewSource(seed))
	var w wrongs
	shown, held := 0, map[string]int{}
	for made := range files {
		text, offers, reasons := ring(r)
		if formerPlan(text) == nil {
			t.Fatalf("the old parser refuses\n%s", text)
		}
		s := checked(t, text)
		hints := HintsOf(fileOf(t, "caravan: '0.1'\n"+text).tree, plainly)
		for i, f := range s.found {
			if f.row.id != "secret-path-environment" {
				w.add(text, "found is %s", f.row.id)
				continue
			}
			id := f.names[0]
			with, _ := hints.Hint("/secrets/"+id+"/path", true)
			hint := s.told[i].hint()
			if offers[id] {
				shown++
				if len(s.told[i].offers) != 1 || !strings.Contains(with, `rename "path"`) {
					w.add(text, "a rename that meets nothing is not offered")
				}
				continue
			}
			says := func(hint string) bool {
				return slices.ContainsFunc(reasons[id], func(words string) bool { return strings.Contains(hint, words) })
			}
			for _, words := range reasons[id] {
				held[words]++
			}
			if len(s.told[i].offers) > 0 || strings.Contains(with, `rename "path"`) {
				w.add(text, "a name is offered though: %s", reasons[id][0])
			} else if !says(hint) || !says(with) {
				w.add(text, "the reason is not told: %s", reasons[id][0])
			}
		}
		if made < files/4 {
			if ends := everyEnd(t, text, 0); len(ends) != 1 {
				w.add(text, "the order of the offers decides")
			}
		}
	}
	t.Logf("%d files, %d renames are free, withheld %v", files, shown, held)
	if shown < files/2 || min(held[inOneGo], held[hasAnOwner], held[twoAsk]) < files/10 {
		t.Error("too few to show anything")
	}
	w.report(t)
}

// joins returns the names that an entry has from a source more than before, where another
// source gives it the name as well.
func joins(before, after *file) (out []gets) {
	was := map[gets]bool{}
	for entry, ids := range usedBy(before) {
		for id := range ids {
			for _, n := range afresh(before.tree, id) {
				was[gets{entry, n.setting, n.source}] = true
			}
		}
	}
	for name, things := range twiceIn(after) {
		for _, thing := range things {
			if one := (gets{name.entry, name.setting, thing}); !was[one] {
				out = append(out, one)
			}
		}
	}
	return out
}

// TestNoShownOfferTakesAnOwnedName follows each offer of many files alone, and then one of
// every finding together. Neither gives an entry a name that it has from something else. An
// answer that the author writes is the author's, so what waits for one is left out.
func TestNoShownOfferTakesAnOwnedName(t *testing.T) {
	t.Parallel() // after the tests that measure
	const files, seed = filesInAnyOrder / 4, 29
	var w wrongs
	alone, atOnce := 0, 0
	try := func(text string, order []string) {
		s := checked(t, text)
		s.order = order
		open := false
		for i, f := range s.found {
			for k, o := range s.told[i].offers {
				if slices.ContainsFunc(o.edits, func(e edit.Edit) bool { return e.Choose }) {
					open = true
					continue
				}
				alone++
				if len(joins(s.f, s.next(t, s.edits(t, i, k)).f)) > 0 {
					w.add(text, "an offer of %s gives a name that has an owner", f.row.id)
				}
			}
		}
		if open {
			return
		}
		for number := range 2 {
			atOnce++
			if after, _ := s.atOnce(t, number); len(joins(s.f, after.f)) > 0 {
				w.add(text, "the offers of one report together give one name twice")
			}
		}
	}
	for _, file := range oldFiles(t) {
		try(file.text, nil)
	}
	m := maker{rand.New(rand.NewSource(seed))}
	for range files {
		try(m.accepted(t, false))
		try(m.accepted(t, true))
		try(m.unread(), nil)
		text, _, _ := ring(m.Rand)
		try(text, nil)
	}
	t.Logf("%d offers alone, %d reports at once", alone, atOnce)
	if alone < 5*files || atOnce < files {
		t.Error("too few to show anything")
	}
	w.report(t)
}
