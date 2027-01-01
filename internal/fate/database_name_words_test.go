package fate

import (
	"regexp"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/edit"
)

// shownOf returns every text that the findings of a file show, from the whole answer and
// from the rows alone.
func shownOf(t testing.TB, text string) []string {
	t.Helper()
	var out []string
	for _, all := range []diag.Diagnostics{checkShown(t, text), unversionedOf(t, text)} {
		for _, d := range all {
			out = append(out, d.Message, d.Hint, d.Pointer)
		}
	}
	return out
}

func database(members string) string {
	return "name: shop\nresources:\n  db:\n    type: db.sql\n    " + strings.ReplaceAll(members, "; ", "\n    ") + "\n"
}

// No message, hint or pointer has a value of either key, whichever of them is asked about.
func TestNoDatabaseNameIsShown(t *testing.T) {
	for _, c := range []struct {
		members string
		values  []string
		choice  bool
	}{
		{"dbname: 42", []string{"42", "0x2a"}, false},
		{"dbname: 0x2a", []string{"42", "0x2a"}, false},
		{"dbname: true", []string{"true"}, false},
		{"dbname: marker_one", []string{"marker"}, false},
		{"dbname: marker_one; database: marker_two", []string{"marker"}, true},
		{"dbname: marker_one; database: 4242", []string{"marker", "4242"}, true},
		{"dbname: 4242; database: marker_two", []string{"marker", "4242"}, true},
	} {
		for _, shown := range shownOf(t, database(c.members)) {
			for _, value := range c.values {
				if strings.Contains(strings.ToLower(shown), value) {
					t.Errorf("%s: %q is in %q", c.members, value, shown)
				}
			}
		}
		s := checked(t, database(c.members))
		if len(s.found) != 1 {
			t.Errorf("%s: %q", c.members, labels(s.found))
		}
		if told := told(t, s, "database-name renamed /resources/db/dbname"); told.asks != c.choice || c.choice != strings.Contains(told.hint(), "decide which holds") {
			t.Errorf("%s: asks %v: %s", c.members, told.asks, told.hint())
		}
	}
}

var claimsToKeep = regexp.MustCompile(`(?i)\b(keep|keeps|kept|stay|stays|remains|preserve[sd]?)\b`)

// The tree holds one null for three spellings that the old format read in two ways. The
// findings say that, are the same for all three, and promise no name before there is one.
func TestNullDatabaseNamePromisesNothing(t *testing.T) {
	const notice = "database-name-null default-changed /resources/db"
	var first string
	for _, written := range []string{"dbname:", "dbname: null", "dbname: ~"} {
		text := database(written)
		shown := shownOf(t, text)
		for _, one := range shown {
			if claimsToKeep.MatchString(one) {
				t.Errorf("%s: it claims that something is kept: %s", written, one)
			}
		}
		if all := strings.Join(shown, "\n"); first == "" {
			first = all
		} else if all != first {
			t.Errorf("%s has other words than the first spelling:\n%s\n%s", written, all, first)
		}

		s := checked(t, text)
		wants(t, told(t, s, "database-name renamed /resources/db/dbname"), written, 1, []string{`remove "dbname"`}, nil)
		wants(t, told(t, s, notice), written, 1, []string{`state "database"`, "in quotes", `"caravan"`}, nil)
		for _, f := range s.found {
			if label(f) != notice {
				continue
			}
			for _, says := range []string{"is not known", `the old format read "dbname" with nothing after it as the default, and "null" and "~" as names`} {
				if !strings.Contains(f.diagnostic.Message, says) {
					t.Errorf("%s: %q is not in %q", written, says, f.diagnostic.Message)
				}
			}
		}
		// The notice is there until the name is stated, and for no longer.
		if left := s.next(t, []edit.Edit{remove("/resources/db/dbname")}); len(left.found) == 0 {
			t.Errorf("%s: nothing is said once the key is gone and no name is stated", written)
		}
		if left := s.next(t, []edit.Edit{remove("/resources/db/dbname"), set("/resources/db/database", "null")}); len(left.found) > 0 {
			t.Errorf("%s: with a name stated, %q", written, labels(left.found))
		}
	}
	// The words are looked for in a finding that has them.
	if !claimsToKeep.MatchString(strings.Join(shownOf(t, "resources: {db: {type: db.sql}}"), "\n")) {
		t.Error("where the old name is known, no finding says how to keep it")
	}
}
