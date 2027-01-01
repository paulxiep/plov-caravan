package resolve

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/definition"
	"github.com/paulxiep/caravan/internal/diag"
)

// refusalOf returns what is refused for something that a target has no way to provide: one
// code, and the subject that it is about.
func refusalOf(d *definition.Definition, l lack) string {
	id := l.about.ID
	switch l.what {
	case lacksLocalEngine:
		return fmt.Sprint(diag.TargetLocalEngine, Subject{OfResource, id, "composition"})
	case lacksType:
		if d.Resources[id].Type == definition.ResourceVolume {
			return fmt.Sprint(diag.TargetVolume, Subject{OfResource, id, "type"})
		}
		return fmt.Sprint(diag.TargetKV, Subject{OfResource, id, "type"})
	case lacksEngine:
		return fmt.Sprint(diag.TargetResourceProperty, Subject{OfResource, id, "variant"})
	case lacksServingUnit:
		return fmt.Sprint(diag.TargetAcrossCodeSets, Subject{OfWagon, id, "placement"})
	case lacksOneSelector:
		if l.about.Kind == OfWagon { // what serves it has the code of its provider
			id = onlyProvider(d, id)
		}
		return fmt.Sprint(diag.TargetSelectorConflict, Subject{OfEntry, id, "selector " + l.about.Part})
	}
	return fmt.Sprintf("a lack of no kind: %+v", l)
}

// onlyProvider returns the provider of a wagon: the one it states, or the only entry.
func onlyProvider(d *definition.Definition, wagon string) string {
	if p := d.Seams[wagon].Provider; p != nil {
		return *p
	}
	for id := range d.Entries {
		return id
	}
	return ""
}

// Each reason for which a target has no result is refused, on that target and about that
// thing. The other way around, each refusal that says that there is no such thing has its
// reason: a target has no result there.
func TestEachLackIsRefused(t *testing.T) {
	// A wagon whose provider is on the target is refused as well, and has a result.
	needs := []diag.Code{diag.TargetLocalEngine, diag.TargetVolume, diag.TargetKV, diag.TargetSelectorConflict}
	seen := map[lackKind]int{}
	cases := slices.Concat(allCases(t), leadCases, corpusCases(t))
	for _, c := range stateCases {
		d := loaded(t, head+c.text)
		cases = append(cases, inputCase{name: c.name, text: head + c.text, compose: string(composeFor(d).Data)})
	}
	for _, c := range refusalCases() {
		cases = append(cases, inputCase{name: c.name, text: head + c.text, compose: string(composeFor(loaded(t, head+c.text)).Data)})
	}
	for _, c := range cases {
		d := loaded(t, c.text)
		r := Check(d, c.inputs(), EveryTarget())
		for target := range d.Targets {
			refused, lacking := map[string]bool{}, map[string]bool{}
			for _, l := range r.lacks[target] {
				seen[l.what]++
				lacking[refusalOf(d, l)] = true
			}
			for _, f := range r.Findings {
				if f.Target != target || !strings.HasPrefix(f.Code.String(), "target.") {
					continue
				}
				one := fmt.Sprint(f.Code, f.Subject)
				refused[one] = true
				if slices.Contains(needs, f.Code) && !lacking[one] {
					t.Errorf("%s, %s: refused and not lacking: %s", c.name, target, one)
				}
			}
			for one := range lacking {
				if !refused[one] {
					t.Errorf("%s, %s: lacking and not refused: %s, among %q", c.name, target, one, told(r.Findings))
				}
			}
			if _, usable := r.Resolved(target); usable && len(refused) > 0 {
				t.Errorf("%s, %s: refused, and there is a result to use", c.name, target)
			}
		}
	}
	for what := lacksLocalEngine; what <= lacksServingUnit; what++ {
		if seen[what] == 0 {
			t.Errorf("no case has a lack of the kind %d", what)
		}
	}
	t.Logf("lacks by kind: %v", seen)
}
