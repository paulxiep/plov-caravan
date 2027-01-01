package resolve

import (
	"flag"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/bound"
	"github.com/paulxiep/caravan/internal/diag"
)

// recording notes the paths of a tree that are opened.
type recording struct {
	tree  fs.FS
	reads []string
}

func (r *recording) Open(name string) (fs.File, error) {
	r.reads = append(r.reads, name)
	return r.tree.Open(name)
}

// looking is a recording of a tree that has Lstat.
type looking struct {
	*recording
	links fs.ReadLinkFS
}

func (l looking) Lstat(name string) (fs.FileInfo, error) {
	l.reads = append(l.reads, name)
	return l.links.Lstat(name)
}

func (l looking) ReadLink(name string) (string, error) {
	l.reads = append(l.reads, name)
	return l.links.ReadLink(name)
}

// inputsOf returns what a case of the corpus is checked with.
func inputsOf(c expectedCase, source fs.FS) Inputs {
	in := Inputs{Source: source}
	if c.Compose != nil {
		in.Compose = &ComposeFile{Name: c.ComposeName, Data: c.Compose}
	}
	return in
}

// Every fixture has the findings that are written down for it, whichever shape its
// source tree has, and nothing else of that tree is asked for than what may be.
func TestCorpus(t *testing.T) {
	cases, ran := judged(t), 0
	for _, c := range cases {
		t.Run(c.Fixture+" with "+c.ComposeName+" and "+c.SourceName, func(t *testing.T) {
			ran++
			if c.Source == nil {
				corpusCase(t, c, nil)
				return
			}
			alone := &recording{tree: c.Source}
			corpusCase(t, c, alone)
			permitted(t, c, alone)
			links, ok := c.Source.(fs.ReadLinkFS)
			if !ok {
				t.Fatal("the tree has no Lstat, so only one of the two shapes is tested")
			}
			both := looking{&recording{tree: c.Source}, links}
			corpusCase(t, c, both)
			permitted(t, c, both.recording)
		})
	}
	// Each context is judged without a source tree, and one that has a tree with it as well.
	written, err := filesBelow(corpusExpectations.expectations)
	if err != nil {
		t.Fatal(err)
	}
	want := 0
	for _, name := range written {
		if !strings.HasSuffix(name, ".json") {
			continue
		}
		text, err := os.ReadFile(filepath.Join(corpusExpectations.expectations, filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		want += strings.Count(string(text), `"compose": `) + strings.Count(string(text), `"source": "`)
	}
	if len(cases) != want || want < 300 {
		t.Errorf("%d cases were built, and the files hold %d", len(cases), want)
	}
	// Only a slash in -run or -skip can select a subset of this test's subtests.
	filtered := strings.Contains(flag.Lookup("test.run").Value.String(), "/") ||
		strings.Contains(flag.Lookup("test.skip").Value.String(), "/")
	if !filtered && ran != len(cases) {
		t.Errorf("%d of %d cases were judged", ran, len(cases))
	}
	t.Logf("%d of %d cases judged", ran, len(cases))
}

func corpusCase(t *testing.T, c expectedCase, source fs.FS) {
	t.Helper()
	r := Check(loaded(t, string(c.Definition)), inputsOf(c, source), EveryTarget())
	if len(r.Findings) <= bound.Most && len(r.Findings) != len(r.Diagnostics) {
		t.Errorf("%d findings and %d diagnostics", len(r.Findings), len(r.Diagnostics))
	}
	var rules, refusals []expectedFinding
	for _, one := range reported(t, r) {
		if strings.HasPrefix(one.Code, refusalArea) {
			refusals = append(refusals, one)
		} else {
			rules = append(rules, one)
		}
	}
	compareFindings(t, c.Findings, rules)
	compareFindings(t, c.Refusals, refusals)
	if !slices.Equal(c.Findings, rules) || !slices.Equal(c.Refusals, refusals) {
		t.Log(r.Diagnostics.Text())
	}
}

func permitted(t *testing.T, c expectedCase, source *recording) {
	t.Helper()
	for _, path := range source.reads {
		if !slices.Contains(c.Reads, path) {
			t.Errorf("read %q, and may read %q", path, c.Reads)
		}
	}
}

// reported writes the diagnostics of a call as the expectations do. The target of
// each is that of the finding it came from, and the notice of a cut has none.
func reported(t *testing.T, r Result) []expectedFinding {
	t.Helper()
	left := slices.Clone(r.Findings)
	var out []expectedFinding
	for _, d := range r.Diagnostics {
		one := expectedFinding{Code: d.Code, Pointer: d.Pointer, Severity: d.Severity.String()}
		i := slices.IndexFunc(left, func(f Finding) bool { return f.Diagnostic == d })
		switch {
		case i >= 0:
			one.Target = left[i].Target
			left = slices.Delete(left, i, i+1)
		case d.Code != diag.DefinitionFindingsCut.String():
			t.Errorf("a diagnostic of no finding: %s", d.Text())
		}
		out = append(out, one)
	}
	return out
}
