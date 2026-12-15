package conformance_test

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/paulxiep/caravan"
	"github.com/paulxiep/caravan/wagons"
)

// The wagon list as a host uses it: source held in memory, caravan.ListWagons
// over it and the published encoder, on the public packages alone.

const wagonCases = "../testdata/wagons/cases"

// inMemory adds the files below dir to fsys.
func inMemory(t *testing.T, fsys fstest.MapFS, dir string) {
	t.Helper()
	disk := os.DirFS(dir)
	err := fs.WalkDir(disk, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := fs.ReadFile(disk, p)
		fsys[p] = &fstest.MapFile{Data: data}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func records(t *testing.T, fsys fs.FS, dirs, exclude []string) string {
	t.Helper()
	var out strings.Builder
	for _, dir := range dirs {
		list, _, err := caravan.ListWagons(context.Background(), fsys, wagons.Options{Dir: dir, Exclude: exclude})
		if err != nil {
			t.Fatal(err)
		}
		record, err := wagons.Encode(list)
		if err != nil {
			t.Fatal(err)
		}
		out.Write(record)
	}
	return out.String()
}

func TestListWagonsInMemory(t *testing.T) {
	entries, err := os.ReadDir(wagonCases)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		raw, err := os.ReadFile(filepath.Join(wagonCases, e.Name(), "case.json"))
		if err != nil {
			t.Fatal(err)
		}
		var c struct{ Dir, Exclude []string }
		if err := json.Unmarshal(raw, &c); err != nil {
			t.Fatal(err)
		}
		want, err := os.ReadFile(filepath.Join(wagonCases, e.Name(), "expected.json"))
		if err != nil {
			t.Fatal(err)
		}
		fsys := fstest.MapFS{}
		inMemory(t, fsys, filepath.Join(wagonCases, e.Name(), "tree"))
		if got := records(t, fsys, c.Dir, c.Exclude); got != string(want) {
			t.Errorf("%s: got\n%swant\n%s", e.Name(), got, want)
		}
	}
}

// TestListWagonsManyLanguages: Python, Rust, TypeScript and Go in one tree,
// scanned from two roots, one inside the other, with an exclusion. The
// records are the hand-written ones of the case the tree starts from.
func TestListWagonsManyLanguages(t *testing.T) {
	fsys := fstest.MapFS{"vendor/billing.py": {Data: []byte("from caravan_rpc import wagon\n@wagon\nclass Billing: pass\n")}}
	inMemory(t, fsys, filepath.Join(wagonCases, "roles-by-content", "tree"))
	inMemory(t, fsys, filepath.Join(wagonCases, "other-languages", "tree"))
	expected, err := os.ReadFile(filepath.Join(wagonCases, "roles-by-content", "expected.json"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.SplitAfter(string(expected), "\n")
	want := strings.Replace(lines[0], `"excluded":[]`, `"excluded":["vendor"]`, 1) + lines[2]
	if got := records(t, fsys, []string{".", "mixed"}, []string{"vendor"}); got != want {
		t.Errorf("got\n%swant\n%s", got, want)
	}
}
