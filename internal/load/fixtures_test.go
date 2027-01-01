package load

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/definition"
	"github.com/paulxiep/caravan/internal/diag"
)

const fixtureDir = "../../testdata/load"

// expected is what testdata/load/expected.json states of one fixture.
type expected struct {
	Version  string    `json:"version"` // left out when the file is refused before it is known
	Findings []finding `json:"findings"`
}

type finding struct {
	Code    string `json:"code"`
	Pointer string `json:"pointer"`
	Line    int    `json:"line"`
	Column  int    `json:"column"`
	Message string `json:"message"`
	Hint    string `json:"hint"`
}

var versionNames = map[Version]string{
	VersionUnknown:   "",
	VersionAbsent:    "absent",
	VersionCurrent:   "current",
	VersionOther:     "other",
	VersionNotString: "not a string",
}

// placeholders stand in the files under bytes/ for what a text file in a
// repository cannot hold.
var placeholders = strings.NewReplacer(
	"<NUL>", "\x00", "<DEL>", "\x7f", "<FF>", "\xff", "<CR>", "\r",
	"<NEL>", "\u0085", "<LS>", "\u2028", "<PS>", "\u2029", "<BOM>", "\ufeff",
)

// The files under definitions/ are read as definitions, with the schema's judgment,
// and the others only as text.
var fixtureDirs = []string{"accept", "version", "reject", "bytes", "definitions"}

// fixtures returns the files under testdata/load by their path in it.
func fixtures(t testing.TB) map[string][]byte {
	t.Helper()
	files := map[string][]byte{}
	for _, dir := range fixtureDirs {
		entries, err := os.ReadDir(filepath.Join(fixtureDir, dir))
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			data, err := os.ReadFile(filepath.Join(fixtureDir, dir, e.Name()))
			if err != nil {
				t.Fatal(err)
			}
			if dir == "bytes" {
				data = []byte(placeholders.Replace(string(data)))
			}
			files[path.Join(dir, e.Name())] = data
		}
	}
	return files
}

func names(files map[string][]byte) []string {
	var out []string
	for name := range files {
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}

func findings(found diag.Diagnostics) []finding {
	out := []finding{}
	for _, d := range found {
		out = append(out, finding{d.Code, d.Pointer, d.Line, d.Column, d.Message, d.Hint})
	}
	return out
}

// expectations returns what expected.json states of each fixture.
func expectations(t *testing.T) map[string]expected {
	t.Helper()
	want, err := readExpectations(expectedJSON(t))
	if err != nil {
		t.Fatal(err)
	}
	return want
}

func expectedJSON(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(fixtureDir, "expected.json"))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// readExpectations reads the text of expected.json. The decoder refuses a member
// it does not know. It says nothing of text after the value, of a member written
// twice, or of a name in other letter case, so those are looked for here.
func readExpectations(data []byte) (map[string]expected, error) {
	var want map[string]expected
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&want); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("there is text after the JSON value")
	}
	for name, w := range want {
		if w.Findings == nil {
			return nil, fmt.Errorf("%s has no findings, not even an empty list", name)
		}
	}
	return want, exactNames(json.NewDecoder(bytes.NewReader(data)), reflect.TypeOf(want))
}

// exactNames reads the next value of a decoder, which has decoded into a type
// before, and requires that each member of an object is written once, and in the
// letter case of the type's own name for it.
func exactNames(dec *json.Decoder, typ reflect.Type) error {
	open, err := dec.Token()
	if err != nil || open != json.Delim('{') && open != json.Delim('[') {
		return err
	}
	seen := map[string]bool{}
	for dec.More() {
		var inside reflect.Type
		if open == json.Delim('{') {
			token, err := dec.Token()
			if err != nil {
				return err
			}
			name := token.(string)
			if seen[name] {
				return fmt.Errorf("the member %q is written twice", name)
			}
			seen[name] = true
			if typ.Kind() == reflect.Struct {
				for i := range typ.NumField() {
					if f := typ.Field(i); f.Tag.Get("json") == name {
						inside = f.Type
					}
				}
				if inside == nil {
					return fmt.Errorf("the member %q is not in the letter case of the format", name)
				}
			}
		}
		if inside == nil {
			inside = typ.Elem()
		}
		if err := exactNames(dec, inside); err != nil {
			return err
		}
	}
	_, err = dec.Token() // the closing brace or bracket
	return err
}

// TestExpectationsControls alters the text of expected.json in ways a decoder lets
// pass, and requires that each is refused for what it is.
func TestExpectationsControls(t *testing.T) {
	text := string(expectedJSON(t))
	const version, code, open = `{"version": "absent"`, `{"code": "definition.`, `"accept/alias-used-twice.json": {`
	for _, tc := range []struct{ name, text, want string }{
		{"a second value", text + "{}\n", "after the JSON value"},
		{"text that is no JSON", text + "x\n", "after the JSON value"},
		{"a member in other letter case", strings.Replace(text, version, `{"Version": "absent"`, 1), "letter case"},
		{"a member of a finding in other letter case", strings.Replace(text, code, `{"CODE": "definition.`, 1), "letter case"},
		{"a member written twice", strings.Replace(text, version, `{"version": "current", "version": "absent"`, 1), "written twice"},
		{"a member of a finding written twice", strings.Replace(text, code, `{"code": "x", "code": "definition.`, 1), "written twice"},
		{"a fixture written twice", strings.Replace(text, open, open+`"findings": []}, `+open, 1), "written twice"},
		{"an unknown member", strings.Replace(text, version, `{"note": "", "version": "absent"`, 1), "unknown field"},
		{"no findings", strings.Replace(text, `, "findings": []`, "", 1), "has no findings"},
	} {
		if tc.text == text {
			t.Errorf("%s: nothing was altered", tc.name)
		}
		if _, err := readExpectations([]byte(tc.text)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want an error that says %q", tc.name, err, tc.want)
		}
	}
}

// readFixture reads a fixture the way its folder says.
func readFixture(name string, data []byte) (Version, diag.Diagnostics) {
	if path.Dir(name) == "definitions" {
		loaded, found := Definition(name, data)
		return loaded.Version, found
	}
	res, found := Read(name, data)
	return res.Version, found
}

// differences says where the fixtures and what is expected of them differ.
func differences(files map[string][]byte, want map[string]expected) []string {
	var out []string
	for name := range want {
		if _, ok := files[name]; !ok {
			out = append(out, name+": expected.json lists it, and there is no such file")
		}
	}
	for name, data := range files {
		w, ok := want[name]
		if !ok {
			out = append(out, name+": expected.json does not list it")
			continue
		}
		version, found := readFixture(name, data)
		if err := failed(found); err != nil {
			out = append(out, name+": "+err.Error())
		}
		if got := versionNames[version]; got != w.Version {
			out = append(out, fmt.Sprintf("%s: version %q, want %q", name, got, w.Version))
		}
		if got := findings(found); !slices.Equal(got, w.Findings) {
			out = append(out, fmt.Sprintf("%s: findings\n%+v\nwant\n%+v", name, got, w.Findings))
		}
		for _, d := range found {
			if d.File != name || d.Severity != diag.SeverityError {
				out = append(out, fmt.Sprintf("%s: file %q, severity %v", name, d.File, d.Severity))
			}
		}
		if dir := path.Dir(name); dir == "accept" && len(found) > 0 || dir == "reject" && len(found) == 0 {
			out = append(out, fmt.Sprintf("%s: %d findings in that folder", name, len(found)))
		}
	}
	slices.Sort(out)
	return out
}

// TestFixtures holds every file under testdata/load to what expected.json says.
func TestFixtures(t *testing.T) {
	files := fixtures(t)
	for _, d := range differences(files, expectations(t)) {
		t.Error(d)
	}
	t.Logf("%d fixtures", len(files))
}

// TestFixturesControls alters what is expected, one thing at a time, and requires
// that the comparison finds exactly that.
func TestFixturesControls(t *testing.T) {
	const name = "definitions/misspelled-key.yaml"
	// The definitions alone: that nothing else differs, TestFixtures says of them all.
	other := func(name string) bool { return path.Dir(name) != "definitions" }
	files, want := fixtures(t), expectations(t)
	maps.DeleteFunc(files, func(name string, _ []byte) bool { return other(name) })
	maps.DeleteFunc(want, func(name string, _ expected) bool { return other(name) })
	alter := func(change func(*finding)) func(map[string][]byte, map[string]expected) {
		return func(_ map[string][]byte, want map[string]expected) {
			w := want[name]
			w.Findings = slices.Clone(w.Findings)
			change(&w.Findings[0])
			want[name] = w
		}
	}
	for what, change := range map[string]func(map[string][]byte, map[string]expected){
		"another code":    alter(func(f *finding) { f.Code = "definition.syntax" }),
		"another pointer": alter(func(f *finding) { f.Pointer += "/x" }),
		"another line":    alter(func(f *finding) { f.Line++ }),
		"another column":  alter(func(f *finding) { f.Column++ }),
		"another message": alter(func(f *finding) { f.Message += "." }),
		"another hint":    alter(func(f *finding) { f.Hint = "" }),
		"a finding more": func(_ map[string][]byte, want map[string]expected) {
			w := want[name]
			w.Findings = append(slices.Clone(w.Findings), finding{Code: "definition.syntax"})
			want[name] = w
		},
		"another version": func(_ map[string][]byte, want map[string]expected) {
			w := want[name]
			w.Version = "absent"
			want[name] = w
		},
		"a fixture with no expectation":  func(_ map[string][]byte, want map[string]expected) { delete(want, name) },
		"an expectation with no fixture": func(files map[string][]byte, _ map[string]expected) { delete(files, name) },
	} {
		files, want := maps.Clone(files), maps.Clone(want)
		change(files, want)
		if got := differences(files, want); len(got) != 1 || !strings.HasPrefix(got[0], name+": ") {
			t.Errorf("%s: %q", what, got)
		}
	}
}

// twinDifferences compares each YAML file that must have one with its JSON twin:
// the value, the version, the findings' codes and pointers and, for a definition,
// the typed value and its digest. It also returns how many pairs it compared.
func twinDifferences(files map[string][]byte) ([]string, int) {
	var out []string
	pairs := 0
	for _, name := range names(files) {
		if path.Ext(name) != ".yaml" {
			continue
		}
		twin, ok := files[strings.TrimSuffix(name, ".yaml")+".json"]
		dir := path.Dir(name)
		if !ok {
			if dir == "accept" || dir == "version" {
				out = append(out, name+" has no JSON twin")
			}
			continue
		}
		pairs++
		y, yFound := Definition("", files[name])
		j, jFound := Definition("", twin)
		if dir != "definitions" {
			y.Result, yFound = Read("", files[name])
			j.Result, jFound = Read("", twin)
		}
		if !reflect.DeepEqual(y.Tree, j.Tree) && dir != "definitions" || y.Version != j.Version {
			out = append(out, fmt.Sprintf("%s: value %v, version %v; its twin's: %v, version %v", name, y.Tree, y.Version, j.Tree, j.Version))
		}
		if a, b := codes(yFound), codes(jFound); !slices.Equal(a, b) {
			out = append(out, fmt.Sprintf("%s: findings %v, its twin's %v", name, a, b))
		}
		if (y.Definition == nil) != (j.Definition == nil) {
			out = append(out, name+": only one of the twins gives a definition")
		} else if y.Definition != nil && !sameDefinition(*y.Definition, *j.Definition) {
			out = append(out, name+": the definition is not its twin's")
		}
	}
	return out, pairs
}

// sameDefinition compares two definitions in all but the places they came from.
func sameDefinition(a, b definition.Definition) bool {
	same := a.Positions.Digest() != "" && a.Positions.Digest() == b.Positions.Digest()
	a.Positions, b.Positions = definition.Positions{}, definition.Positions{}
	return same && reflect.DeepEqual(a, b)
}

func codes(found diag.Diagnostics) []string {
	var out []string
	for _, d := range found {
		out = append(out, d.Code+" "+d.Pointer)
	}
	return out
}

func TestTwins(t *testing.T) {
	out, pairs := twinDifferences(fixtures(t))
	for _, d := range out {
		t.Error(d)
	}
	t.Logf("%d pairs", pairs)
}

// TestTwinsControls doctors one file of a pair and requires that it is noticed.
func TestTwinsControls(t *testing.T) {
	for _, tc := range []struct{ name, old, new string }{
		{"accept/merge-key.json", `"7d"`, `"4d"`},
		{"accept/batch-with-point.json", "1.0", "1"},
		{"version/current.json", `"0.1"`, `"0.2"`},
		{"definitions/shop.json", "8080", "8081"},
		{"definitions/shop.json", `"docker-compose"`, `"fargate"`},
	} {
		files := fixtures(t)
		doctored := strings.Replace(string(files[tc.name]), tc.old, tc.new, 1)
		if doctored == string(files[tc.name]) {
			t.Errorf("%s does not hold %s", tc.name, tc.old)
		}
		files[tc.name] = []byte(doctored)
		if out, _ := twinDifferences(files); len(out) == 0 {
			t.Errorf("%s with %s for %s is taken for the twin of its YAML file", tc.name, tc.new, tc.old)
		}
	}
	files := fixtures(t)
	delete(files, "accept/merge-key.json")
	if out, _ := twinDifferences(files); len(out) != 1 {
		t.Errorf("without a twin: %q", out)
	}
}

// onlyJSON lists the fixtures that are valid JSON and that the YAML library
// refuses, which is why there is a reader for JSON.
var onlyJSON = []string{"accept/escaped-slash.json", "accept/surrogate-pair.json", "bytes/line-separators.json", "definitions/shop.json"}

// readerDifferences reads each JSON file with the YAML reader as well, and
// compares the values and all places. The YAML reader is a parameter so that a
// control can give a wrong one.
func readerDifferences(files map[string][]byte, readYAML func([]byte) (any, *node, diag.Diagnostics)) ([]string, int) {
	var out []string
	compared := 0
	for _, name := range names(files) {
		j, found := Read("", files[name])
		if path.Ext(name) != ".json" || len(found) > 0 {
			continue
		}
		tree, root, found := readYAML(files[name])
		if slices.Contains(onlyJSON, name) {
			if len(found) == 0 {
				out = append(out, name+": the YAML reader takes it now")
			}
			continue
		}
		compared++
		if len(found) > 0 || !reflect.DeepEqual(tree, j.Tree) || !reflect.DeepEqual(root, j.Places.root) {
			out = append(out, fmt.Sprintf("%s: the YAML reader differs: %v", name, found))
		}
	}
	return out, compared
}

func asYAML(data []byte) (any, *node, diag.Diagnostics) {
	r := &reading{text: newText(bytes.TrimPrefix(data, []byte(byteOrderMark)))}
	tree, root, _ := r.readYAML()
	return tree, root, r.found
}

// TestReadersAgree holds the two readers equal on the JSON fixtures and on every
// definition of testdata/definition, the wrong ones too.
func TestReadersAgree(t *testing.T) {
	files := fixtures(t)
	for name, data := range corpus(t, ".") {
		files["definition/"+name] = data
	}
	out, compared := readerDifferences(files, asYAML)
	for _, d := range out {
		t.Error(d)
	}
	t.Logf("%d files read by both readers", compared)
}

func TestReadersAgreeControls(t *testing.T) {
	files := map[string][]byte{"f.json": []byte(`{"a": 1, "b": [true]}`)}
	for what, change := range map[string]func(any, *node){
		"nothing":        func(any, *node) {},
		"another value":  func(tree any, _ *node) { tree.(map[string]any)["a"] = json.Number("1.0") },
		"another line":   func(_ any, root *node) { root.members["a"].Key.Line++ },
		"another column": func(_ any, root *node) { root.members["b"].items[0].Value.Column++ },
	} {
		out, _ := readerDifferences(files, func(data []byte) (any, *node, diag.Diagnostics) {
			tree, root, found := asYAML(data)
			change(tree, root)
			return tree, root, found
		})
		if (len(out) == 0) != (what == "nothing") {
			t.Errorf("%s: %q", what, out)
		}
	}
}

// corpus returns the JSON files under a folder of testdata/definition.
func corpus(t testing.TB, dir string) map[string][]byte {
	t.Helper()
	files := map[string][]byte{}
	root := os.DirFS("../../testdata/definition")
	err := fs.WalkDir(root, dir, func(name string, _ fs.DirEntry, err error) error {
		if err != nil || path.Ext(name) != ".json" {
			return err
		}
		files[name], err = fs.ReadFile(root, name)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}
