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
	"github.com/paulxiep/caravan/internal/display"
	"github.com/paulxiep/caravan/internal/structure"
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

// TestDefinitionAnswers: a definition says of each part what the text said when it was
// read: where its key is, whether an edit reaches further, and whether its text is its
// own. Both answers of either kind are among them.
func TestDefinitionAnswers(t *testing.T) {
	text := "caravan: \"0.1\"\nname: shop\nentries: { api: &a { path: ./api }, web: *a, worker: { uses: [db] } }\nresources: { db: { type: db.sql } }\ntargets: { local: { runtime: docker-compose } }\n"
	l, found := Definition("f", []byte(text))
	if len(found) > 0 {
		t.Fatal(found)
	}
	given := map[string]int{}
	for pointer, place := range l.Places.All() {
		if key, ok := l.Definition.Positions.KeyAt(pointer); !ok || key.File != "f" || key.Line != place.Key.Line || key.Column != place.Key.Column {
			t.Errorf("the key of %q stands at %+v, want %+v", pointer, key, place.Key)
		}
		for _, onKey := range []bool{false, true} {
			plain, own := l.Definition.Positions.Plain(pointer, onKey), l.Definition.Positions.Own(pointer, onKey)
			if plain != l.Places.Plain(pointer, onKey) || own != l.Places.Own(pointer, onKey) {
				t.Errorf("%q, %t: plain %t, its own %t", pointer, onKey, plain, own)
			}
			given[fmt.Sprint(onKey, plain, own)]++
		}
	}
	if len(given) != 6 {
		t.Errorf("not every answer is among them: %v", given)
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
	_, found := Definition(name, fixtures(t)[name], func(q structure.Asked) (string, string) {
		if !q.Advise {
			t.Errorf("no edit may be told at %q", q.Pointer)
		}
		if !slices.Equal(q.Returned, []string{"/resources/jobs/retension"}) {
			t.Errorf("what is returned is said to be %q", q.Returned)
		}
		asked = append(asked, q.Pointer)
		return "it has another name now", ""
	})
	if !slices.Equal(asked, []string{"/resources/jobs/retension"}) || len(found) != 1 || found[0].Hint != "it has another name now" || found[0].Line != 8 {
		t.Errorf("asked %q, findings %+v", asked, found)
	}

	// For a key that is not plain the source is told so, and why there is no more
	// than a rule is added to what it says.
	const tied = "definitions/unknown-key-with-an-alias.yaml"
	_, found = Definition(tied, fixtures(t)[tied], func(q structure.Asked) (string, string) {
		if _, ok := q.Value.(map[string]any); !ok || !q.Plain("/resources/mail/type", true) || q.Plain("/resources/jobs/retention", false) {
			t.Errorf("asked with %+v", q)
		}
		return fmt.Sprintf("an edit may be told: %v", q.Advise), ""
	})
	if len(found) != 1 || found[0].Hint != "an edit may be told: false; "+display.EditReachesFurther {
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
	// The error of the types has the key in it, and is not passed on.
	if _, err := decodeTree(read.Tree); err == nil || !strings.Contains(err.Error(), "nothing_like_it") {
		t.Errorf("the control: the error is %v", err)
	}
	if len(found) == 1 && strings.Contains(found[0].Message+found[0].Hint, "nothing_like_it") {
		t.Errorf("%+v", found)
	}
}

func TestManyFindings(t *testing.T) {
	text := `{"caravan": "0.1", "name": "shop", "entries": {"api": {"uses": [` + strings.Repeat("1, ", 500) + `1]}}, "targets": {"local": {"runtime": "docker-compose"}}}`
	_, found := Definition("", []byte(text))
	if len(found) != maxFindings || found[1].Pointer != "/entries/api/uses/0" || found[0].Code != diag.DefinitionFindingsCut.String() || !strings.HasPrefix(found[0].Message, "402 more ") {
		t.Errorf("%d findings, the first two %+v", len(found), found[:2])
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
// document and after it, and does not read as a fault of the file. What the panic says
// can be text of the file, and is not passed on.
func TestLibraryPanics(t *testing.T) {
	const marker = "hunter2"
	works := func(n *yaml.Node) error { return yaml.Unmarshal([]byte("a: 1"), n) }
	for _, cause := range []any{"impossible: " + marker, errors.New(marker), []byte(marker)} {
		fails := func(*yaml.Node) error { panic(cause) }
		for _, d := range []documents{{fails}, {works, fails}} {
			r := &reading{text: newText([]byte("password: " + marker))}
			if _, _, ok := r.readDocuments(&d); ok || len(r.found) != 1 {
				t.Fatalf("read %v, findings %+v", ok, r.found)
			}
			f := r.found[0]
			if f.Code != diag.DefinitionInternal.String() || f.Line != 0 || f.Column != 0 || f.Pointer != "" || f.Hint != reportIt || f.Message != "the library Caravan reads YAML with failed, which is not a fault of the file" {
				t.Errorf("%+v", f)
			}
		}
	}
}

// TestLibraryErrors: an error of the YAML library is passed on when it is one of those
// that are listed, whole, and without the line it may begin with. Of any other one
// nothing is said but that the file is not valid, at the same place.
func TestLibraryErrors(t *testing.T) {
	const marker, listed = "hunter2", "did not find expected key"
	for text, invalid := range map[string]string{
		"password: " + marker + "\n":     "the file is not valid YAML",
		`{"password": ` + marker + `, }`: "the file is neither well-formed JSON nor YAML",
	} {
		for message, want := range map[string]string{
			"yaml: line 3: " + listed:                    invalid + ": " + listed, // the control
			"yaml: " + listed:                            invalid + ": " + listed,
			"yaml: line 3: cannot read " + marker:        invalid,
			"yaml: " + marker:                            invalid,
			marker:                                       invalid,
			"yaml: line 3: " + listed + " " + marker:     invalid,
			"yaml: line 3: " + marker + ": " + listed:    invalid,
			"yaml: line 3: line 4: " + listed:            invalid,
			"yaml: unknown anchor '" + marker + "' here": invalid + ": an alias stands here for an anchor that the file does not have before it",
			"": invalid,
		} {
			d := documents{func(*yaml.Node) error { return errors.New(message) }}
			r := &reading{text: newText([]byte(text))}
			r.readDocuments(&d)
			if len(r.found) != 1 || r.found[0].Code != diag.DefinitionSyntax.String() || r.found[0].Message != want || strings.Contains(r.found[0].Hint, marker) || r.found[0].Line != 0 {
				t.Errorf("%q: %+v, want %q", message, r.found, want)
			}
		}
	}

	// The place is there without the words as well, where the library has it.
	const broken = "a: 1\nb: c: d\n"
	for _, message := range []string{"mapping values are not allowed in this context", marker} {
		library := newDecoder([]byte(broken))
		if _, err := decode(library); err == nil {
			t.Fatal("no error")
		}
		r := &reading{text: newText([]byte(broken))}
		r.syntax(library, errors.New("yaml: line 2: "+message))
		if f := r.found[0]; (Position{f.Line, f.Column}) != (Position{2, 5}) || strings.Contains(f.Message, marker) || strings.HasSuffix(f.Message, message) != libraryMessages[message] {
			t.Errorf("%q: %+v", message, f)
		}
	}
}

// TestJSONErrors: the reader of JSON is given valid JSON alone. Were it given anything
// else, the error of the package json, which quotes the character it stopped at, would
// not be passed on.
func TestJSONErrors(t *testing.T) {
	for _, text := range []string{`{"a": 1 § 2}`, `{"a": {"b": t§}}`, `{"a": "\§"}`, `{"a": 1`} {
		r := &reading{text: newText([]byte(text))}
		if _, _, ok := r.readJSON(); ok && len(r.found) == 0 || len(r.found) != 1 || r.found[0].Code != diag.DefinitionSyntax.String() || r.found[0].Message != "the file is not valid JSON" || r.found[0].Hint != "" {
			t.Errorf("%s: %+v", text, r.found)
		}
		// The control: the error itself has what stands there.
		var v any
		if err := json.Unmarshal([]byte(text), &v); err == nil || strings.HasPrefix(err.Error(), "invalid character") == (text == `{"a": 1`) {
			t.Errorf("%s: the package json says %v", text, err)
		}
	}
}
