package structure

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"maps"
	"os"
	"path"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/display"
)

const goldenFile = "testdata/reject.golden.json"

var update = flag.Bool("update", false, "write "+goldenFile+" anew")

type golden struct {
	Code    string `json:"code"`
	Pointer string `json:"pointer"`
	Message string `json:"message"`
	Hint    string `json:"hint"`
	OnKey   bool   `json:"onKey"`
	// Proposals is how many edits the hint proposes, each of which was tried.
	Proposals int `json:"proposals"`
}

// TestRejectGolden holds the diagnostics of each rejected file of the corpus to
// the golden, and to the fault coverage.json records for the file.
func TestRejectGolden(t *testing.T) {
	s := definition(t)
	c := checkCorpus(corpusDir, keysFile, s)
	got := map[string][]golden{}
	proposed := 0
	for _, name := range c.in(rejectDir) {
		proposed += checkProposals(t, c.values[name])
		ds := advise(s.Diagnose(c.values[name], Given{View: display.Built()}))
		if len(ds) != 1 {
			t.Errorf("%s: %d diagnostics, want one", name, len(ds))
		}
		var list []golden
		for _, d := range ds {
			checkWhole(t, d.Finding)
			list = append(list, golden{d.Code, d.Pointer, d.Message, d.Hint, d.OnKey, len(d.proposes)})
			f := c.coverage.Files[name]
			if f.At == nil {
				continue // TestCorpus says so
			}
			at := *f.At
			if f.Keyword == "additionalProperties" {
				at = f.faultPlace()
			}
			if want := f.Keyword == "additionalProperties"; d.OnKey != want {
				t.Errorf("%s: OnKey is %t, want %t", name, d.OnKey, want)
			}
			if code := codeOf(path.Base(name), f); d.Code != code.String() || d.Exact != at {
				t.Errorf("%s: %s at %q, want %s at %q", name, d.Code, d.Exact, code, at)
			}
		}
		got[path.Base(name)] = list
	}

	if *update {
		if err := os.WriteFile(goldenFile, encoded(t, got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(goldenFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range goldenProblems(t, raw, got) {
		t.Error(p)
	}
	t.Logf("%d rejected files, whose hints make %d proposals", len(got), proposed)
}

// encoded is the text of the golden: one way to write it, with nothing left to
// a reader.
func encoded(t *testing.T, entries map[string][]golden) []byte {
	t.Helper()
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(entries); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// goldenProblems compares the text of the golden with the entries it should
// hold. A decoder says nothing of text after the value, of a member written
// twice, of a name in other letter case, or of a member left out, so the last
// comparison is that of the text itself. Only the ends of lines may differ, as
// they do in a checkout of another system.
func goldenProblems(t *testing.T, raw []byte, got map[string][]golden) []string {
	t.Helper()
	var want map[string][]golden
	var problems []string
	if err := json.NewDecoder(bytes.NewReader(raw)).Decode(&want); err != nil {
		return []string{err.Error()}
	}
	for _, name := range slices.Sorted(maps.Keys(got)) {
		if w, ok := want[name]; !ok {
			problems = append(problems, fmt.Sprintf("%s has no entry in %s", name, goldenFile))
		} else if !slices.Equal(got[name], w) {
			problems = append(problems, fmt.Sprintf("%s: got\n%+v\nwant\n%+v", name, got[name], w))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(want)) {
		if _, ok := got[name]; !ok {
			problems = append(problems, fmt.Sprintf("%s names %s, and there is no such file", goldenFile, name))
		}
	}
	if len(problems) == 0 && !bytes.Equal(bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n")), encoded(t, got)) {
		problems = append(problems, goldenFile+" reads as the right entries, and its text is not theirs")
	}
	return problems
}

// TestGoldenIsReadExactly changes the text of a golden in ways that a decoder
// passes over.
func TestGoldenIsReadExactly(t *testing.T) {
	entries := map[string][]golden{"a.json": {{Code: "c", Pointer: "/p", Message: "m", Hint: "h", Proposals: 1}}}
	sound := string(encoded(t, entries))
	for _, tc := range []struct {
		name, text string
		sound      bool
	}{
		{"as written", sound, true},
		{"with the line ends of another system", strings.ReplaceAll(sound, "\n", "\r\n"), true},
		{"a second value", sound + "{}\n", false},
		{"text after the value", sound + "x", false},
		{"a member in other letter case", strings.Replace(sound, `"hint"`, `"Hint"`, 1), false},
		{"a member twice, wrong at first", strings.Replace(sound, `"hint": "h"`, `"hint": "x", "hint": "h"`, 1), false},
		{"an entry twice, wrong at first", strings.Replace(sound, `"a.json"`, `"a.json": [], "a.json"`, 1), false},
		{"a member left out", strings.Replace(sound, `"onKey": false,`, ``, 1), false},
		{"a member no entry has", strings.Replace(sound, `"onKey"`, `"other": 1, "onKey"`, 1), false},
		{"another value", strings.Replace(sound, `"h"`, `"x"`, 1), false},
		{"another count of proposals", strings.Replace(sound, `"proposals": 1`, `"proposals": 2`, 1), false},
	} {
		if !tc.sound && tc.text == sound {
			t.Errorf("%s: the text did not change", tc.name)
		}
		if got := goldenProblems(t, []byte(tc.text), entries); (len(got) == 0) != tc.sound {
			t.Errorf("%s: got %q", tc.name, got)
		}
	}
}

// specialFiles are the rejected files whose code is not that of the structure.
var specialFiles = map[string]diag.Code{
	"http-public.json":                      diag.DefinitionLaterVersion,
	"http-domain.json":                      diag.DefinitionLaterVersion,
	"http-health.json":                      diag.DefinitionLaterVersion,
	"http-websockets.json":                  diag.DefinitionLaterVersion,
	"target-dns-zone.json":                  diag.DefinitionLaterVersion,
	"trigger-stream.json":                   diag.DefinitionReserved,
	"resource-type-stream.json":             diag.DefinitionReserved,
	"resource-composition-by-id.json":       diag.DefinitionReserved,
	"override-mode-by-id.json":              diag.DefinitionReserved,
	"override-string-by-id.json":            diag.DefinitionReserved,
	"target-default-composition-by-id.json": diag.DefinitionReserved,
	"target-entry-batch.json":               diag.DefinitionReserved,
	"target-entry-function.json":            diag.DefinitionReserved,
	"target-entry-lambda.json":              diag.DefinitionReserved,
	"resource-type-llm.json":                diag.DefinitionDeclined,
}

// codeOf returns the code a file's recorded fault calls for.
func codeOf(file string, f listed) diag.Code {
	if code, ok := specialFiles[file]; ok {
		return code
	}
	at := strings.Split(*f.At, "/")
	last := at[len(at)-1]
	switch f.Keyword {
	case "additionalProperties":
		// Where a map holds names, the key at fault is one.
		switch {
		case len(at) == 2, last == "settings", len(at) == 4 && at[1] == "targets" && last != "backend":
			return diag.DefinitionInvalidName
		}
		return diag.DefinitionUnknownKey
	case "required":
		return diag.DefinitionMissingKey
	case "type":
		return diag.DefinitionWrongType
	case "maxLength":
		return diag.DefinitionInvalidName
	case "pattern":
		names := []string{"name", "default_target", "from", "resource", "provider", "service_name"}
		parent := at[len(at)-2]
		if slices.Contains(names, last) || slices.Contains([]string{"uses", "callers", "settings"}, parent) {
			return diag.DefinitionInvalidName
		}
	}
	return diag.DefinitionInvalidValue
}

func TestAcceptedGiveNone(t *testing.T) {
	s := definition(t)
	c := checkCorpus(corpusDir, keysFile, s)
	count := map[string]int{}
	for _, dir := range []string{acceptDir, validDir} {
		for _, name := range c.in(dir) {
			count[dir]++
			if ds := advised(s.Diagnose(c.values[name], Given{View: display.Built()})); ds != nil {
				t.Errorf("%s: %q", name, lines(ds))
			}
		}
	}
	if count[acceptDir] == 0 || count[validDir] == 0 {
		t.Error("a folder is empty")
	}
	t.Logf("%d files of %s and %d of %s", count[acceptDir], acceptDir, count[validDir], validDir)
}
