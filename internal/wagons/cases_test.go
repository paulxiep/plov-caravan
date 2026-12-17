package wagons

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/wagons"
)

const casesDir = "../../testdata/wagons/cases"

type caseSpec struct {
	Dir     []string `json:"dir"`
	Exclude []string `json:"exclude"`
}

func readCase(t *testing.T, name string) (caseSpec, []byte) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(casesDir, name, "case.json"))
	if err != nil {
		t.Fatal(err)
	}
	var c caseSpec
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	want, err := os.ReadFile(filepath.Join(casesDir, name, "expected.json"))
	if err != nil {
		t.Fatal(err)
	}
	return c, want
}

// scanCase scans every dir of a case in order through a recorder over fsys,
// and returns the records' bytes, one after another, and the recorders.
func scanCase(t *testing.T, fsys fs.FS, c caseSpec, wrap func(*recorder) fs.FS) ([]byte, []*recorder) {
	t.Helper()
	var out []byte
	var recs []*recorder
	for _, dir := range c.Dir {
		opts := wagons.Options{Dir: dir, Exclude: c.Exclude}
		rec := newRecorder(t, fsys, opts)
		recs = append(recs, rec)
		res, _, err := Scan(context.Background(), wrap(rec), opts)
		if err != nil {
			t.Fatalf("dir %q: %v", dir, err)
		}
		b, err := wagons.Encode(res.List)
		if err != nil {
			t.Fatalf("dir %q: %v", dir, err)
		}
		out = append(out, b...)
	}
	return out, recs
}

// TestCases scans every committed case, every dir in order, and compares the
// records with expected.json byte for byte: over the directory on disk, over a
// MapFS of the same files, over the directory with every listing reversed, and
// over a file system without Lstat. Each run goes through a recorder.
func TestCases(t *testing.T) {
	entries, err := os.ReadDir(casesDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 54 {
		t.Errorf("found %d cases, want 54", len(entries))
	}
	plain := func(r *recorder) fs.FS { return r }
	for _, e := range entries {
		name := e.Name()
		t.Run(name, func(t *testing.T) {
			c, want := readCase(t, name)
			tree := filepath.Join(casesDir, name, "tree")
			for _, mode := range []struct {
				name string
				fsys fs.FS
				wrap func(*recorder) fs.FS
			}{
				{"os.DirFS", os.DirFS(tree), plain},
				{"MapFS", mapOf(t, tree), plain},
				{"reversed listings", os.DirFS(tree), func(r *recorder) fs.FS { return reversed{r} }},
				{"no Lstat", os.DirFS(tree), func(r *recorder) fs.FS { r.parents = true; return withoutLstat{r} }},
			} {
				t.Run(mode.name, func(t *testing.T) {
					got, _ := scanCase(t, mode.fsys, c, mode.wrap)
					equalBytes(t, "records", got, want)
				})
			}
		})
	}
}

// TestOtherLanguagesOpenNothing: the Go folder gives no row and none of its
// files is opened, the descriptions beside the sources included; the one
// TypeScript file is opened, because TypeScript is read, and gives nothing.
func TestOtherLanguagesOpenNothing(t *testing.T) {
	c, _ := readCase(t, "other-languages")
	_, recs := scanCase(t, os.DirFS(filepath.Join(casesDir, "other-languages", "tree")), c, func(r *recorder) fs.FS { return r })
	for _, r := range recs {
		if len(r.opened) != 1 || r.opened["web/src/client.ts"] != 1 {
			t.Errorf("opened %v, want only web/src/client.ts", r.opened)
		}
	}
}

// TestExcludedDirectoriesHoldFiles: an exclusion that names a directory of
// the tree must hide something, or the case shows nothing; this also catches
// a directory that Git ignores and a checkout therefore lacks. A case whose
// `shows` says it is "naming nothing" is the exception.
func TestExcludedDirectoriesHoldFiles(t *testing.T) {
	entries, err := os.ReadDir(casesDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		name := e.Name()
		raw, err := os.ReadFile(filepath.Join(casesDir, name, "case.json"))
		if err != nil {
			t.Fatal(err)
		}
		c, _ := readCase(t, name)
		if strings.Contains(string(raw), "naming nothing") {
			continue
		}
		for _, dir := range c.Dir {
			for _, x := range c.Exclude {
				if dir != "." && !strings.HasPrefix(x, dir+"/") {
					continue
				}
				files := 0
				_ = filepath.WalkDir(filepath.Join(casesDir, name, "tree", x), func(_ string, d fs.DirEntry, err error) error {
					if err == nil && d.Type().IsRegular() {
						files++
					}
					return nil
				})
				if files == 0 {
					t.Errorf("%s: the exclusion %q holds no file", name, x)
				}
			}
		}
	}
}
