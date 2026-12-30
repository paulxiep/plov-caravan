package fate

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/bound"
	"github.com/paulxiep/caravan/internal/diag"
)

// withKind is a file with n findings that are errors.
func withKind(n int) string {
	var b strings.Builder
	b.WriteString("# a comment\nresources:\n")
	for i := range n {
		fmt.Fprintf(&b, "  r%d: {type: cache, kind: redis}\n", i)
	}
	return b.String()
}

func codes(found diag.Diagnostics) map[string]int {
	out := map[string]int{}
	for _, d := range found {
		out[d.Code]++
	}
	return out
}

func unversionedOf(t testing.TB, text string) diag.Diagnostics {
	t.Helper()
	r := read(t, text)
	return Unversioned("caravan.yaml", r.Tree, r.Places)
}

func noticeIn(found diag.Diagnostics) string {
	for _, d := range found {
		if d.Code == diag.DefinitionFindingsCut.String() {
			return d.Message
		}
	}
	return ""
}

func TestUnversionedIsBounded(t *testing.T) {
	for _, c := range []struct {
		resources, shown int
		notice           string
	}{
		{0, 1, ""}, {3, 4, ""}, {98, 99, ""}, {99, 100, ""},
		{100, 100, "2 more findings are not shown"},
		{101, 100, "3 more findings are not shown"},
		{150, 100, "52 more findings are not shown"},
	} {
		found := unversionedOf(t, withKind(c.resources))
		if len(found) != c.shown || noticeIn(found) != c.notice {
			t.Errorf("%d resources: %d diagnostics with the notice %q, want %d with %q", c.resources, len(found), noticeIn(found), c.shown, c.notice)
		}
		if codes(found)[diag.DefinitionVersionMissing.String()] != 1 {
			t.Errorf("%d resources: the missing version is not there once", c.resources)
		}
		for _, d := range found {
			if d.Hint == "" || d.File != "caravan.yaml" {
				t.Errorf("not a whole finding: %+v", d)
			}
		}
	}
}

// TestVersionIsKept: more errors than are returned, wherever the file starts.
func TestVersionIsKept(t *testing.T) {
	for _, text := range []string{withKind(300), "\n\n   " + `{"resources": {"a": {"kind": 1}}}`, "x: 1\n" + withKind(200), "{}"} {
		found := unversionedOf(t, text)
		if codes(found)[diag.DefinitionVersionMissing.String()] != 1 {
			t.Errorf("no missing version among %d findings of\n%.80s", len(found), text)
		}
		if noticeIn(found) == "" && len(found) != len(checkOf(t, text))+1 {
			t.Errorf("%d findings, and %d of the rows", len(found), len(checkOf(t, text)))
		}
	}
}

func checkOf(t testing.TB, text string) diag.Diagnostics {
	r := read(t, text)
	return Check("caravan.yaml", r.Tree, r.Places)
}

// TestUnversionedSaysWhatCheckSays: the bounded answer has the findings of Check, hints
// included, in every case.
func TestUnversionedSaysWhatCheckSays(t *testing.T) {
	for _, c := range cases {
		without := slices.DeleteFunc(unversionedOf(t, c.text), func(d diag.Diagnostic) bool { return d.Code == diag.DefinitionVersionMissing.String() })
		if all := checkOf(t, c.text); !slices.Equal(without, all) {
			t.Errorf("%s:\n%v\nand\n%v", c.name, without, all)
		}
	}
}

// many is a file with many targets beside many entries that use a database.
func many(targets, entries int, target string) string {
	var b strings.Builder
	b.WriteString("resources: {db: {type: db.sql, database: d}}\nseams: {Render: {path: a}}\nentries:\n")
	for i := range entries {
		fmt.Fprintf(&b, "  e%05d: {path: a, uses: [db]}\n", i)
	}
	b.WriteString("targets:\n")
	for i := range targets {
		fmt.Fprintf(&b, "  t%05d: %s\n", i, target)
	}
	return b.String()
}

// TestManyPairs counts the steps of the largest files that can be read, whose pairs of a
// target and an entry are 180 million.
func TestManyPairs(t *testing.T) {
	const allowed = 2_100_000
	for _, target := range someOf([]string{
		"{runtime: docker-compose}",
		"{runtime: docker-compose, entries: {}}",
		"{runtime: fargate}",
	}) {
		entries := 9000
		r := read(t, many(20_000, entries, target))
		w := newWork(maxWork)
		found := unversioned(newFile("caravan.yaml", r.Tree, r.Places, w))
		if w.out || maxWork-w.left > allowed {
			t.Errorf("%s: %d steps", target, maxWork-w.left)
		}
		t.Logf("%s: %d steps", target, maxWork-w.left)
		if len(found) != bound.Most || codes(found)[diag.DefinitionVersionMissing.String()] != 1 {
			t.Errorf("%s: %d findings %v", target, len(found), codes(found))
		}
		if notice := noticeIn(found); strings.Contains(target, "compose") == strings.ContainsAny(notice, "0123456789") || notice == "" {
			t.Errorf("%s: the notice is %q", target, notice)
		}
	}
}

// TestPairsInOrder: the pairs that are kept are the first of all, so the window is the one
// that a full run gives.
func TestPairsInOrder(t *testing.T) {
	text := many(30, 7, "{runtime: docker-compose, entries: {e00003: container}}") + "  a: {runtime: docker-compose, entries: {}}\n"
	all := checkOf(t, text)
	if len(all) != 30*6+7+1 {
		t.Fatalf("%d findings", len(all))
	}
	var warnings diag.Diagnostics
	for _, d := range all {
		if d.Severity == diag.SeverityWarning {
			warnings = append(warnings, d)
		}
	}
	var kept diag.Diagnostics
	for _, d := range unversionedOf(t, text) {
		if d.Severity == diag.SeverityWarning && d.Code == diag.FateDefaultChanged.String() {
			kept = append(kept, d)
		}
	}
	if len(kept) != 97 || !slices.Equal(kept, warnings[:len(kept)]) {
		t.Errorf("%d kept, which are not the first", len(kept))
	}
}

func TestPastTheBudget(t *testing.T) {
	text := withKind(9000) + "  ? " + strings.Repeat("a", 200_000) + "\n  : {}\n"
	found := unversionedOf(t, text)
	if got := codes(found); len(found) != 2 || got[diag.DefinitionVersionMissing.String()] != 1 || got[diag.DefinitionTooLarge.String()] != 1 {
		t.Errorf("found %d: %v", len(found), got)
	}
}

// TestWorkRunsOutAnywhere: with any budget the answer is all of it, or the two findings.
func TestWorkRunsOutAnywhere(t *testing.T) {
	for _, c := range cases {
		r := read(t, c.text)
		whole := Unversioned("caravan.yaml", r.Tree, r.Places)
		for budget := 0; ; budget += 7 {
			found := unversioned(newFile("caravan.yaml", r.Tree, r.Places, newWork(budget)))
			if slices.Equal(found, whole) {
				break
			}
			if got := codes(found); len(found) != 2 || got[diag.DefinitionVersionMissing.String()] != 1 || got[diag.DefinitionTooLarge.String()] != 1 {
				t.Fatalf("%s with %d steps: %v", c.name, budget, got)
			}
			if budget > 100_000 {
				t.Fatalf("%s: never the whole answer", c.name)
			}
		}
	}
}

// TestManyFindings: a file that is full of keys that have to change stays inside the budget.
func TestManyFindings(t *testing.T) {
	for _, line := range someOf([]string{"{type: cache, kind: redis}", "{type: db.sql, user: a, password: b}", "{a: 1, b: 2, c: 3}"}) {
		var b strings.Builder
		b.WriteString("resources:\n")
		for i := range 24_000 {
			fmt.Fprintf(&b, "  r%d: %s\n", i, line)
		}
		r := read(t, b.String())
		w := newWork(maxWork)
		if found := unversioned(newFile("f", r.Tree, r.Places, w)); w.out || len(found) != bound.Most {
			t.Errorf("%s: %d findings after %d steps", line, len(found), maxWork-w.left)
		}
	}
}

// TestLeftOutOfManyMaps: pairs are not counted past what a call returns, so the notice of
// the cut has a number up to there and none after it.
func TestLeftOutOfManyMaps(t *testing.T) {
	const unknown = "not everything was looked at, so there may be more findings than those shown"
	for _, c := range []struct {
		maps, shown int
		notice      string
	}{
		{3, 4, ""}, {99, 100, ""}, {100, 100, "2 more findings are not shown"}, {101, 100, unknown}, {20_000, 100, unknown},
	} {
		var b strings.Builder
		b.WriteString("resources: {db: {type: db.sql, database: d}}\nentries: {api: {uses: [db]}}\ntargets:\n")
		for i := range c.maps {
			fmt.Fprintf(&b, "  t%05d: {runtime: docker-compose, entries: {}}\n", i)
		}
		found := unversionedOf(t, b.String())
		if notice := noticeIn(found); len(found) != c.shown || notice != c.notice {
			t.Errorf("%d maps: %d diagnostics with the notice %q, want %d with %q", c.maps, len(found), notice, c.shown, c.notice)
		}
	}
}

// TestManyPairsAreTheSmallest: of 180 million pairs the ones that are returned are the
// first in the public order, and finding them makes no allocation for each pair.
func TestManyPairsAreTheSmallest(t *testing.T) {
	const targets, entries, allowed = 20_000, 9000, 1_800_000
	r := read(t, many(targets, entries, "{runtime: docker-compose, entries: {}}"))
	var found diag.Diagnostics
	allocations := testing.AllocsPerRun(1, func() { found = Unversioned("caravan.yaml", r.Tree, r.Places) })
	t.Logf("%.0f allocations", allocations)
	if allocations > allowed {
		t.Errorf("%.0f allocations", allocations)
	}
	next := 0
	for _, d := range found {
		if d.Code != diag.FateDefaultChanged.String() {
			continue
		}
		if name := fmt.Sprintf("%q", fmt.Sprintf("e%05d", next)); d.Pointer != "/targets/t00000/entries" || !strings.Contains(d.Message, name) {
			t.Fatalf("finding %d is not about the entry %s on the first target: %+v", next, name, d)
		}
		next++
	}
	// The others are the missing version, the path of the wagon and the notice.
	if next != bound.Most-3 {
		t.Errorf("%d pairs are returned", next)
	}
}
