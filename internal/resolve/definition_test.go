package resolve

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/definition"
	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/load"
	"github.com/paulxiep/caravan/internal/structure"
)

// judgings counts how often the schema is asked about a definition during a test.
func judgings(t *testing.T) *int {
	t.Helper()
	n, was := new(int), diagnose
	t.Cleanup(func() { diagnose = was })
	diagnose = func(s *structure.Schema, tree any, given structure.Given) *structure.Report {
		*n++
		return was(s, tree, given)
	}
	return n
}

// wrongCallers is a wagon with a long name, which is a legal one, and with so many callers that
// are no ids, each of one digit.
func wrongCallers(callers int) func(d *definition.Definition) {
	return func(d *definition.Definition) {
		var list []string
		for i := range callers {
			list = append(list, fmt.Sprint(i))
		}
		d.Seams = map[string]definition.Wagon{wrongCallersName: {Provider: new("a"), Callers: list}}
	}
}

var wrongCallersName = "W" + strings.Repeat("a", 5_000)

// A definition is measured before the schema is asked about it and before it is written for its
// digest. At a limit it has its ordinary findings. With a caller more it has the one finding,
// and neither was done. Each of the three limits is met while the others are far away.
func TestLimitsBeforeTheSchema(t *testing.T) {
	const callers = 8
	asked, written := judgings(t), encodings(t)
	before, after := madeOf(t, wrongCallers(callers)), madeOf(t, wrongCallers(callers+1))
	for _, made := range []string{"built", "loaded"} {
		of, more := encodedExtent(t, before[made]), encodedExtent(t, after[made])
		// What one caller more comes to: one value, `,"8"`, and the pointer of it.
		if want := (extent{of.written + 4, of.values + 1, of.pointers + len("/seams/"+wrongCallersName+"/callers/8")}); more != want {
			t.Fatalf("%s: a caller more comes to %+v, want %+v", made, more, want)
		}
		digests := map[string]int{"loaded": 1}[made] // to know whether it was changed
		for limit, most := range map[string]extent{
			"bytes":    {of.written, largest.values, largest.pointers},
			"values":   {largest.written, of.values, largest.pointers},
			"pointers": {largest.written, largest.values, of.pointers},
		} {
			name := limit + ", " + made
			call := func(d *definition.Definition, most extent) Result {
				*asked, *written = 0, 0
				r, err := definitionWithin(context.Background(), d, Inputs{}, OneTarget(""), most)
				if err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				return r
			}
			ordinary := func(r Result, callers int) {
				t.Helper()
				var got, want []string
				for _, d := range r.Diagnostics {
					got = append(got, d.Code+" "+d.Pointer)
				}
				for i := range callers {
					pointer := fmt.Sprintf("/seams/%s/callers/%d", wrongCallersName, i)
					if made == "loaded" {
						pointer = "/seams" // the name below it is a written one
					}
					want = append(want, "definition.invalid-name "+pointer)
				}
				slices.Sort(got)
				if !slices.Equal(got, want) {
					t.Errorf("%s: %d findings, want %d: %.300q", name, len(got), len(want), got)
				}
				if *asked != 1 || *written != digests {
					t.Errorf("%s: the schema was asked %d times, want 1, and it was written out %d times, want %d", name, *asked, *written, digests)
				}
			}
			ordinary(call(before[made], most), callers)
			ordinary(call(after[made], largest), callers+1)

			refused(t, name, call(after[made], most), saysLarge)
			if *asked != 0 || *written != 0 {
				t.Errorf("%s, a caller more: the schema was asked %d times, and it was written out %d times", name, *asked, *written)
			}
		}
	}
}

// Definition has the limits of every call. What these definitions hold is a small part of what
// they would come to.
func TestDefinitionHasTheLimits(t *testing.T) {
	asked, written := judgings(t), encodings(t)
	for name, change := range map[string]func(d *definition.Definition){
		"bytes": func(d *definition.Definition) { d.Compose = new(strings.Repeat("<", 2<<20)) },
		"values": func(d *definition.Definition) {
			uses := slices.Repeat([]definition.Use{{ID: "a"}}, 1000)
			for i := range 100 {
				d.Entries[fmt.Sprintf("e%d", i)] = definition.Entry{Uses: uses}
			}
		},
		"pointers": func(d *definition.Definition) {
			d.Seams = map[string]definition.Wagon{"W" + strings.Repeat("a", 1<<20): {Callers: slices.Repeat([]string{"7"}, 32)}}
		},
	} {
		for made, d := range madeOf(t, change) {
			r, err := Definition(context.Background(), d, Inputs{}, OneTarget(""))
			if err != nil {
				t.Fatal(err)
			}
			refused(t, name+", "+made, r, saysLarge)
		}
	}
	if *asked != 0 || *written != 0 {
		t.Errorf("the schema was asked %d times, and a definition was written out %d times", *asked, *written)
	}
}

// The schema is asked about every definition once, also about one that is as it was loaded: what
// says so is a digest, which a program can set.
func TestEveryDefinitionIsJudged(t *testing.T) {
	asked := judgings(t)
	judged := func(name string, d *definition.Definition, want ...string) {
		t.Helper()
		*asked = 0
		r, err := Definition(context.Background(), d, Inputs{Compose: composeFor(d)}, OneTarget(""))
		if err != nil {
			t.Fatal(err)
		}
		got := []string{}
		for _, f := range r.Diagnostics {
			got = append(got, f.Code+" "+f.Pointer)
		}
		if *asked != 1 || !slices.Equal(got, slices.Concat([]string{}, want)) {
			t.Errorf("%s: the schema was asked %d times, and the findings are %q, want %q", name, *asked, got, want)
		}
	}
	d := loaded(t, head+"entries: {a: {}}\n"+local)
	judged("loaded", d)
	judged("built", builtFrom(d))

	d = builtFrom(d)
	d.Name = ""
	digest, err := load.Digest(d)
	if err != nil {
		t.Fatal(err)
	}
	d.Positions = definition.NewPositions(digest, map[string]definition.Part{"": {}, "/name": {}})
	judged("one with a digest that its maker set", d, "definition.invalid-name /name")
}

// What a caller is told of the whole is made of the same as what it is shown: a structure that
// is refused, and a text that is not UTF-8, leave no target that can be used.
func TestNothingIsResolvedFromAWrongStructure(t *testing.T) {
	for name, change := range map[string]func(d *definition.Definition){
		"a wrong structure": func(d *definition.Definition) { d.Name = "" },
		"not UTF-8":         func(d *definition.Definition) { d.Name = "\xff" },
	} {
		for made, d := range madeOf(t, change) {
			r, err := Definition(context.Background(), d, Inputs{Compose: composeFor(d)}, EveryTarget())
			if err != nil {
				t.Fatal(err)
			}
			if r.Facts != nil || len(r.Diagnostics) != 1 || r.Diagnostics[0].Severity != diag.SeverityError {
				t.Errorf("%s, %s: facts: %t, findings %+v", name, made, r.Facts != nil, r.Diagnostics)
			}
			for _, target := range slices.Sorted(maps.Keys(d.Targets)) {
				if _, ok := r.Resolved(target); ok {
					t.Errorf("%s, %s: there is a result for the target %s", name, made, target)
				}
			}
		}
	}
}
