package resolve

import (
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestZoneKnown(t *testing.T) {
	for _, name := range []string{
		"UTC", "Europe/Paris", "America/Argentina/Buenos_Aires", "Asia/Bangkok",
		"US/Eastern", "GMT", "Etc/GMT+7", "GMT0", // links and fixed offsets are names of the database too
	} {
		if !zoneKnown(name) {
			t.Errorf("%q is refused", name)
		}
	}
	for _, name := range []string{
		"", "Z", "GMT+7", "+07:00", "Local", "local", "Factory", "europe/paris", "utc", "Europe", "Europe/",
		"Europe/Paris ", " Europe/Paris", "../Europe/Paris", "/usr/share/zoneinfo/UTC", "#", "Europe/Atlantis",
	} {
		if zoneKnown(name) {
			t.Errorf("%q is accepted", name)
		}
	}
}

func TestZoneSpelling(t *testing.T) {
	for name, want := range map[string]string{
		"europe/paris": "Europe/Paris", "EUROPE/PARIS": "Europe/Paris", "Europe/Paris": "Europe/Paris", "utc": "UTC",
		"Z": "", "Local": "", "factory": "", "": "",
	} {
		if got, ok := zoneSpelling(name); got != want || ok != (want != "") {
			t.Errorf("%q: %q, %v, want %q", name, got, ok, want)
		}
	}
}

// listed returns the names of a list, in its order.
func listed(list string) []string {
	var names []string
	for line := range strings.Lines(list) {
		if name := strings.TrimSuffix(line, "\n"); !strings.HasPrefix(name, "#") {
			names = append(names, name)
		}
	}
	return names
}

func TestZoneLists(t *testing.T) {
	generated, retained := listed(generatedZones), listed(retainedZones)
	if len(generated) < 400 {
		t.Errorf("the generated list has only %d names", len(generated))
	}
	byCase := map[string]string{}
	for _, list := range [][]string{generated, retained} {
		if !slices.IsSorted(list) {
			t.Error("a list is not in order")
		}
		for _, name := range list {
			if name == "" || strings.TrimSpace(name) != name {
				t.Errorf("a line that is no name: %q", name)
			}
			if other, ok := byCase[strings.ToLower(name)]; ok {
				t.Errorf("%q and %q are spelled alike", name, other)
			}
			byCase[strings.ToLower(name)] = name
			if !zoneKnown(name) {
				t.Errorf("%q is listed and refused", name)
			}
		}
	}
	if len(zoneNames()) != len(byCase) {
		t.Errorf("%d names are known and %d listed", len(zoneNames()), len(byCase))
	}
}

// A name that only the retained list holds is known.
func TestRetainedZones(t *testing.T) {
	names := readZones("# one\nEurope/Paris\n", "# two\nEurope/Atlantis\n")
	if len(names) != 2 || names["europe/paris"] != "Europe/Paris" || names["europe/atlantis"] != "Europe/Atlantis" {
		t.Errorf("got %v", names)
	}
}

// inventedZone is set for the run of this test's program in which ZONEINFO
// names a directory that holds that zone.
const inventedZone = "Invented/Zone"

// The machine's own zones change nothing: Go finds an invented zone where
// ZONEINFO says, and the rule still refuses it. Go reads ZONEINFO once, so the
// check is made in a new process.
func TestZonesIgnoreTheMachine(t *testing.T) {
	const child = "CARAVAN_TEST_ZONE_CHILD"
	if os.Getenv(child) != "" {
		if _, err := time.LoadLocation(inventedZone); err != nil {
			t.Errorf("Go does not find the invented zone, so this shows nothing: %v", err)
		}
		if zoneKnown(inventedZone) {
			t.Error("the invented zone is accepted")
		}
		if !zoneKnown("Europe/Paris") {
			t.Error("a listed zone that ZONEINFO's directory lacks is refused")
		}
		return
	}
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "Invented"), 0o755); err != nil {
		t.Fatal(err)
	}
	// The smallest file of a zone: one offset, named INV, and no change of it.
	zone := "TZif" + strings.Repeat("\x00", 16) +
		strings.Repeat("\x00", 16) + "\x00\x00\x00\x01" + "\x00\x00\x00\x04" + // one offset, four bytes of names
		"\x00\x00\x0e\x10" + "\x00" + "\x00" + "INV\x00"
	if err := os.WriteFile(filepath.Join(dir, "Invented", "Zone"), []byte(zone), 0o644); err != nil {
		t.Fatal(err)
	}
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(program, "-test.run=^TestZonesIgnoreTheMachine$", "-test.v")
	cmd.Env = append(os.Environ(), child+"=1", "ZONEINFO="+dir)
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "--- PASS: TestZonesIgnoreTheMachine") {
		t.Errorf("%v\n%s", err, out)
	}
}

// The rule has no means to ask the machine: its file imports nothing that
// reads a file, the environment or Go's own zones.
func TestZoneImports(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "zones.go", nil, parser.ImportsOnly)
	if err != nil {
		t.Fatal(err)
	}
	for _, spec := range file.Imports {
		path, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains([]string{"embed", "strings", "sync"}, path) {
			t.Errorf("zones.go imports %s", path)
		}
	}
}
