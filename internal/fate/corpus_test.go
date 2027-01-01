package fate

import (
	"cmp"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/load"
)

// corpusRoot has files of the old format, each with a list of what the rows find in it.
// The lists are written from what the format is said to be, and not from what Check
// returns.
var corpusRoot = filepath.Join("..", "..", "testdata", "fate")

// fewestFiles is a floor for the corpus, so that a walk that finds nothing does not pass.
const fewestFiles = 216

// expected is one finding of a list.
type expected struct{ pointer, code string }

func (e expected) String() string { return e.code + "\t" + e.pointer }

func orderExpected(a, b expected) int {
	return cmp.Or(cmp.Compare(a.pointer, b.pointer), cmp.Compare(a.code, b.code))
}

// readList reads a list, and returns what is wrong with its form.
func readList(text string) (list []expected, faults []string) {
	if strings.Contains(text, "\r") {
		faults = append(faults, "it has a carriage return")
	}
	if !strings.HasSuffix(text, "\n") {
		faults = append(faults, "it does not end in a line feed")
	}
	for line := range strings.Lines(text) {
		line = strings.TrimRight(line, "\r\n")
		if strings.HasPrefix(line, "#") {
			continue
		}
		code, pointer, ok := strings.Cut(line, "\t")
		if !ok || pointer != "" && pointer[0] != '/' {
			faults = append(faults, "not a code, a tab and a pointer: "+line)
			continue
		}
		if known, there := diag.Lookup(code); !there || known.Area() != "fate" {
			faults = append(faults, "not a code of a row: "+code)
		}
		list = append(list, expected{pointer, code})
	}
	if !slices.IsSortedFunc(list, orderExpected) {
		faults = append(faults, "it is not sorted by pointer and then by code")
	}
	return list, faults
}

// foundIn returns what the rows find in a file that has to read and to state no version.
func foundIn(t *testing.T, name string, data []byte) []expected {
	t.Helper()
	r, refused := load.Read(name, data)
	if len(refused) > 0 {
		t.Fatalf("it does not read: %v", refused)
	}
	if _, stated := mapOf(r.Tree)["caravan"]; stated {
		t.Fatal("it states a version")
	}
	var out []expected
	for _, d := range Check(name, r.Tree, r.Places) {
		out = append(out, expected{d.Pointer, d.Code})
	}
	slices.SortFunc(out, orderExpected)
	return out
}

func holds(t *testing.T, input, list string) {
	t.Helper()
	data, err := os.ReadFile(input)
	if err != nil {
		t.Fatal(err)
	}
	text, err := os.ReadFile(list)
	if err != nil {
		t.Fatal(err)
	}
	want, faults := readList(string(text))
	for _, fault := range faults {
		t.Error("the list: " + fault)
	}
	if got := foundIn(t, filepath.Base(input), data); !slices.Equal(got, want) {
		t.Errorf("the rows find\n%s\nand the list has\n%s", lines(got), lines(want))
	}
}

func lines(list []expected) string {
	var b strings.Builder
	for _, e := range list {
		b.WriteString("  " + e.String() + "\n")
	}
	return b.String()
}

// TestCorpus holds the rows to the list beside each file. A line that is there twice is
// two findings.
func TestCorpus(t *testing.T) {
	inputs, lists := map[string]bool{}, map[string]bool{}
	err := filepath.WalkDir(corpusRoot, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		switch name, extension := strings.TrimSuffix(path, filepath.Ext(path)), filepath.Ext(path); extension {
		case ".yaml":
			inputs[name] = true
		case ".expect":
			lists[name] = true
		default:
			if entry.Name() != "README.md" {
				t.Errorf("%s is neither an input nor a list", path)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(inputs) < fewestFiles {
		t.Errorf("%d inputs, and at least %d are expected", len(inputs), fewestFiles)
	}
	for _, name := range sortedKeys(lists) {
		if !inputs[name] {
			t.Errorf("%s.expect is the list of no input", name)
		}
	}
	for _, name := range sortedKeys(inputs) {
		if !lists[name] {
			t.Errorf("%s.yaml has no list", name)
			delete(inputs, name)
		}
	}
	for _, name := range someOf(sortedKeys(inputs)) {
		short, _ := filepath.Rel(corpusRoot, name)
		t.Run(filepath.ToSlash(short), func(t *testing.T) { holds(t, name+".yaml", name+".expect") })
	}
}

// TestCorpusOfRealFiles has the two definitions that the old format was used with, in
// both line ends.
func TestCorpusOfRealFiles(t *testing.T) {
	root := filepath.Join("..", "resolve", "testdata", "unversioned")
	for _, name := range []string{"invoice-parse-bootstrap", "invoice-parse-two-seams"} {
		for _, ends := range []struct {
			folder string
			crlf   bool
		}{{"", false}, {"crlf", true}} {
			t.Run(filepath.ToSlash(filepath.Join(name, ends.folder)), func(t *testing.T) {
				input := filepath.Join(root, ends.folder, name+".yaml")
				data, err := os.ReadFile(input)
				if err != nil {
					t.Fatal(err)
				}
				all, pairs := strings.Count(string(data), "\n"), strings.Count(string(data), "\r\n")
				if all == 0 || ends.crlf && pairs != all || !ends.crlf && strings.Contains(string(data), "\r") {
					t.Errorf("%d lines end in LF and %d of them in CRLF", all, pairs)
				}
				holds(t, input, filepath.Join(root, name+".expect"))
			})
		}
	}
}

func TestListsAreChecked(t *testing.T) {
	for _, c := range []struct{ text, fault string }{
		{"fate.moved\t/a\nfate.dropped\t/b\n", ""},
		{"# words\nfate.dropped\t/a\nfate.dropped\t/a\nfate.moved\t/a\n", ""},
		{"fate.unknown-key\t\n", ""},
		{"fate.moved\t/b\nfate.dropped\t/a\n", "not sorted"},
		{"fate.moved\t/a\nfate.dropped\t/a\n", "not sorted"},
		{"fate.nothing\t/a\n", "not a code"},
		{"definition.unknown-key\t/a\n", "not a code"},
		{"fate.moved /a\n", "a tab"},
		{"\n", "a tab"},
		{"fate.moved\ta\n", "a pointer"},
		{"fate.moved\t/a", "line feed"},
		{"fate.moved\t/a\r\n", "carriage return"},
	} {
		_, faults := readList(c.text)
		if c.fault == "" && len(faults) > 0 || c.fault != "" && (len(faults) != 1 || !strings.Contains(faults[0], c.fault)) {
			t.Errorf("%q: %q, want one with %q", c.text, faults, c.fault)
		}
	}
}
