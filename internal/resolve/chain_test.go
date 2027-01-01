package resolve

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/edit"
)

// next gives the finding that an author takes up in a definition, and what they do about it.
// It gives none where there is nothing left to do.
type next func(start) (Finding, Fix, bool)

// asAlone checks a fix of a chain as it is checked alone.
func asAlone(t *testing.T) func(start, Finding, Fix) error {
	return func(s start, about Finding, f Fix) error { return s.follow(t, about, f, nil) }
}

// longestChain is how many fixes one after another end every chain of these tests.
const longestChain = 60

// chain makes one fix after another, until none is left, each of which a check must pass. It
// fails where a definition with the same finding comes back, and where a fix gives a place
// the value that the fix before it took away.
func (s start) chain(t *testing.T, step next, check func(start, Finding, Fix) error) (int, error) {
	t.Helper()
	seen := map[string]bool{}
	var earlier any // the definition before the last fix
	var last Fix
	for n := range longestChain {
		about, f, ok := step(s)
		if !ok {
			return n, nil
		}
		key := string(asJSON(t, s.tree)) + identity(about)
		if seen[key] {
			return n, fmt.Errorf("the same definition and finding come back: %s", about.Diagnostic.Text())
		}
		seen[key] = true
		after, err := s.made(t, f)
		if err != nil {
			return n, err
		}
		if n > 0 {
			if undoes(earlier, s.tree, after.tree, last.Edits) {
				return n, fmt.Errorf("it undoes the fix before it: %s", about.Diagnostic.Text())
			}
		}
		if err := check(s, about, f); err != nil {
			return n, fmt.Errorf("fix %d: %s\n%+v: %w", n+1, about.Diagnostic.Text(), f.Edits, err)
		}
		earlier, last, s = s.tree, f, after
	}
	return longestChain, errors.New("it does not end")
}

// taking gives a way through a definition: it takes the first finding that has a fix, and of
// all that an author could do about it the one with this number, counted around.
func taking(t *testing.T, way int) next {
	names := 0
	return func(s start) (Finding, Fix, bool) {
		for _, f := range s.found {
			var all []Fix
			for _, one := range f.Fixes {
				all = append(all, tried(t, s.in, one)...)
			}
			if len(all) > 0 {
				one := all[way%len(all)]
				for i, e := range one.Edits {
					// The name that these tests choose can be taken by now.
					switch e.Value {
					case "another-name":
						names++
						one.Edits[i] = setAt(e.Pointer, fmt.Sprint("another-name-", names))
					case "ANOTHER_NAME":
						names++
						one.Edits[i] = setAt(e.Pointer, fmt.Sprint("ANOTHER_NAME_", names))
					}
				}
				return f, one, true
			}
		}
		return Finding{}, Fix{}, false
	}
}

// Whatever an author does about one finding after another, it comes to an end.
func TestEveryChainEnds(t *testing.T) {
	cases := slices.Concat(allCases(t), leadCases)
	for _, c := range refusalCases() {
		text := head + c.text
		cases = append(cases, inputCase{name: c.name, text: text, compose: string(composeFor(loaded(t, text)).Data)})
	}
	longest, fixes := 0, 0
	for _, c := range cases {
		for way := range 3 {
			n, err := startWith(t, c.text, c.inputs(), EveryTarget()).chain(t, taking(t, way), asAlone(t))
			if err != nil {
				t.Errorf("%s, way %d: %v", c.name, way, err)
			}
			longest, fixes = max(longest, n), fixes+n
		}
	}
	t.Logf("%d definitions, %d fixes, at most %d in a chain", len(cases), fixes, longest)
}

// The checks above fail for a fix whose finding on another target than announced, and for one
// that undoes the fix before it or brings a definition back.
func TestBrokenChains(t *testing.T) {
	const places = "entries: {a: {}, b: {}}\ntargets: {t: {runtime: docker-compose, entries: {a: external, b: container}}, u: {runtime: docker-compose, entries: {a: container, b: container}}}\n"
	from := startOf(t, head+places, Inputs{Compose: composeFor(loaded(t, head+places))})
	if len(from.found) != 1 || from.found[0].Target != "t" {
		t.Fatalf("got %q", told(from.found))
	}
	about := from.found[0]
	set := func(target, entry, placement string) edit.Edit {
		return edit.Edit{Action: edit.Set, Pointer: at("targets", target, "entries", entry), Value: placement}
	}
	broken := func(target LeadTarget) Fix {
		return Fix{Edits: []edit.Edit{set("t", "a", "container"), set("u", "a", "external")},
			Leads: listOf(Lead{diag.TargetExternal, OfEntry, SameID, "", target})}
	}
	if err := from.followAnyEdits(t, about, broken(AnyTarget), nil); err != nil {
		t.Errorf("the control: %v", err)
	}
	if err := from.followAnyEdits(t, about, broken(SameTarget), nil); err == nil || !strings.Contains(err.Error(), "does not announce") || !strings.Contains(err.Error(), `target "u"`) {
		t.Errorf("a finding on another target than announced: %v", err)
	}

	// Two entries are faulty, and what is done about the second gives back what the first had.
	anything := func(start, Finding, Fix) error { return nil }
	both := startOf(t, head+strings.Replace(places, "b: container", "b: external", 1), from.in)
	swap := func(s start) (Finding, Fix, bool) {
		one := s.found[0].Fixes[0]
		if s.found[0].Subject.ID == "b" {
			one.Edits = []edit.Edit{set("t", "a", "external")}
		}
		return s.found[0], one, true
	}
	if n, err := both.chain(t, swap, anything); n != 1 || err == nil || !strings.Contains(err.Error(), "undoes the fix before it: ") {
		t.Errorf("a fix that undoes the one before it, after %d: %v", n, err)
	}
	// Three that take turns undo nothing of the one before, and never end.
	turn := 0
	around := func(s start) (Finding, Fix, bool) {
		turn++
		one := s.found[0].Fixes[0]
		one.Edits = []edit.Edit{setAt("/entries/b/path", []string{"x", "y", "z"}[turn%3])}
		return s.found[0], one, true
	}
	if n, err := from.chain(t, around, anything); n != 4 || err == nil || !strings.Contains(err.Error(), "come back") {
		t.Errorf("a chain that goes around, after %d: %v", n, err)
	}
}
