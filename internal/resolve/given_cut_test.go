package resolve

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
)

// givenMeeting is an entry with two queues that state one name.
const givenMeeting = "entries: {web: {uses: [orders, refunds]}}\n" +
	"resources: {orders: {type: queue, composition: cloud-managed, settings: {url: INBOX}}, refunds: {type: queue, composition: cloud-managed, settings: {url: INBOX}}}\n"

var givenAtMeeting = givenAt("/resources/orders/settings/url", "/resources/refunds/settings/url")

// givenOrder is the order of findings: by place, a key before what stands under it, by code,
// by target, and by what they are about.
func givenOrder(a, b Finding) int {
	onKey := func(f Finding) int {
		if f.OnKey {
			return 0
		}
		return 1
	}
	return cmp.Or(
		cmp.Compare(a.Pointer, b.Pointer), cmp.Compare(onKey(a), onKey(b)), cmp.Compare(a.Code.String(), b.Code.String()),
		cmp.Compare(a.Target, b.Target), cmp.Compare(a.Subject.Kind, b.Subject.Kind), cmp.Compare(a.Subject.ID, b.Subject.ID), cmp.Compare(a.Subject.Part, b.Subject.Part),
	)
}

// The findings about settings stand among those of the rules, in one order, each with its
// target and what it is about.
func TestGivenFindingsInOneOrder(t *testing.T) {
	text := givenMeeting + "targets: {b: {runtime: docker-compose}, c: {runtime: docker-compose, backend: {bucket: b, lock_table: l}, creds_passthrough: true}, a: {runtime: docker-compose}, d: {runtime: docker-compose, entries: {web: inproc}}}\n"
	text = strings.Replace(text, "entries: {web: inproc}", "entries: {}, seams: {No: container}", 1)
	text = strings.Replace(text, "refunds: {type: queue,", "sessions: {type: cache, settings: {host: X}}, refunds: {type: queue,", 1)
	r := givenOf(t, text)
	want := []givenFinding{
		{code: givenUnknownDetail, about: []Subject{{Kind: OfResource, ID: "sessions"}}, at: []string{"/resources/sessions/settings/host"}},
		{code: "definition.region-required", target: "c", about: []Subject{{Kind: OfTarget, ID: "c"}}, at: []string{"/targets/c"}},
		{code: "definition.unknown-reference", target: "d", about: []Subject{{Kind: OfWagon, ID: "No"}}, at: []string{"/targets/d/seams/No"}},
	}
	for _, target := range []string{"a", "b"} {
		want = append(want, givenFinding{code: givenCollision, target: target, about: givenAboutWeb, at: givenAtMeeting})
	}
	// The region that the third target must state is not known, and the two queues meet
	// there whatever it is.
	rest := r
	rest.Findings = slices.DeleteFunc(slices.Clone(r.Findings), func(f Finding) bool { return f.Code.String() == givenCollision && f.Target == "c" })
	if n := len(r.Findings) - len(rest.Findings); n > 1 {
		t.Errorf("%d collisions on one target", n)
	}
	givenFindings(t, rest, want...)
	if !slices.IsSortedFunc(r.Findings, givenOrder) {
		t.Errorf("the findings are not in order: %q", told(r.Findings))
	}
	if len(r.Diagnostics) != len(r.Findings) {
		t.Errorf("%d findings are reported as %d", len(r.Findings), len(r.Diagnostics))
	}
	if again := givenOf(t, text); !slices.Equal(again.Diagnostics, r.Diagnostics) {
		t.Error("another run gives another list")
	}
}

// givenCut returns how many findings a list shows of a code, and the notice of the cut.
func givenCut(r Result, code string) (shown int, notice string) {
	for _, d := range r.Diagnostics {
		switch d.Code {
		case code:
			shown++
		case diag.DefinitionFindingsCut.String():
			notice += d.Message
		}
	}
	return shown, notice
}

// An error that the list leaves out counts as one that it shows: its target has no result
// that can be used, and the one target with no error has.
func TestGivenErrorsBehindTheCut(t *testing.T) {
	const many = 120
	var b strings.Builder
	b.WriteString(givenMeeting + "targets:\n  clean: {runtime: docker-compose, entries: {}}\n")
	for i := range many {
		fmt.Fprintf(&b, "  t%03d: {runtime: docker-compose}\n", i)
	}
	r := givenOf(t, b.String())
	var want []givenFinding
	for i := range many {
		want = append(want, givenFinding{code: givenCollision, target: fmt.Sprintf("t%03d", i), about: givenAboutWeb, at: givenAtMeeting})
	}
	givenFindings(t, r, want...)
	if shown, notice := givenCut(r, givenCollision); shown != 99 || len(r.Diagnostics) != 100 || notice != "21 more findings are not shown" {
		t.Errorf("%d of %d diagnostics are shown, with the notice %q", shown, len(r.Diagnostics), notice)
	}
	hidden := 0
	for _, f := range r.Findings {
		if !slices.Contains(r.Diagnostics, f.Diagnostic) {
			hidden++
		}
		givenUsable(t, r, f.Target, false)
		if r.built[f.Target] == nil {
			t.Errorf("nothing was built for %s", f.Target)
		}
	}
	// Each finding names its target, so no two are written alike.
	if hidden != 21 {
		t.Errorf("%d findings are not shown", hidden)
	}
	givenUsable(t, r, "clean", true)
}

// The same for errors of the definition, after which no target can be used.
func TestGivenErrorsOfDefinitionBehindTheCut(t *testing.T) {
	text := func(detail string) string {
		var b strings.Builder
		b.WriteString("entries: {web: {}}\nresources:\n")
		for i := range 101 {
			fmt.Fprintf(&b, "  r%03d: {type: cache, settings: {%s: R%03d}}\n", i, detail, i)
		}
		return b.String() + givenLocal
	}
	r := givenOf(t, text("host"))
	if len(r.Findings) != 101 {
		t.Errorf("%d findings", len(r.Findings))
	}
	if shown, notice := givenCut(r, givenUnknownDetail); shown != 99 || notice != "2 more findings are not shown" {
		t.Errorf("%d are shown, with the notice %q", shown, notice)
	}
	givenUsable(t, r, "local", false)
	control := givenOf(t, text("url"))
	givenFindings(t, control)
	givenUsable(t, control, "local", true)
}

// A call that cannot finish within its budget gives no result of any target, at the last
// step as at the first.
func TestGivenResultsWithinBudget(t *testing.T) {
	d := loaded(t, head+"entries: {web: {uses: [jobs, orders]}}\nresources: {jobs: {type: queue}, orders: {type: db.sql}}\ntargets: {one: {runtime: docker-compose}, two: {runtime: docker-compose}}\n")
	check := func(budget int) Result { return checkWithin(d, Inputs{Compose: composeFor(d)}, EveryTarget(), budget) }
	low, high := 0, maxWork // the first is too little, and the second is enough
	for high-low > 1 {
		if middle := (low + high) / 2; check(middle).Facts == nil {
			low = middle
		} else {
			high = middle
		}
	}
	for _, budget := range []int{0, low / 2, low} {
		r := check(budget)
		same(t, told(r.Findings), []string{"too-large "})
		for _, target := range []string{"one", "two"} {
			givenUsable(t, r, target, false)
			if r.built[target] != nil {
				t.Errorf("with a budget of %d something was built for %s", budget, target)
			}
		}
	}
	r := check(high)
	givenFindings(t, r)
	for _, target := range []string{"one", "two"} {
		givenUsable(t, r, target, true)
	}
}
