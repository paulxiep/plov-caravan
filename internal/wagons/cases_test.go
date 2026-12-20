package wagons

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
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
	if len(entries) != 72 {
		t.Errorf("found %d cases, want 72", len(entries))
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

// TestOtherLanguagesOpenNothing: the Go, Java and TypeScript files are opened,
// because those languages are read, and give nothing; the Scala, Kotlin and
// upper-case .JAVA files beside the Java one, each holding a generated head
// that would give a row, are never opened, and nor are the descriptions beside
// the sources.
func TestOtherLanguagesOpenNothing(t *testing.T) {
	c, _ := readCase(t, "other-languages")
	_, recs := scanCase(t, os.DirFS(filepath.Join(casesDir, "other-languages", "tree")), c, func(r *recorder) fs.FS { return r })
	for _, r := range recs {
		if len(r.opened) != 3 || r.opened["svc/main.go"] != 1 || r.opened["web/src/client.ts"] != 1 || r.opened["jvm/App.java"] != 1 {
			t.Errorf("opened %v, want only svc/main.go, web/src/client.ts and jvm/App.java", r.opened)
		}
	}
}

// javaSample is the description the Java cases state: Sample 1.0.0, a copy of a
// file of the conformance kit. The digest is written here, from the file's
// sha256sum, apart from the scanner and the encoder.
var javaSample = wagons.Description{
	Path:    "sample.interface.json",
	Version: "1.0.0",
	Digest:  "sha256:5e3d9db7912eaecd3ab152b407430aea24ee04bb44da49a94f0d34c9467ee0cc",
}

// TestJavaCallerReferences verifies that a generated Java caller yields no row
// and no diagnostic, and one reference, written here by hand from the rule:
// the path of the file, the line and column of its @, the language, the name,
// and the description's path, version and digest.
func TestJavaCallerReferences(t *testing.T) {
	tree := os.DirFS(filepath.Join(casesDir, "java-caller", "tree"))
	res, _, err := Scan(context.Background(), tree, wagons.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.List.Wagons) != 0 || len(res.List.Diagnostics) != 0 {
		t.Fatalf("got %d wagons, %d diagnostics; want 0, 0", len(res.List.Wagons), len(res.List.Diagnostics))
	}
	want := []Reference{{File: "Sample.java", Line: 4, Column: 1, Language: "java", Name: "Sample", Description: javaSample}}
	if !reflect.DeepEqual(res.References, want) {
		t.Fatalf("got references %+v, want %+v", res.References, want)
	}
}

// TestJavaProviderGivesNoReference: a generated Java provider gives its row and
// no reference; a stale provider and a stale caller give neither.
func TestJavaProviderGivesNoReference(t *testing.T) {
	for _, tc := range []struct {
		name string
		rows int
	}{{"java-provider", 1}, {"java-layout", 1}, {"java-escapes", 2}, {"java-stale", 0}, {"java-stale-same-version", 0}, {"java-marker-faults", 0}, {"java-not-listed", 0}, {"java-malformed-source", 0}} {
		res, _, err := Scan(context.Background(), os.DirFS(filepath.Join(casesDir, tc.name, "tree")), wagons.Options{})
		if err != nil {
			t.Fatal(err)
		}
		if len(res.List.Wagons) != tc.rows || len(res.References) != 0 {
			t.Errorf("%s: got %d rows and %d references, want %d and 0", tc.name, len(res.List.Wagons), len(res.References), tc.rows)
		}
		for _, w := range res.List.Wagons {
			if w.Language != "java" {
				t.Errorf("%s: row %+v is not a java row", tc.name, w)
			}
		}
	}
}

// TestGoCallerReferences verifies that a generated Go caller yields no row and
// records one "go" reference in Result.References.
func TestGoCallerReferences(t *testing.T) {
	tree := os.DirFS(filepath.Join(casesDir, "go-caller", "tree"))
	res, _, err := Scan(context.Background(), tree, wagons.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.List.Wagons) != 0 || len(res.List.Diagnostics) != 0 {
		t.Fatalf("got %d wagons, %d diagnostics; want 0, 0", len(res.List.Wagons), len(res.List.Diagnostics))
	}
	if len(res.References) != 1 || res.References[0].Language != "go" || res.References[0].Name != "Sample" {
		t.Fatalf("got references %+v, want 1 go reference to Sample", res.References)
	}
}

// TestGoIgnoredFilesOpenNothing verifies that *_test.go, _*.go and .*.go files
// are never opened by the walk.
func TestGoIgnoredFilesOpenNothing(t *testing.T) {
	c, _ := readCase(t, "go-ignored-files")
	_, recs := scanCase(t, os.DirFS(filepath.Join(casesDir, "go-ignored-files", "tree")), c, func(r *recorder) fs.FS { return r })
	for _, r := range recs {
		if len(r.opened) != 0 {
			t.Errorf("opened %v, want none", r.opened)
		}
	}
}

// TestNonWagonDescriptionsScanClean verifies that scanning the repository's
// non-wagon interface description fixtures yields 0 wagon rows and 0 references.
func TestNonWagonDescriptionsScanClean(t *testing.T) {
	for _, dir := range []string{
		"../../testdata/interface",
		"../../conformance/testdata",
		"../../conformance/wire/testdata",
	} {
		t.Run(dir, func(t *testing.T) {
			res, _, err := Scan(context.Background(), os.DirFS(dir), wagons.Options{})
			if err != nil {
				t.Fatal(err)
			}
			if len(res.List.Wagons) != 0 {
				t.Errorf("%s: got %d wagons, want 0", dir, len(res.List.Wagons))
			}
			if len(res.References) != 0 {
				t.Errorf("%s: got %d references, want 0", dir, len(res.References))
			}
		})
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

// TestJavaFileSelection: the scan's own file filter selects a name that ends
// .java, byte for byte, and nothing else of the JVM.
func TestJavaFileSelection(t *testing.T) {
	langs := languages()
	for name, want := range map[string]string{
		"Billing.java": "java", "package-info.java": "java", "module-info.java": "java", ".java": "java",
		"Billing.JAVA": "", "Billing.Java": "", "Billing.scala": "", "Billing.kt": "", "Billing.class": "",
		"Billing.jar": "", "Billing.java.bak": "", "Billing.javax": "", "Billing.jav": "",
	} {
		l, ok := selectLanguage(langs, name)
		if got := l.Name; (want == "") == ok || got != want {
			t.Errorf("%s: selected %q (%v), want %q", name, got, ok, want)
		}
	}
}
