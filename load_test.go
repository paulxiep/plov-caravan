package caravan_test

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan"
	"github.com/paulxiep/caravan/definition"
	"github.com/paulxiep/caravan/internal/fate"
	"github.com/paulxiep/caravan/internal/load"
)

const (
	stated = "caravan: \"0.1\"\n"
	shop   = "name: shop\ntargets: { local: { runtime: docker-compose } }\n"
	noKeys = "entries: { api: {} }\n"
)

func loadText(text string) (*definition.Definition, caravan.Diagnostics) {
	return caravan.LoadDefinition(caravan.Document{Name: "f", Bytes: []byte(text)})
}

func codes(ds caravan.Diagnostics) []string {
	var out []string
	for _, d := range ds {
		out = append(out, d.Code)
	}
	return out
}

// TestLoadDefinition shows each row of what LoadDefinition returns.
func TestLoadDefinition(t *testing.T) {
	const missing = "definition.version-missing"
	for _, c := range []struct {
		name, text string
		codes      []string // nil where the text loads
	}{
		{"a definition", stated + shop + noKeys, nil},
		{"the same in JSON", `{"caravan": "0.1", "name": "shop", "entries": {"api": {}}, "targets": {"local": {"runtime": "docker-compose"}}}`, nil},
		{"a resource that is not there", stated + shop + "entries: { api: { uses: [db] } }\n", nil},
		{"no region", stated + "name: shop\ntargets: { cloud: { runtime: aws } }\n" + noKeys, nil},

		{"no YAML", "a: [\n", []string{"definition.syntax"}},
		{"nothing", "", []string{"definition.empty"}},
		{"a repeated key", stated + shop + shop, []string{"definition.duplicate-key", "definition.duplicate-key"}},
		{"two documents", stated + shop + "---\n" + stated, []string{"definition.multiple-documents"}},
		{"a version that is not a string", "caravan: 0.1\n" + shop, []string{"definition.version-not-string"}},
		{"another version", "caravan: \"0.2\"\n" + shop, []string{"definition.unsupported-version"}},

		{"a key refused by the schema", stated + shop + "entries: { api: { pth: ./api } }\n", []string{"definition.unknown-key"}},

		{"no version", shop + noKeys, []string{missing}},
		{"the key in another letter case", "Caravan: \"0.1\"\n" + shop + noKeys, []string{missing, "fate.unknown-key"}},
		{"the key in capitals", "CARAVAN: \"0.1\"\n" + shop + noKeys, []string{missing, "fate.unknown-key"}},

		// A text that was refused is not read as one of the format without a version.
		{"no version and a number the reader refuses", shop + "entries: { api: { port: 010 } }\n", []string{"definition.unsupported-value"}},
		{"no version and a repeated key", "name: shop\nname: shop\n", []string{"definition.duplicate-key"}},
	} {
		d, ds := loadText(c.text)
		if (d == nil) != ds.HasErrors() || (d == nil) != (c.codes != nil) {
			t.Errorf("%s: a definition: %t, diagnostics %+v", c.name, d != nil, ds)
		}
		got := codes(ds)
		if !slices.Equal(got, c.codes) {
			t.Errorf("%s: codes %q, want %q", c.name, got, c.codes)
		}
	}
}

// TestLoadedDefinition: a loaded definition has the values, the positions and the digest.
func TestLoadedDefinition(t *testing.T) {
	d, ds := loadText(stated + shop + noKeys)
	if d == nil || len(ds) != 0 {
		t.Fatalf("diagnostics %+v", ds)
	}
	digest, err := load.Digest(d)
	if err != nil || d.Positions.Digest() != digest {
		t.Errorf("the digest is %q, want %q, %v", d.Positions.Digest(), digest, err)
	}
	if at, ok := d.Positions.At("/entries/api"); !ok || at != (definition.Position{File: "f", Line: 4, Column: 12}) {
		t.Errorf("the entry stands at %+v, %t", at, ok)
	}
	if _, ok := d.Entries["api"]; !ok || d.Name != "shop" {
		t.Errorf("loaded %+v", d)
	}
}

// TestLoadUnversioned: a file without a version gets the whole answer of the rows of the
// older format, once, and nothing beside it.
func TestLoadUnversioned(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("internal", "compiler", "testdata", "invoice-parse-bootstrap.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	read, found := load.Read("old.yaml", data)
	if len(found) > 0 || read.Version != load.VersionAbsent {
		t.Fatalf("version %v, diagnostics %+v", read.Version, found)
	}
	want := fate.Unversioned("old.yaml", read.Tree, read.Places)
	d, ds := caravan.LoadDefinition(caravan.Document{Name: "old.yaml", Bytes: data})
	if d != nil || !ds.HasErrors() || !reflect.DeepEqual(ds, want) {
		t.Errorf("a definition: %t, diagnostics\n%+v\nwant\n%+v", d != nil, ds, want)
	}
}

// TestLoadFormerKey: a key of the older format in a file that states its version is an
// unknown key, with the hint of that format's row for it. The row knows which key it
// stands for, so that key is not reported as missing too. No other key is taken for it:
// a resource with a "kind" and no "type" lacks its type, since "kind" is its engine.
func TestLoadFormerKey(t *testing.T) {
	for _, c := range []struct {
		text, key, pointer string // the pointer of the key, and what a diagnostic shows of it
		stands             string
		codes              []string
	}{
		{"secrets: { stripe: { from: store, path: prod/stripe } }\n", "/secrets/stripe/path", "/secrets/stripe", "id",
			[]string{"definition.unknown-key"}},
		{"resources: { jobs: { kind: rabbitmq } }\n", "/resources/jobs/kind", "/resources/jobs/kind", "variant",
			[]string{"definition.missing-key", "definition.unknown-key"}},
	} {
		text := stated + shop + noKeys + c.text
		read, _ := load.Read("f", []byte(text))
		hint, key := fate.Hint(read.Tree, c.key, true, read.Places.Plain)
		d, ds := loadText(text)
		if hint == "" || key != c.stands || !strings.Contains(hint, `"`+c.stands+`"`) {
			t.Errorf("%s: the hint of the row is %q, for the key %q", c.key, hint, key)
		}
		if got := codes(ds); d != nil || !slices.Equal(got, c.codes) {
			t.Errorf("%s: the diagnostics are %+v", c.key, ds)
			continue
		}
		if last := ds[len(ds)-1]; last.Pointer != c.pointer || last.Hint != hint {
			t.Errorf("%s: got %+v, want the hint %q", c.key, last, hint)
		}
	}
}

// TestLoadCorpus loads every fixture of a definition: the value is nil exactly when there
// is an error, a second call says the same, the bytes stay as they were, and what is
// returned does not change with them afterwards.
func TestLoadCorpus(t *testing.T) {
	loaded, refused := 0, 0
	for _, dir := range []string{"definition", "load"} {
		err := filepath.WalkDir(filepath.Join("testdata", dir), func(name string, e fs.DirEntry, err error) error {
			if err != nil || e.IsDir() {
				return err
			}
			data, err := os.ReadFile(name)
			if err != nil {
				return err
			}
			doc := caravan.Document{Name: name, Bytes: bytes.Clone(data)}
			d, ds := caravan.LoadDefinition(doc)
			if (d == nil) != ds.HasErrors() {
				t.Errorf("%s: a definition: %t, diagnostics %+v", name, d != nil, ds)
			}
			if !bytes.Equal(doc.Bytes, data) {
				t.Errorf("%s: the bytes were changed", name)
			}
			for i := range doc.Bytes {
				doc.Bytes[i] = 'x'
			}
			again, dsAgain := caravan.LoadDefinition(caravan.Document{Name: name, Bytes: data})
			if !reflect.DeepEqual(d, again) || !reflect.DeepEqual(ds, dsAgain) {
				t.Errorf("%s: two calls differ: %+v and %+v", name, ds, dsAgain)
			}
			if d != nil {
				loaded++
			} else {
				refused++
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("%d fixtures loaded, %d refused", loaded, refused)
	if loaded < 78 || refused < 180 {
		t.Errorf("only %d fixtures loaded and %d refused", loaded, refused)
	}
}

// TestLoadShows holds what a diagnostic shows of the text of a file: a key or a value
// that is written at its own place, and nothing of what is below a secret, or is
// written once and read in more than one place, or cannot be read. The pointer then
// stops above it, and the line and column are still those of the text.
func TestLoadShows(t *testing.T) {
	const marker = "hunter2"
	for _, c := range []struct {
		name, text, code, pointer string
		line, column              int
		shown                     bool
	}{
		{"an unknown key", "entries: { api: { hunter2: 1 } }", "unknown-key", "/entries/api/hunter2", 4, 19, true},
		{"a refused value", "entries: { api: { singleton: hunter2 } }", "wrong-type", "/entries/api/singleton", 4, 19, true},
		{"a value beside an anchor", "entries: { api: { path: &p ./api, singleton: hunter2 } }", "wrong-type", "/entries/api/singleton", 4, 35, true},
		{"the id of a secret", noKeys + "secrets: { hunter2: { from: 1 } }", "wrong-type", "/secrets/hunter2/from", 5, 23, true},
		{"an entry that holds an alias", "entries: { web: { path: &p ./api }, hunter2: { path: *p, singleton: 1 } }", "wrong-type", "/entries/hunter2/singleton", 4, 58, true},

		{"the value of an unknown key", "entries: { api: { extra: hunter2 } }", "unknown-key", "/entries/api/extra", 4, 19, false},
		{"an unknown key of a secret", noKeys + "secrets: { stripe: { hunter2: 1 } }", "unknown-key", "/secrets/stripe", 5, 22, false},
		{"a refused value of a secret", noKeys + "secrets: { stripe: { from: hunter2 } }", "invalid-value", "/secrets/stripe/from", 5, 22, false},
		{"a map in a secret", noKeys + "secrets: { stripe: { name: { hunter2: [hunter2] } } }", "wrong-type", "/secrets/stripe/name", 5, 22, false},
		{"a text for a secret", noKeys + "secrets: { stripe: hunter2 }", "wrong-type", "/secrets/stripe", 5, 12, false},
		{"an alias as a value", "entries: { api: { path: &p hunter2, singleton: *p } }", "wrong-type", "/entries/api/singleton", 4, 25, false},
		{"an alias as a key", "entries: { api: { path: &k hunter2, *k : 1 } }", "unknown-key", "/entries/api", 4, 37, false},
		{"a key in a merged map", "entries: { api: { <<: { hunter2: 1 } } }", "unknown-key", "/entries/api", 4, 25, false},
		{"a key in an anchored map", "entries: &e { hunter2: { singleton: 1 } }", "wrong-type", "/entries", 4, 26, false},
		{"a value with a tag", "entries: { api: { path: !!str hunter2 } }", "unsupported-value", "/entries/api/path", 4, 19, false},
		{"an unreadable value of a secret", noKeys + "secrets: { stripe: { hunter2: 010 } }", "unsupported-value", "/secrets/stripe", 5, 22, false},
	} {
		d, ds := loadText(stated + shop + c.text + "\n")
		if d != nil || len(ds) != 1 {
			t.Errorf("%s: a definition: %t, diagnostics %+v", c.name, d != nil, ds)
			continue
		}
		f := ds[0]
		if f.Code != "definition."+c.code || f.Pointer != c.pointer || f.File != "f" || f.Line != c.line || f.Column != c.column {
			t.Errorf("%s: got %+v", c.name, f)
		}
		if strings.Contains(f.Message+f.Hint+f.Pointer, marker) != c.shown {
			t.Errorf("%s: the text is to be shown: %t, in %+v", c.name, c.shown, f)
		}
	}
}

// TestLoadUnversionedShows: of a file without a version no written value is shown.
func TestLoadUnversionedShows(t *testing.T) {
	d, ds := loadText(shop + "entries: { api: { nothing_like_it: hunter2 } }\nsecrets: { stripe: { path: hunter2 } }\nresources: { db: { kind: hunter2 } }\n")
	if d != nil || !slices.Contains(codes(ds), "definition.version-missing") {
		t.Errorf("a definition: %t, diagnostics %+v", d != nil, ds)
	}
	for _, f := range ds {
		if strings.Contains(f.Message+f.Hint+f.Pointer, "hunter2") {
			t.Errorf("a written value is shown in %+v", f)
		}
	}
}
