package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/paulxiep/caravan"
	"github.com/paulxiep/caravan/internal/fate"
	"github.com/paulxiep/caravan/internal/resolve"
)

// The corpus of definitions, judged by the command. The library judges a fixture with a
// compose file and a source tree that it is handed; the command finds both on a disk, so each
// context of an expectation is written out as a project directory.

const (
	corpusDefinitions  = "../../testdata/definition"
	corpusExpectations = "../../testdata/expectations"
	corpusCompose      = "../../testdata/compose"
	corpusSource       = "../../testdata/source"
	rejectedFindings   = "../../internal/structure/testdata/reject.golden.json"
)

// called runs a command of this package in this process. A process takes long to start under
// the race detector, and TestProcessGivesTheSame shows that it prints the same.
func called(run func([]string, io.Writer, io.Writer) int, args ...string) result {
	var stdout, stderr bytes.Buffer
	code := run(args, &stdout, &stderr)
	return result{stdout.String(), stderr.String(), code}
}

// printed is one diagnostic as "validate --json" prints it.
type printed struct {
	Code     string `json:"code"`
	Column   int    `json:"column"`
	File     string `json:"file"`
	Hint     string `json:"hint"`
	Line     int    `json:"line"`
	Message  string `json:"message"`
	Pointer  string `json:"pointer"`
	Severity string `json:"severity"`
}

// text writes a diagnostic as the command does without --json. It is written here on its own,
// so that the two forms are compared and not one with itself.
func (p printed) text() string {
	s := ""
	if p.File != "" {
		s = p.File + ": "
		if p.Line > 0 {
			s = p.File + ":" + strconv.Itoa(p.Line) + ":" + strconv.Itoa(p.Column) + ": "
		}
	}
	s += p.Severity + ": " + p.Message + " [" + p.Code + "]\n"
	if p.Hint != "" {
		s += "  hint: " + p.Hint + "\n"
	}
	return s
}

func asPrinted(d caravan.Diagnostic) printed {
	return printed{d.Code, d.Column, d.File, d.Hint, d.Line, d.Message, d.Pointer, d.Severity.String()}
}

// diagnosticsOf reads what "validate --json" has printed: one object with the list alone, on
// one line.
func diagnosticsOf(t *testing.T, got result) []printed {
	t.Helper()
	if got.stderr != "" {
		t.Errorf("with --json, standard error has %q", got.stderr)
	}
	var out struct {
		Diagnostics []printed `json:"diagnostics"`
	}
	dec := json.NewDecoder(strings.NewReader(got.stdout))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&out); err != nil || out.Diagnostics == nil {
		t.Fatalf("not the list of diagnostics: %v\n%s", err, got.stdout)
	}
	if strings.Index(got.stdout, "\n") != len(got.stdout)-1 {
		t.Errorf("not one line: %q", got.stdout)
	}
	return out.Diagnostics
}

// judgedBy runs validate on a definition with --json and without, checks that both say the
// same and that the exit status fits, and returns the diagnostics.
func judgedBy(t *testing.T, config string, args ...string) []printed {
	t.Helper()
	args = append([]string{"--config", config}, args...)
	asJSON := called(runValidate, append(args, "--json")...)
	found := diagnosticsOf(t, asJSON)
	want := result{}
	for _, p := range found {
		want.stderr += p.text()
		if p.Severity == "error" {
			want.code = 1
		}
	}
	if want.code == 0 {
		want.stdout = config + " is valid\n"
		if at := slices.Index(args, "--target"); at >= 0 {
			want.stdout = config + " is valid on the target " + strconv.Quote(args[at+1]) + "\n"
		}
	}
	if asJSON.code != want.code {
		t.Errorf("with --json the exit status is %d, want %d", asJSON.code, want.code)
	}
	if got := called(runValidate, args...); got != want {
		t.Errorf("without --json: got %+v\nwant %+v", got, want)
	}
	return found
}

// libraryOn returns what the library says of every target of a definition that it is handed
// under the name caravan.yaml.
func libraryOn(t *testing.T, definition []byte, in resolve.Inputs) []printed {
	t.Helper()
	d, found := caravan.LoadDefinition(caravan.Document{Name: "caravan.yaml", Bytes: definition})
	if d != nil {
		r, err := resolve.Definition(context.Background(), d, in, resolve.EveryTarget(), fate.KeyHint())
		if err != nil {
			t.Fatal(err)
		}
		found = append(found, r.Diagnostics...)
	}
	out := []printed{}
	for _, one := range found {
		out = append(out, asPrinted(one))
	}
	return out
}

// renamedFiles gives each diagnostic the name that its file has in a project. Every file must
// have one: a file that the table does not know is a fault.
func renamedFiles(t *testing.T, found []printed, names map[string]string) []printed {
	t.Helper()
	out := slices.Clone(found)
	for i := range out {
		if out[i].File == "" {
			continue
		}
		name, ok := names[out[i].File]
		if !ok {
			t.Errorf("the table has no name for the file %q", out[i].File)
		}
		out[i].File = name
	}
	return out
}

// expectedOne is one finding of an expectation. The target of a finding has no member in a
// public diagnostic.
type expectedOne struct {
	Code     string  `json:"code"`
	Pointer  string  `json:"pointer"`
	Severity string  `json:"severity"`
	Target   *string `json:"target"`
}

type corpusContext struct {
	Compose  *string       `json:"compose"`
	Source   *string       `json:"source"`
	Reads    []string      `json:"reads"`
	Rules    []expectedOne `json:"rules"`
	Refusals []expectedOne `json:"refusals"`
	// What is expected with no tree at all. The command always has one.
	RulesWithout    []expectedOne `json:"rules_without_source"`
	RefusalsWithout []expectedOne `json:"refusals_without_source"`
}

func decodeStrictly(t *testing.T, name string, data []byte, into any) {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
}

func contentOf(t *testing.T, name ...string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(name...))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// jsonBelow lists the .json files below a folder by their slash paths.
func jsonBelow(t *testing.T, dir string) []string {
	t.Helper()
	var names []string
	err := fs.WalkDir(os.DirFS(dir), ".", func(name string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && path.Ext(name) == ".json" {
			names = append(names, name)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return names
}

// project is a project directory and what the library is handed in its place.
type project struct {
	config string // the path of the definition
	in     resolve.Inputs
	// names gives each file that the library names its path in the project.
	names map[string]string
}

// projectOf writes a context out below dir: the bytes of the fixture, a copy of the source
// tree, and the compose file under the name that the command looks for.
func projectOf(t *testing.T, dir string, definition []byte, c corpusContext) project {
	t.Helper()
	p := project{config: filepath.Join(dir, "caravan.yaml")}
	p.names = map[string]string{"caravan.yaml": p.config}
	var states struct {
		Compose string
		Entries map[string]struct{ Path string }
	}
	if err := json.Unmarshal(definition, &states); err != nil {
		t.Fatal(err)
	}
	if c.Source != nil {
		tree := filepath.Join(corpusSource, *c.Source)
		copyTree(t, tree, dir)
		p.in.Source = os.DirFS(tree)
	} else {
		// The twin of a context with no tree has each directory that the definition names,
		// since without them the command would say that they are missing.
		for _, e := range states.Entries {
			if err := os.MkdirAll(filepath.Join(dir, filepath.FromSlash(e.Path)), 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	write(t, dir, "caravan.yaml", string(definition))
	if c.Compose != nil {
		data := contentOf(t, corpusCompose, *c.Compose)
		name := states.Compose
		if name == "" {
			name = "compose.yaml"
		}
		write(t, dir, name, string(data))
		p.in.Compose = &resolve.ComposeFile{Name: *c.Compose, Data: data}
		p.names[*c.Compose] = filepath.Join(dir, filepath.FromSlash(name))
	}
	return p
}

// split keeps the two kinds of finding apart, as an expectation does.
func split(found []printed) (rules, refusals []expectedOne) {
	for _, p := range found {
		one := expectedOne{Code: p.Code, Pointer: p.Pointer, Severity: p.Severity}
		if strings.HasPrefix(p.Code, "target.") {
			refusals = append(refusals, one)
		} else {
			rules = append(rules, one)
		}
	}
	return rules, refusals
}

// publicly takes the targets from findings, which the command does not print.
func publicly(found []expectedOne) []expectedOne {
	out := slices.Clone(found)
	for i := range out {
		out[i].Target = nil
	}
	return out
}

func inPublicOrder(a, b printed) int {
	for _, by := range []int{strings.Compare(a.File, b.File), a.Line - b.Line, a.Column - b.Column, strings.Compare(a.Code, b.Code)} {
		if by != 0 {
			return by
		}
	}
	return strings.Compare(a.Message, b.Message)
}

// TestCorpusAtTheCommand: every context of every expectation, as a project, gives what the
// expectation says, and word for word what the library says of the same.
func TestCorpusAtTheCommand(t *testing.T) {
	top := t.TempDir()
	contexts := 0 // what the files hold, by their text
	for _, name := range jsonBelow(t, corpusExpectations) {
		contexts += strings.Count(string(contentOf(t, corpusExpectations, name)), `"compose": `)
	}
	var fixtures []string
	for _, name := range jsonBelow(t, corpusDefinitions) {
		if strings.HasPrefix(name, "schema/accept/") || strings.HasPrefix(name, "valid/") {
			fixtures = append(fixtures, name)
		}
	}
	if expected := jsonBelow(t, corpusExpectations); !slices.Equal(fixtures, expected) {
		t.Fatalf("%d fixtures and %d expectations, or not of the same names", len(fixtures), len(expected))
	}

	projects, hints := 0, 0
	for _, name := range fixtures {
		var file struct {
			Contexts []corpusContext `json:"contexts"`
		}
		decodeStrictly(t, name, contentOf(t, corpusExpectations, name), &file)
		definition := contentOf(t, corpusDefinitions, name)
		for i, c := range file.Contexts {
			projects++
			t.Run(name+" "+strconv.Itoa(i), func(t *testing.T) {
				p := projectOf(t, filepath.Join(top, strconv.Itoa(projects)), definition, c)
				found := judgedBy(t, p.config)
				rules, refusals := split(found)
				if !slices.Equal(rules, publicly(c.Rules)) || !slices.Equal(refusals, publicly(c.Refusals)) {
					t.Errorf("got\n%+v\n%+v\nwant\n%+v\n%+v", rules, refusals, publicly(c.Rules), publicly(c.Refusals))
				}
				if want := renamedFiles(t, libraryOn(t, definition, p.in), p.names); !slices.Equal(found, want) {
					t.Errorf("got\n%+v\nand the library says\n%+v", found, want)
				}
				if !slices.IsSortedFunc(found, inPublicOrder) {
					t.Errorf("not in the order of files and places: %+v", found)
				}
				failed := slices.ContainsFunc(found, func(p printed) bool { return p.Severity == "error" })
				switch folder := path.Base(path.Dir(name)); folder {
				case "accept":
					if len(found) > 0 {
						t.Errorf("a clean fixture has %+v", found)
					}
				case "warned":
					if len(found) == 0 || failed {
						t.Error("a warned fixture has no finding, or an error")
					}
				case "rules", "refused", "mixed":
					if !failed {
						t.Error("the fixture has no error")
					}
				default:
					t.Errorf("no verdict is known for the folder %s", folder)
				}
				for _, p := range found {
					if p.Hint != "" {
						hints++
					}
				}
			})
		}
	}
	written, err := os.ReadDir(top)
	if err != nil {
		t.Fatal(err)
	}
	if projects != contexts || len(written) != projects {
		t.Errorf("%d projects of %d contexts, in %d directories", projects, contexts, len(written))
	}
	if projects < len(fixtures) || hints == 0 {
		t.Errorf("%d projects of %d fixtures, with %d hints", projects, len(fixtures), hints)
	}
	t.Logf("%d fixtures, %d projects, %d hints", len(fixtures), projects, hints)
}

// ofTheVersion are the rejected files whose fault is the version. The reader answers for it
// before the structure is looked at, so the command says something else than the structure
// does. A file with no version is read as one of the earlier format, of which the resource
// "db" is told that its default has changed.
var ofTheVersion = map[string][]expectedOne{
	"caravan-missing.json": {
		{Code: "definition.version-missing", Severity: "error"},
		{Code: "fate.default-changed", Pointer: "/resources/db", Severity: "warning"},
	},
	"caravan-number.json":        {{Code: "definition.version-not-string", Pointer: "/caravan", Severity: "error"}},
	"caravan-other-version.json": {{Code: "definition.unsupported-version", Pointer: "/caravan", Severity: "error"}},
}

// TestRejectedAtTheCommand: a definition of the wrong structure gives the one finding that is
// written down for it, and exit 1. The hint is that of the library, which knows more of a key
// of the earlier format than the structure alone does.
func TestRejectedAtTheCommand(t *testing.T) {
	var findings map[string][]struct {
		Code, Pointer, Message, Hint string
		OnKey                        bool
		Proposals                    int
	}
	decodeStrictly(t, rejectedFindings, contentOf(t, rejectedFindings), &findings)
	top := t.TempDir()
	var names []string
	for _, name := range jsonBelow(t, corpusDefinitions) {
		if !strings.HasPrefix(name, "schema/reject/") {
			continue
		}
		base := path.Base(name)
		names = append(names, base)
		t.Run(base, func(t *testing.T) {
			definition := contentOf(t, corpusDefinitions, name)
			write(t, top, base+"/caravan.yaml", string(definition))
			config := filepath.Join(top, base, "caravan.yaml")
			found := judgedBy(t, config)
			var got []expectedOne
			for _, p := range found {
				got = append(got, expectedOne{Code: p.Code, Pointer: p.Pointer, Severity: p.Severity})
				if p.Line == 0 || p.Column == 0 || p.Hint == "" {
					t.Errorf("a finding without its place or a hint: %+v", p)
				}
			}
			want, versioned := ofTheVersion[base]
			if !versioned {
				if len(findings[base]) != 1 {
					t.Fatalf("%d findings are written down", len(findings[base]))
				}
				one := findings[base][0]
				want = []expectedOne{{Code: one.Code, Pointer: one.Pointer, Severity: "error"}}
				if len(found) > 0 && found[0].Message != one.Message {
					t.Errorf("got the message %q\nwant %q", found[0].Message, one.Message)
				}
			}
			if !slices.Equal(got, want) {
				t.Errorf("got %+v\nwant %+v", got, want)
			}
			if want := renamedFiles(t, libraryOn(t, definition, resolve.Inputs{}), map[string]string{"caravan.yaml": config}); !slices.Equal(found, want) {
				t.Errorf("got\n%+v\nand the library says\n%+v", found, want)
			}
		})
	}
	if want := slices.Sorted(maps.Keys(findings)); !slices.Equal(names, want) {
		t.Errorf("%d rejected files, and findings for %d", len(names), len(want))
	}
	t.Logf("%d rejected files", len(names))
}
