package fate

import (
	"slices"
	"strings"
	"testing"
)

// TestNamesInFiles has the files in which the old name of a database could get a second
// owner, each beside one in which it could not. What is said is looked at, and then the
// advice is followed, all at once and one by one in both orders.
func TestNamesInFiles(t *testing.T) {
	const orders, reports = "shared-type-name default-changed /resources/orders", "shared-type-name default-changed /resources/reports"
	const offered = `"url" as "DATABASE_URL"`
	for _, c := range []struct {
		name     string
		findings []string // about a name
		says     []string // empty where the name is offered
	}{
		{"settings/two-databases-name-owned-by-cache", []string{orders}, []string{`the entry "api"`, `"hits"`, `"orders"`, "decide which"}},
		{"settings/two-databases-cache-in-another-entry", []string{orders}, nil},
		{"settings/two-databases-cache-on-the-same-target", []string{orders}, nil},
		{"settings/two-databases-name-owned-on-no-target", []string{orders}, []string{`the entry "api" would get`, `"hits"`, `"orders"`, "decide which"}},
		{"settings/two-databases-three-entries", []string{orders, reports}, []string{`"worker"`, "decide which"}},
		{"settings/two-databases-name-owned-by-a-trigger", []string{orders}, []string{`the entry "api"`, `"jobs"`, `"orders"`, "decide which"}},
	} {
		text := fixtureText(t, c.name)
		s := checked(t, text)
		var about []string
		for i, f := range s.found {
			if f.row.id != "shared-type-name" {
				continue
			}
			about = append(about, label(f))
			if c.says == nil {
				wants(t, s.told[i], c.name, 1, []string{offered}, nil)
				continue
			}
			wants(t, s.told[i], c.name, 0, c.says, []string{offered, "target"})
			if !s.told[i].asks {
				t.Errorf("%s: nothing is asked", c.name)
			}
			// The finding tells, and is no error of a target.
			if strings.Contains(f.diagnostic.Message, "target") || f.diagnostic.Severity.String() != "warning" {
				t.Errorf("%s: %+v", c.name, f.diagnostic)
			}
		}
		if !slices.Equal(about, c.findings) {
			t.Errorf("%s: %q, want %q", c.name, about, c.findings)
		}

		for number := range 2 {
			wrong, loads, _ := replayed(t, completed(t, text), number)
			if len(wrong) > 0 || !loads {
				t.Errorf("%s, offer %d: loads %v, %q", c.name, number, loads, wrong)
			}
		}
		after, _ := s.atOnce(t, 0)
		if twice := doubled(after.tree); len(twice) > 0 {
			t.Errorf("%s: %q", c.name, twice)
		}
		p, _ := (&file{tree: after.tree}).placeAt("/resources/orders/settings/url")
		if (p.value == "DATABASE_URL") != (c.says == nil) {
			t.Errorf("%s: the name in the end is %v", c.name, p.value)
		}
	}
}
