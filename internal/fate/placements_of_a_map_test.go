package fate

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/edit"
)

// checkShown returns the findings of a text as they are shown.
func checkShown(t testing.TB, text string) diag.Diagnostics {
	t.Helper()
	r := read(t, text)
	return Check("caravan.yaml", r.Tree, r.Places)
}

// isPlacement says whether a finding is about an entry that a map places lambda or batch.
func isPlacement(f finding) bool { return f.row.id == "entry-lambda" || f.row.id == "entry-batch" }

// mapOfTarget is the map of entries of the target prod.
func mapOfTarget(tree any) map[string]any {
	p, _ := (&file{tree: tree}).placeAt("/targets/prod/entries")
	return mapOf(p.value)
}

// A fargate target without a map was never deployed, and now runs everything. One finding
// says so.
func TestNoMapSaysThatEveryEntryIsDeployed(t *testing.T) {
	for _, name := range []string{"entries/fargate-no-map", "entries/fargate-no-map-no-profile"} {
		says := 0
		for _, d := range checkShown(t, fixtureText(t, name)) {
			if !strings.Contains(d.Message+d.Hint, "every entry") {
				continue
			}
			says++
			if d.Pointer != "/targets/prod" || d.Code != diag.FateDefaultChanged.String() || !strings.Contains(d.Message, "deploys every entry") {
				t.Errorf("%s: %+v", name, d)
			}
		}
		if says != 1 {
			t.Errorf("%s: %d findings say it, want 1", name, says)
		}
	}
}

// Beside an entry that runs, one placed lambda or batch was left out, so to leave it out of
// the map changes nothing.
func TestEntryGoesFromTheMap(t *testing.T) {
	for _, name := range []string{"values/entry-lambda-fargate", "values/entry-batch-fargate", "values/entry-lambda-aws", "values/entry-batch-aws"} {
		s := checked(t, fixtureText(t, name))
		at := slices.IndexFunc(s.found, isPlacement)
		if at < 0 {
			t.Errorf("%s: %q", name, labels(s.found))
			continue
		}
		c := s.told[at]
		wants(t, c, name, 1, []string{"remove the entry from the map"}, nil)
		if want := []edit.Edit{remove(s.found[at].exact())}; c.asks || len(c.offers) != 1 || !reflect.DeepEqual(c.offers[0].edits, want) {
			t.Errorf("%s: asks %v, offers %+v", name, c.asks, c.offers)
			continue
		}
		after, _ := s.atOnce(t, 0)
		if got, want := mapOfTarget(after.tree), map[string]any{"api": "container"}; !reflect.DeepEqual(got, want) {
			t.Errorf("%s: the map is %v", name, got)
		}
		if found := loading(t, after.tree); after.hasErrors() || len(found) > 0 {
			t.Errorf("%s: %q, and it loads with %q", name, labels(after.found), found)
		}
	}
}

// lastOnes are files in which no entry of a map ran.
var lastOnes = []string{"entries/fargate-only-lambda", "entries/fargate-only-batch", "entries/fargate-only-lambda-and-batch"}

// inBothOrders has a file as it is, and with the runtime edited first.
func inBothOrders(t testing.TB, name string) map[string]string {
	t.Helper()
	text := fixtureText(t, name)
	edited := strings.Replace(text, "runtime: fargate", "runtime: aws", 1)
	if edited == text {
		t.Fatalf("%s is not on fargate", name)
	}
	return map[string]string{"fargate": text, "aws": edited}
}

// To take out the last entries leaves an empty map, which is refused, and to take out the
// map runs every entry. So neither is offered, both are said, and a placement is asked for.
// Until there is one the file is not migrated.
func TestLastEntriesOfAMap(t *testing.T) {
	for _, name := range lastOnes {
		for runtime, text := range inBothOrders(t, name) {
			s := checked(t, text)
			var rest []edit.Edit
			placements := 0
			for i, f := range s.found {
				if !isPlacement(f) {
					rest = append(rest, s.pick(t, i, 0)...)
					continue
				}
				placements++
				c := s.told[i]
				wants(t, c, name+" on "+runtime, 1, []string{"keep the map", "an empty map is refused", `without "entries" every entry is deployed`, `write "container"`}, nil)
				if !c.asks {
					t.Errorf("%s on %s: nothing is asked", name, runtime)
				}
				for _, o := range c.offers {
					for _, e := range o.edits {
						if !e.Choose || e.Pointer != f.exact() {
							t.Errorf("%s on %s: it offers %+v", name, runtime, e)
						}
					}
				}
			}
			if placements != len(mapOfTarget(s.tree)) || placements == 0 {
				t.Errorf("%s on %s: %d findings", name, runtime, placements)
			}

			open := s.next(t, joined(rest))
			if !open.hasErrors() || !slices.ContainsFunc(open.found, isPlacement) {
				t.Errorf("%s on %s: with no placement written, %q", name, runtime, labels(open.found))
			}
			if len(loading(t, open.tree)) == 0 {
				t.Errorf("%s on %s: it loads with no placement written", name, runtime)
			}

			// One entry is to run, and what is left is then an entry beside it.
			ids := sortedKeys(mapOfTarget(s.tree))
			one := open.next(t, []edit.Edit{set("/targets/prod/entries/"+ids[0], "container")})
			done, _ := one.atOnce(t, 0)
			if got := mapOfTarget(done.tree); !reflect.DeepEqual(got, map[string]any{ids[0]: "container"}) {
				t.Errorf("%s on %s: the map is %v", name, runtime, got)
			}
			if found := loading(t, done.tree); done.hasErrors() || len(found) > 0 {
				t.Errorf("%s on %s: with a placement, %q, and it loads with %q", name, runtime, labels(done.found), found)
			}
		}
	}
}

// Nothing remembers what the runtime was, so the advice is the same whichever is edited
// first, and what only tells about fargate is over.
func TestLastEntriesWhicheverIsEditedFirst(t *testing.T) {
	for _, name := range lastOnes {
		texts := inBothOrders(t, name)
		before, after := checkShown(t, texts["fargate"]), checkShown(t, texts["aws"])
		about := slices.DeleteFunc(slices.Clone(before), func(d diag.Diagnostic) bool { return !strings.HasPrefix(d.Pointer, "/targets/prod/entries/") })
		if len(about) == 0 || len(about) == len(before) {
			t.Errorf("%s: %+v", name, before)
		}
		// The same places, codes, words and advice, and nothing beside them.
		if !reflect.DeepEqual(about, after) {
			t.Errorf("%s: on fargate\n%+v\nand on aws\n%+v", name, about, after)
		}
	}
}
