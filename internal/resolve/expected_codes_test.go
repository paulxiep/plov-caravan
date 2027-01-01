package resolve

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
)

// What the corpus expects of each fixture that the structure of a definition refuses. Each finding is an error.
const expectedRejections = "../structure/testdata/reject.golden.json"

// expectedCode is a code as a file expects it.
type expectedCode struct{ file, code, severity string }

// catalogued is what the catalog says of a code.
type catalogued struct {
	severity string
	reserved bool
}

// codeFaults returns what is wrong with the codes that are expected, when the catalog is this one.
func codeFaults(expected []expectedCode, catalog map[string]catalogued) []string {
	var faults []string
	for _, e := range expected {
		switch known, ok := catalog[e.code]; {
		case !ok:
			faults = append(faults, fmt.Sprintf("%s: %s is not in the catalog", e.file, e.code))
		case known.reserved:
			faults = append(faults, fmt.Sprintf("%s: %s is reserved, and no diagnostic has it", e.file, e.code))
		case known.severity != e.severity:
			faults = append(faults, fmt.Sprintf("%s: %s is expected as %s, and the catalog has it as %s", e.file, e.code, e.severity, known.severity))
		}
	}
	return faults
}

// Every code that is expected of a fixture is one that a diagnostic can have, with the severity that it has there.
func TestExpectedCodesAreInTheCatalog(t *testing.T) {
	var expected []expectedCode
	for _, c := range judged(t) {
		for _, f := range slices.Concat(c.Findings, c.Refusals) {
			expected = append(expected, expectedCode{c.Fixture, f.Code, f.Severity})
		}
	}
	accepted := len(expected)
	data, err := os.ReadFile(expectedRejections)
	if err != nil {
		t.Fatal(err)
	}
	var rejections map[string][]struct{ Code string }
	if err := json.Unmarshal(data, &rejections); err != nil {
		t.Fatal(err)
	}
	for _, name := range slices.Sorted(maps.Keys(rejections)) {
		for _, f := range rejections[name] {
			expected = append(expected, expectedCode{"schema/reject/" + name, f.Code, "error"})
		}
	}
	if accepted == 0 || len(expected) == accepted {
		t.Fatalf("%d codes are expected of accepted fixtures and %d of rejected ones", accepted, len(expected)-accepted)
	}

	catalog := map[string]catalogued{}
	for _, e := range expected {
		if c, ok := diag.Lookup(e.code); ok {
			catalog[e.code] = catalogued{c.Severity().String(), c.Reserved()}
		}
	}
	for _, fault := range codeFaults(expected, catalog) {
		t.Error(fault)
	}
	t.Logf("%d different codes in %d findings", len(catalog), len(expected))
}

func TestCodeFaults(t *testing.T) {
	catalog := map[string]catalogued{
		"area.fails":   {severity: "error"},
		"area.warns":   {severity: "warning"},
		"area.retired": {severity: "error", reserved: true},
	}
	expected := []expectedCode{
		{"a.json", "area.fails", "error"},
		{"b.json", "area.warns", "warning"},
		{"c.json", "area.unknown", "error"},
		{"d.json", "area.retired", "error"},
		{"e.json", "area.warns", "error"},
		{"f.json", "area.fails", "warning"},
	}
	want := []string{
		"c.json: area.unknown is not in the catalog",
		"d.json: area.retired is reserved, and no diagnostic has it",
		"e.json: area.warns is expected as error, and the catalog has it as warning",
		"f.json: area.fails is expected as warning, and the catalog has it as error",
	}
	if got := codeFaults(expected, catalog); !slices.Equal(got, want) {
		t.Errorf("got %q\nwant %q", got, want)
	}
}
