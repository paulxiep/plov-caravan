package load

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/paulxiep/caravan/definition"
	"github.com/paulxiep/caravan/internal/diag"
)

func load(t *testing.T, name string) Loaded {
	t.Helper()
	loaded, found := Definition(name, fixtures(t)[name])
	if len(found) > 0 || loaded.Definition == nil {
		t.Fatalf("%s: %v", name, found)
	}
	return loaded
}

// TestCorpusLoads loads every accepted definition, and requires that the typed
// value is written back as the document it was read from, with whole numbers
// written as integers.
func TestCorpusLoads(t *testing.T) {
	loaded := 0
	for _, dir := range []string{"schema/accept", "valid/accept"} {
		files := corpus(t, dir)
		for _, name := range names(files) {
			l, found := Definition(name, files[name])
			if len(found) > 0 || l.Definition == nil {
				t.Errorf("%s: %v", name, found)
				continue
			}
			data, err := json.Marshal(l.Definition)
			if err != nil {
				t.Fatal(err)
			}
			back, _ := Read("", data)
			if !reflect.DeepEqual(back.Tree, wholeNumbers(l.Tree)) {
				t.Errorf("%s comes back as %s", name, data)
			}
			loaded++
		}
	}
	t.Logf("%d definitions loaded and written back", loaded)
	if loaded < 78 {
		t.Errorf("only %d definitions were loaded", loaded)
	}
}

// TestCorpusRefused: every rejected definition gives findings, each at a place in
// its file, and no value.
func TestCorpusRefused(t *testing.T) {
	files := corpus(t, "schema/reject")
	for _, name := range names(files) {
		l, found := Definition(name, files[name])
		absent := l.Version == VersionAbsent
		if l.Definition != nil || absent == found.HasErrors() {
			t.Errorf("%s: definition %v, findings %v", name, l.Definition, found)
		}
		for _, d := range found {
			if d.Line < 1 || d.Column < 1 || d.File != name {
				t.Errorf("%s: %+v", name, d)
			}
		}
	}
	t.Logf("%d definitions refused or without a version", len(files))
}

func TestWholeNumberDecodes(t *testing.T) {
	for _, name := range []string{"definitions/shop.yaml", "definitions/shop.json"} {
		batch := load(t, name).Definition.Entries["worker"].Triggers[0].Queue.Batch
		if batch == nil || *batch != 1 {
			t.Errorf("%s: batch %v, want 1", name, batch)
		}
	}
}

func TestWhole(t *testing.T) {
	for number, want := range map[string]string{
		"1": "1", "1.0": "1", "1e2": "100", "1.50E1": "15", "-20.0": "-20", "100e-2": "1", "0.0": "0", "-0": "0", "0e99999999999999999999": "0",
		"123456789012345678901234567890.0": "123456789012345678901234567890", "1e+22": "10000000000000000000000",
		"1.5": "1.5", "1e-2": "1e-2", "1.000000000000000001": "1.000000000000000001", "0.10": "0.10",
	} {
		if got := whole(number); got != want {
			t.Errorf("%s: %s, want %s", number, got, want)
		}
	}
}

// TestDefinitionPositions: the position of a value is that of its key, and that of
// the anchored text where an alias stands for it.
func TestDefinitionPositions(t *testing.T) {
	const name = "definitions/shop.yaml"
	d := load(t, name).Definition
	for pointer, want := range map[string]Position{
		"":                                      {1, 1},
		"/entries/api/uses":                     {6, 5},
		"/entries/worker/uses":                  {6, 11},
		"/entries/worker/uses/1/access":         {8, 28},
		"/entries/worker/triggers/0/queue/from": {15, 18},
		"/resources/later":                      {24, 3},
		"/resources/later/type":                 {21, 5},
		"/resources/later/retention":            {26, 5},
	} {
		at, ok := d.Positions.At(pointer)
		if !ok || at != (definition.Position{File: name, Line: want.Line, Column: want.Column}) {
			t.Errorf("%s at %+v, %v; want %v", pointer, at, ok, want)
		}
	}
	data, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	without := *d
	without.Positions = definition.Positions{}
	bare, err := json.Marshal(without)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != string(bare) || strings.Contains(string(data), name) || strings.Contains(strings.ToLower(string(data)), "position") {
		t.Errorf("the positions are written: %s", data)
	}
}

// TestDigest pins the digest of one definition, so that it is known to be the same
// in every run, and requires that it changes with the definition only.
func TestDigest(t *testing.T) {
	const want = "0b2e88369189522d6d41cb306d86d956a1e0c5e5d7dc1126e506c41d7871ee7c"
	d := load(t, "definitions/shop.yaml").Definition
	if got := d.Positions.Digest(); got != want {
		t.Errorf("the digest is %s, want %s", got, want)
	}
	digest := func() string {
		got, err := Digest(d)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := digest(); got != want {
		t.Errorf("with positions the digest is %s", got)
	}
	d.Name = "other"
	if digest() == want {
		t.Error("the digest stays when the name changes")
	}
	d.Name = "shop"
	*d.Entries["worker"].Triggers[0].Queue.Batch = 2
	if digest() == want {
		t.Error("the digest stays when a batch changes")
	}
}

// TestNoVersion: a text without a version comes back with what a reader of older
// files needs.
func TestNoVersion(t *testing.T) {
	const name = "definitions/version-absent.yaml"
	l, found := Definition(name, fixtures(t)[name])
	if found != nil || l.Definition != nil || l.Version != VersionAbsent || l.Tree == nil {
		t.Errorf("%+v, %v", l, found)
	}
	if at, ok := l.Places.At("/entries/api/kind"); !ok || at.Key != (Position{2, 19}) {
		t.Errorf("kind at %v, %v", at, ok)
	}
}

// TestKeyHints: a source is asked with the pointer of an unknown key, and its hint
// stands in the finding.
func TestKeyHints(t *testing.T) {
	const name = "definitions/misspelled-key.yaml"
	var asked []string
	_, found := Definition(name, fixtures(t)[name], func(pointer string, advise bool) (string, string) {
		if !advise {
			t.Errorf("no edit may be told at %q", pointer)
		}
		asked = append(asked, pointer)
		return "it has another name now", ""
	})
	if !slices.Equal(asked, []string{"/resources/jobs/retension"}) || len(found) != 1 || found[0].Hint != "it has another name now" || found[0].Line != 8 {
		t.Errorf("asked %q, findings %+v", asked, found)
	}

	// For a key that is not plain the source is told so, and why there is no more
	// than a rule is added to what it says.
	const tied = "definitions/unknown-key-with-an-alias.yaml"
	_, found = Definition(tied, fixtures(t)[tied], func(_ string, advise bool) (string, string) {
		return fmt.Sprintf("an edit may be told: %v", advise), ""
	})
	if len(found) != 1 || found[0].Hint != "an edit may be told: false; "+tiedPart {
		t.Errorf("findings %+v", found)
	}
}

// TestSchemaAndTypesDisagree: were the schema to accept what the types refuse, the
// author is told that the fault is not theirs.
func TestSchemaAndTypesDisagree(t *testing.T) {
	read, _ := Read("f", []byte(`{"caravan": "0.1", "name": "shop", "nothing_like_it": 1}`))
	l, found := typed("f", read)
	if l.Definition != nil || l.Tree != nil || len(found) != 1 || found[0].Code != diag.DefinitionInternal.String() || found[0].Hint == "" || found[0].File != "f" {
		t.Errorf("%+v, %+v", l, found)
	}
}

func TestManyFindings(t *testing.T) {
	text := `{"caravan": "0.1", "name": "shop", "entries": {"api": {"uses": [` + strings.Repeat("1, ", 500) + `1]}}, "targets": {"local": {"runtime": "docker-compose"}}}`
	_, found := Definition("", []byte(text))
	if len(found) != maxFindings || found[0].Pointer != "/entries/api/uses/0" {
		t.Errorf("%d findings, the first %+v", len(found), found[0])
	}
}

// documents is a decoder that gives a fixed sequence of outcomes.
type documents []func(*yaml.Node) error

func (d *documents) Decode(v any) error {
	next := (*d)[0]
	*d = (*d)[1:]
	return next(v.(*yaml.Node))
}

// TestLibraryPanics: a panic of the YAML library is a finding, in the first
// document and after it, and does not read as a fault of the file.
func TestLibraryPanics(t *testing.T) {
	fails := func(*yaml.Node) error { panic("impossible") }
	works := func(n *yaml.Node) error { return yaml.Unmarshal([]byte("a: 1"), n) }
	for _, d := range []documents{{fails}, {works, fails}} {
		r := &reading{text: newText([]byte("a: 1"))}
		if _, _, ok := r.readDocuments(&d); ok || len(r.found) != 1 {
			t.Fatalf("read %v, findings %+v", ok, r.found)
		}
		if f := r.found[0]; f.Code != diag.DefinitionInternal.String() || f.Line != 0 || f.Column != 0 || f.Pointer != "" || f.Hint != reportIt || !strings.Contains(f.Message, "not a fault of the file: impossible") {
			t.Errorf("%+v", f)
		}
	}
	// Without the places the library keeps, the line in its message is not used.
	d := documents{func(*yaml.Node) error { return errors.New("yaml: line 3: something") }}
	r := &reading{}
	r.readDocuments(&d)
	if f := r.found[0]; f.Line != 0 || f.Message != "the file is not valid YAML: something" {
		t.Errorf("%+v", f)
	}
}
