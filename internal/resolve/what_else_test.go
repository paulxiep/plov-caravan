package resolve

import (
	"slices"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
)

// whatElse returns what a call gives beside some refusals, each written as told does. A test
// about something else so says exactly what is refused as well: one that is not there fails
// it, and one that it does not name stays among the findings.
func whatElse(t *testing.T, r Result, refused ...string) Result {
	t.Helper()
	left := slices.Clone(refused)
	var found []Finding
	var all diag.Diagnostics
	for i, one := range told(r.Findings) {
		if at := slices.Index(left, one); at >= 0 {
			left = slices.Delete(left, at, at+1)
			continue
		}
		found, all = append(found, r.Findings[i]), append(all, r.Findings[i].Diagnostic)
	}
	if len(left) > 0 {
		t.Errorf("not refused: %q, among %q", left, told(r.Findings))
	}
	r.Findings, r.Diagnostics = found, all
	return r
}
