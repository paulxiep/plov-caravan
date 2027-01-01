package fate

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/edit"
)

// A local bucket beside something managed: what the two notices say and offer, and what no
// offer may bring where an entry gets the region of a target.

// ofBeside counts the findings of the two rows, and returns the offers of the one about the
// region.
func ofBeside(s step) (region, keys int, offers []offer) {
	for i, f := range s.found {
		switch f.row.id {
		case "bucket-region":
			region++
			offers = append(offers, s.told[i].offers...)
		case "bucket-keys":
			keys++
			if len(s.told[i].offers) > 0 || strings.Contains(s.told[i].hint(), "AWS_") {
				keys = -100 // it asks for nothing
			}
		}
	}
	return region, keys, offers
}

const besideOnPlain = `
name: shop
entries: {api: {uses: [photos, jobs]}%s}
resources: {photos: {type: bucket}, jobs: {type: queue, composition: cloud-managed}}
targets: {dev: {runtime: docker-compose%s}}
`

// TestRegionIsOfferedOnce follows the edit of the region, alone and for two entries.
func TestRegionIsOfferedOnce(t *testing.T) {
	const second = ", worker: {uses: [jobs, photos]}"
	counted := func(name string, s step, region, keys, offers int) {
		t.Helper()
		r, k, o := ofBeside(s)
		if r != region || k != keys || len(o) != offers {
			t.Errorf("%s: %d about the region, %d about the keys, %d edits: want %d, %d, %d", name, r, k, len(o), region, keys, offers)
		}
		for _, one := range o {
			if want := []edit.Edit{set("/targets/dev/region", "us-east-1")}; len(one.edits) != 1 || textOfTree(t, one.edits) != textOfTree(t, want) {
				t.Errorf("%s: the edits are %v", name, one.edits)
			}
		}
	}
	alone := checked(t, fmt.Sprintf(besideOnPlain, "", ""))
	counted("no region", alone, 1, 1, 1)
	_, _, offers := ofBeside(alone)
	counted("the edit", alone.next(t, offers[0].edits), 0, 1, 0)
	counted("another region", alone.next(t, []edit.Edit{set("/targets/dev/region", "eu-west-1")}), 1, 1, 0)

	backed := checked(t, fmt.Sprintf(besideOnPlain, "", ", backend: {bucket: b, lock_table: l}"))
	counted("a backend", backed, 1, 1, 0)
	if i := slices.IndexFunc(backed.found, func(f finding) bool { return f.row.id == "backend-lacks-region" }); i < 0 || len(backed.told[i].offers) != 1 {
		t.Errorf("the missing region has no edit of its own: %q", labels(backed.found))
	}

	two := checked(t, fmt.Sprintf(besideOnPlain, second, ""))
	counted("two entries", two, 2, 2, 2)
	_, _, offers = ofBeside(two)
	for i, first := range offers {
		counted("two entries, by one", two.next(t, first.edits), 0, 2, 0)
		counted("two entries, by both", two.next(t, append(slices.Clone(first.edits), offers[1-i].edits...)), 0, 2, 0)
	}
	if once, edits := two.atOnce(t, 0); len(edits) != 1 {
		t.Errorf("the report asks for %v", edits)
	} else {
		counted("two entries, at once", once, 0, 2, 0)
	}
}

// givers returns for each name that an entry gets, or that a target can give it, by how many
// things it comes. It is worked out here from the whole file, with the rule of the region
// written out: with credentials an entry with anything has the one of the target, and without
// them one with a local bucket beside a managed queue. All regions under one name are one.
func givers(f *file) map[cell]map[string]bool {
	out := map[cell]map[string]bool{}
	give := func(entry, setting, by string) {
		at := cell{entry, setting}
		if out[at] == nil {
			out[at] = map[string]bool{}
		}
		out[at][by] = true
	}
	targets := f.section("targets")
	if len(targets) == 0 {
		targets = map[string]any{"": map[string]any{"runtime": "docker-compose"}}
	}
	for entry, ids := range usedBy(f) {
		gets := false
		for id := range ids {
			for _, n := range afresh(f.tree, id) {
				gets = true
				if n.source.section == "resources" && n.source.detail == "region" {
					give(entry, n.setting, "the region")
				} else if n.setting != "" {
					give(entry, n.setting, fmt.Sprint(n.source))
				}
			}
		}
		for _, target := range targets {
			target := mapOf(target)
			if runtime := textOf(target["runtime"]); runtime == "fargate" || runtime == "aws" {
				continue
			}
			bucket, queue := false, false
			for id := range ids {
				how := f.compositionOn(target, id)
				bucket = bucket || f.typeOf(id) == "bucket" && how == "oss-local"
				queue = queue || f.typeOf(id) == "queue" && how == "cloud-managed"
			}
			if gets && passes(target) || !passes(target) && bucket && queue {
				give(entry, "AWS_REGION", "the region")
			}
		}
	}
	return out
}

// twiceGiven are the names of the entries that several things give.
func twiceGiven(f *file) map[cell]bool {
	out := map[cell]bool{}
	for at, by := range givers(f) {
		if len(by) > 1 {
			out[at] = true
		}
	}
	return out
}

// heldToNames follows every set of the offers of one report in every order, each as it is
// written there. All orders give one file, and in none has an entry a name twice that it did not
// have twice.
func heldToNames(t *testing.T, name string, s step) (sets int) {
	t.Helper()
	var all [][][]edit.Edit // by finding: the offers
	for i := range s.told {
		var of [][]edit.Edit
		for k := range s.told[i].offers {
			of = append(of, s.edits(t, i, k))
		}
		if len(of) > 0 {
			all = append(all, of)
		}
	}
	if len(all) > 6 {
		t.Fatalf("%s: %d findings with an offer are too many for every order", name, len(all))
	}
	before := twiceGiven(s.f)
	ends := map[string]string{} // by the set: the file
	var follow func(tree any, taken map[int]int)
	follow = func(tree any, taken map[int]int) {
		sets++
		text := textOfTree(t, tree)
		if known, there := ends[fmt.Sprint(taken)]; there {
			if known != text {
				t.Errorf("%s: %v gives %s and %s", name, taken, known, text)
			}
		} else {
			ends[fmt.Sprint(taken)] = text
			for at := range twiceGiven(fileOf(t, text)) {
				if !before[at] {
					t.Errorf("%s: %v gives %+v twice:\n%s", name, taken, at, text)
				}
			}
		}
		for i := range all {
			if _, is := taken[i]; is {
				continue
			}
			for k, edits := range all[i] {
				after, fault := edit.Apply(tree, edits...)
				if fault != nil {
					t.Fatalf("%s: %v does not apply after %v: %v", name, edits, taken, fault.Reason)
				}
				with := maps.Clone(taken)
				with[i] = k
				follow(after, with)
			}
		}
	}
	follow(s.tree, map[int]int{})
	return sets
}
