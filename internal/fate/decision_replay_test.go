package fate

import (
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/edit"
)

// What a report offers is followed here as an author would, and what it withholds is held
// against the enumeration.

// givesName says whether an offer gives a secret what its "path" says as its name.
func givesName(o offer, tree any, id string) bool {
	path := mapOf(mapOf(mapOf(tree)["secrets"])[id])["path"]
	return slices.ContainsFunc(o.edits, func(e edit.Edit) bool {
		return !e.Choose && e.Action != edit.Remove && e.Pointer == "/secrets/"+id+"/name" && textOf(e.Value) == textOf(path)
	})
}

// TestDecisionSearch makes files of the family. Each offer is followed alone, and all of one
// report together, and no entry gets a name from a second origin by that. Each name that is
// withheld has the reason of the enumeration, and each that is safe is offered.
func TestDecisionSearch(t *testing.T) {
	r := rand.New(rand.NewSource(83))
	var decided, worded, hidden wrongs
	accepted, alone, atOnce, beside, kinds := 0, 0, 0, 0, map[string]int{}
	for range filesOfDecisions {
		text := familyFile(r)
		if formerPlan(text) == nil {
			continue
		}
		accepted++
		s := checked(t, text)
		before, all := originsOf(t, s.tree), decideAll(t, s.tree)
		hints, judged := HintsOf(fileOf(t, "caravan: '0.1'\n"+text).tree, plainly), 0
		for i, f := range s.found {
			for k, o := range s.told[i].offers {
				if slices.ContainsFunc(o.edits, func(e edit.Edit) bool { return e.Choose }) {
					decided.add(text, "%s leaves something open, which no file of the family asks for", f.row.id)
					continue
				}
				alone++
				if worse := worsened(before, originsOf(t, s.next(t, s.edits(t, i, k)).tree)); len(worse) > 0 {
					decided.add(text, "an offer of %s alone gives an entry a name from a second origin", f.row.id)
				}
			}
			if f.row.id != "secret-path-environment" {
				continue
			}
			id := f.names[0]
			e, there := all[id]
			if !there {
				continue // "path" says the name that the secret has
			}
			judged++
			kinds[e.standing.String()+", "+e.end.String()]++
			if e.beside != nil {
				beside++
			}
			offered := slices.ContainsFunc(s.told[i].offers, func(o offer) bool { return givesName(o, s.tree, id) })
			if offered != (e.standing == modelSafe) {
				decided.add(text, "the name is offered: %t, and it is %v", offered, e.standing)
			}
			for _, wrong := range toldWrong(s.told[i].hint(), e, false) {
				into := &decided
				if strings.HasPrefix(wrong, onlyWords) {
					into = &worded
				}
				into.add(text, "%v, %v: %s", e.standing, e.end, wrong)
			}
			withheld, _ := hints.Hint("/secrets/"+id+"/path", true)
			for _, wrong := range append(toldWrong(withheld, e, true), valuesTold(s.tree, withheld, true)...) {
				hidden.add(text, "%v, %v: %s", e.standing, e.end, wrong)
			}
		}
		if judged != len(all) {
			decided.add(text, "%d of %d proposals have a finding", judged, len(all))
		}
		for number := range 2 {
			atOnce++
			if after, _ := s.atOnce(t, number); len(worsened(before, originsOf(t, after.tree))) > 0 {
				decided.add(text, "the offers of one report together give an entry a name from a second origin")
			}
		}
	}
	t.Logf("%d files made, %d accepted, %d offers alone, %d reports at once, %v; in %d another proposal asks for a name of those that change together", filesOfDecisions, accepted, alone, atOnce, kinds, beside)
	if accepted < filesOfDecisions*3/4 || alone < accepted || atOnce < accepted {
		t.Error("too few to show anything")
	}
	t.Run("the decision", decided.report)
	t.Run("only the words", worded.report)
	t.Run("the ids withheld", hidden.report)
}

// beyondTheCut is a file whose first finding is about the secret "start". So many follow that
// what comes last has no place in the report.
func beyondTheCut(entries, last, rest string) string {
	return "name: s\nentries: " + entries + "\nsecrets:\n  start: {from: env, path: HELD}\n" +
		repeatedly("", "  filler#: {from: env, path: FILLED_#}\n", 150) + last + rest + apiPlaced
}

// TestDecisionBeyondTheCut: what blocks an offer that is shown comes from findings that are
// not. The offer is withheld with its reason all the same.
func TestDecisionBeyondTheCut(t *testing.T) {
	brought := modelled{standing: modelContested, entry: "api", setting: "HELD", taker: "start", owner: secretOrigin("key"),
		deciding: []modelConflict{{"api", "HELD", "start", []origin{secretOrigin("key")}}}}
	for _, c := range []struct {
		name, text, beyond string
		want               *modelled // where the family does not have it
	}{
		{"another secret would take the name", beyondTheCut("{api: {uses: [start, z]}}", "  z: {from: env, path: HELD}\n", ""), "/secrets/z/path", nil},
		{"another secret is to leave the name", beyondTheCut("{api: {uses: [start, z]}}", "  z: {from: env, name: HELD, path: FREE}\n", ""), "/secrets/z/path", nil},
		{"another secret cannot leave the name", beyondTheCut("{api: {uses: [start, z, keeper]}}", "  z: {from: env, name: HELD, path: KEPT}\n  keeper: {from: env, name: KEPT}\n", ""), "/secrets/z/path", nil},
		{"the last of a chain cannot leave", beyondTheCut("{api: {uses: [start, y, z, keeper]}}", "  y: {from: env, name: HELD, path: NEXT}\n  z: {from: env, name: NEXT, path: KEPT}\n  keeper: {from: env, name: KEPT}\n", ""), "/secrets/z/path", nil},
		{"a swap", beyondTheCut("{api: {uses: [start, z]}}", "  z: {from: env, name: HELD, path: START}\n", ""), "/secrets/z/path", nil},
		{"a wagon brings something with the name", beyondTheCut("{api: {uses: [start]}}", "  key: {from: env, name: HELD}\n", "seams: {W: {impl: x, provider: api, uses: [key]}}\n"), "/seams/W/uses", &brought},
	} {
		t.Run(c.name, func(t *testing.T) {
			if formerPlan(c.text) == nil {
				t.Error("the old parser refuses the file")
			}
			e := brought
			if c.want == nil {
				e = decideAll(t, read(t, c.text).Tree)["start"]
			}
			if e.standing == modelSafe {
				t.Fatalf("the enumeration says %v", e)
			}
			if !slices.ContainsFunc(checked(t, c.text).found, func(f finding) bool { return f.pointer() == c.beyond }) {
				t.Errorf("nothing is found at %s", c.beyond)
			}
			var seen []diag.Diagnostic
			for _, d := range unversionedOf(t, c.text) {
				if d.Pointer == c.beyond {
					t.Errorf("the finding at %s is in the report", c.beyond)
				}
				if d.Pointer == "/secrets/start/path" {
					seen = append(seen, d)
				}
			}
			if len(seen) != 1 {
				t.Fatalf("%d findings of the secret in the report", len(seen))
			}
			if strings.Contains(seen[0].Hint, `rename "path"`) {
				t.Errorf("the name is offered: %s", seen[0].Hint)
			}
			for _, wrong := range toldWrong(seen[0].Hint, e, false) {
				t.Error(fmt.Sprintf("%s: %s", wrong, shortened(seen[0].Hint)))
			}
		})
	}
}
