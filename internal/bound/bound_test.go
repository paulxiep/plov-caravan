package bound

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
)

// many returns n findings of one severity, each on a line of its own from first on.
func many(severity diag.Severity, n, first int) diag.Diagnostics {
	var out diag.Diagnostics
	for i := range n {
		out = append(out, diag.Diagnostic{Severity: severity, Code: "a.b", File: "f", Line: first + i, Column: 1, Message: "m"})
	}
	return out
}

func notices(found diag.Diagnostics) diag.Diagnostics {
	return slices.DeleteFunc(slices.Clone(found), func(d diag.Diagnostic) bool { return d.Code != diag.DefinitionFindingsCut.String() })
}

func TestCut(t *testing.T) {
	const unknown = -1
	for _, tc := range []struct {
		name    string
		found   diag.Diagnostics
		stopped bool
		shown   int
		hidden  int // 0 for no notice
		errors  int
	}{
		{"nothing", nil, false, 0, 0, 0},
		{"one", many(diag.SeverityError, 1, 1), false, 1, 0, 1},
		{"exactly as many as are returned", many(diag.SeverityError, 100, 1), false, 100, 0, 100},
		{"one more", many(diag.SeverityWarning, 101, 1), false, 99, 2, 0},
		{"far more", many(diag.SeverityWarning, 1234, 1), false, 99, 1135, 0},
		{"an error after many warnings", append(many(diag.SeverityWarning, 100, 1), many(diag.SeverityError, 1, 900)...), false, 99, 2, 1},
		{"more errors than are returned, after warnings", append(many(diag.SeverityWarning, 300, 1), many(diag.SeverityError, 150, 900)...), false, 99, 351, 99},
		{"stopped after a few", many(diag.SeverityError, 3, 1), true, 3, unknown, 3},
		{"stopped after exactly as many", many(diag.SeverityError, 100, 1), true, 99, unknown, 99},
		{"stopped after more", many(diag.SeverityError, 101, 1), true, 99, unknown, 99},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := slices.Clone(tc.found)
			got := Cut("caravan.yaml", tc.found, tc.stopped)
			if !slices.Equal(before, tc.found) {
				t.Error("what was given is changed")
			}
			n := notices(got)
			if len(got)-len(n) != tc.shown || len(n) > 1 || (len(n) == 1) != (tc.hidden != 0) || len(got) > Most {
				t.Fatalf("%d findings with %d notices, want %d", len(got), len(n), tc.shown)
			}
			if got.HasErrors() != tc.found.HasErrors() {
				t.Error("whether there are errors changed")
			}
			errors := 0
			for _, d := range got {
				if d.Severity == diag.SeverityError {
					errors++
				}
			}
			if errors != tc.errors {
				t.Errorf("%d errors, want %d", errors, tc.errors)
			}
			sorted := slices.Clone(got)
			if sorted.Sort(); !slices.Equal(sorted, got) {
				t.Error("not in the public order")
			}
			for _, d := range n {
				if d.Severity != diag.SeverityWarning || d.File != "caravan.yaml" || d.Pointer != "" || d.Line != 0 || d.Column != 0 || d.Hint == "" {
					t.Errorf("the notice is %+v", d)
				}
				digits := strings.ContainsAny(d.Message, "0123456789")
				if digits != (tc.hidden != unknown) || digits && !strings.HasPrefix(d.Message, fmt.Sprint(tc.hidden, " ")) {
					t.Errorf("the notice says %q, want the number %d", d.Message, tc.hidden)
				}
			}
		})
	}
}

// TestCutKeepsTheFirst: which are kept does not depend on when they were found,
// and findings that are equal in the order stay as they were found.
func TestCutKeepsTheFirst(t *testing.T) {
	found := append(many(diag.SeverityWarning, 400, 1), many(diag.SeverityError, 60, 200)...)
	want := append(many(diag.SeverityError, 60, 200), many(diag.SeverityWarning, 39, 1)...)
	want.Sort()
	random := rand.New(rand.NewPCG(1, 2))
	for range 20 {
		random.Shuffle(len(found), func(i, j int) { found[i], found[j] = found[j], found[i] })
		got := slices.DeleteFunc(Cut("f", found, false), func(d diag.Diagnostic) bool { return d.Line == 0 })
		if !slices.Equal(got, want) {
			t.Fatalf("got %v", got)
		}
	}

	var b Bounded
	for range 500 {
		b.Add(diag.Diagnostic{Severity: diag.SeverityError, Code: "a.b", Message: "m"})
	}
	next := 0
	b.List("f", func(number int, d *diag.Diagnostic) {
		if number != next {
			t.Fatalf("number %d stands at %d", number, next)
		}
		next++
	})
	if next != Most-1 {
		t.Errorf("%d were finished", next)
	}
}

// TestCutOrder holds the order used here to that of Sort.
func TestCutOrder(t *testing.T) {
	var found diag.Diagnostics
	for i := range 3 * 3 * 3 * 3 * 3 {
		pick := func(n int) int { return i / n % 3 }
		found = append(found, diag.Diagnostic{Severity: diag.SeverityError, File: "abc"[:pick(1)], Line: pick(3), Column: pick(9), Code: "x.abc"[:2+pick(27)], Message: "mno"[:pick(81)]})
	}
	rand.New(rand.NewPCG(3, 4)).Shuffle(len(found), func(i, j int) { found[i], found[j] = found[j], found[i] })
	sorted := slices.Clone(found)
	sorted.Sort()
	slices.SortStableFunc(found, diag.Order)
	if !slices.Equal(found, sorted) {
		t.Error("the two orders differ")
	}
}

// Numbers says before the list is made which findings it will have, and changes nothing of it.
func TestNumbersAreThoseOfTheList(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2))
	for _, n := range []int{0, 1, 99, 100, 101, 250, 1000} {
		for _, stopped := range []bool{false, true} {
			var asked, unasked Bounded
			for _, b := range []*Bounded{&asked, &unasked} {
				b.stopped = stopped
			}
			for range n {
				d := diag.Diagnostic{Severity: []diag.Severity{diag.SeverityError, diag.SeverityWarning}[random.IntN(2)], Code: "a.b", File: "f", Line: random.IntN(40), Message: "m"}
				asked.Add(d)
				unasked.Add(d)
			}
			before, again := asked.Numbers(), asked.Numbers()
			var numbers []int
			keep := func(number int, _ *diag.Diagnostic) { numbers = append(numbers, number) }
			got := asked.List("f", keep)
			if !slices.Equal(before, numbers) || !slices.Equal(again, numbers) {
				t.Errorf("%d findings, stopped %t: %v, and the list has %v", n, stopped, before, numbers)
			}
			if !slices.Equal(got, unasked.List("f", nil)) {
				t.Errorf("%d findings, stopped %t: another list", n, stopped)
			}
		}
	}
}
