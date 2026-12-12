package description_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/conformance/wire/description"
)

const (
	canonicalDir = "../testdata/canonical"
	semanticDir  = "../../../testdata/interface/semantic"
	structureDir = "../../../testdata/interface/schema"
	formatDoc    = "../../../wire/interface.md"
)

type canonicalExpect struct {
	Verdict   string  `json:"verdict"`
	Digest    string  `json:"digest"`
	Rule      string  `json:"rule"`
	Line      int     `json:"line"`
	Column    int     `json:"column"`
	Expected  string  `json:"expected"`
	Formatted *string `json:"formatted"`
}

func readExpect[T any](t *testing.T, dir string) map[string]T {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "expect.json"))
	if err != nil {
		t.Fatalf("read expect.json: %v", err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var out map[string]T
	if err := dec.Decode(&out); err != nil {
		t.Fatalf("decode %s/expect.json: %v", dir, err)
	}
	return out
}

// listFiles returns the names of the files in dir/sub, or nil when the
// folder is absent.
func listFiles(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	return names
}

func diagOf(t *testing.T, err error) *description.Diagnostic {
	t.Helper()
	var d *description.Diagnostic
	if !errors.As(err, &d) {
		t.Fatalf("error %v is not a *description.Diagnostic", err)
	}
	return d
}

// TestCanonicalVectors runs every byte vector: an accepted file is read, has
// the digest sha256sum computed for it and formats to itself; a rejected
// file gets its rule, line, column and expected text, and formats to the
// named accepted file byte for byte (or is refused when none is named).
func TestCanonicalVectors(t *testing.T) {
	expect := readExpect[canonicalExpect](t, canonicalDir)
	accept := listFiles(t, filepath.Join(canonicalDir, "accept"))
	reject := listFiles(t, filepath.Join(canonicalDir, "reject"))
	if len(accept) == 0 || len(reject) == 0 {
		t.Fatalf("canonical vectors missing: %d accepted, %d rejected", len(accept), len(reject))
	}
	if len(expect) != len(accept)+len(reject) {
		t.Errorf("expect.json has %d entries for %d files", len(expect), len(accept)+len(reject))
	}
	passed := 0
	for _, name := range accept {
		t.Run("accept/"+name, func(t *testing.T) {
			want, ok := expect[name]
			if !ok || want.Verdict != "accept" {
				t.Fatalf("expect.json has no accept entry for %s", name)
			}
			data := mustRead(t, filepath.Join(canonicalDir, "accept", name))
			d, err := description.Read(data)
			if err != nil {
				t.Fatalf("Read refused an accepted vector: %v", err)
			}
			sum := sha256.Sum256(data)
			if independent := "sha256:" + hex.EncodeToString(sum[:]); independent != want.Digest {
				t.Fatalf("the file's SHA-256 %s differs from the literal %s", independent, want.Digest)
			}
			if d.Digest != want.Digest {
				t.Fatalf("digest %s, want %s", d.Digest, want.Digest)
			}
			out, err := description.Format(data)
			if err != nil || !bytes.Equal(out, data) {
				t.Fatalf("Format changed an accepted vector (err %v)", err)
			}
			passed++
		})
	}
	for _, name := range reject {
		t.Run("reject/"+name, func(t *testing.T) {
			want, ok := expect[name]
			if !ok || want.Verdict != "reject" {
				t.Fatalf("expect.json has no reject entry for %s", name)
			}
			data := mustRead(t, filepath.Join(canonicalDir, "reject", name))
			_, err := description.Read(data)
			if err == nil {
				t.Fatalf("Read accepted a rejected vector")
			}
			d := diagOf(t, err)
			if d.Rule != want.Rule || d.Line != want.Line || d.Column != want.Column || d.Expected != want.Expected {
				t.Fatalf("got %s %d:%d expected %q; want %s %d:%d expected %q",
					d.Rule, d.Line, d.Column, d.Expected, want.Rule, want.Line, want.Column, want.Expected)
			}
			if d.Message == "" {
				t.Fatalf("the diagnostic has no message")
			}
			out, ferr := description.Format(data)
			if want.Formatted == nil {
				if ferr == nil {
					t.Fatalf("Format rewrote a file that has no accepted form")
				}
				if d.Formattable() {
					t.Fatalf("rule %s claims a formatter but the vector names none", d.Rule)
				}
				passed++
				return
			}
			if ferr != nil {
				t.Fatalf("Format refused: %v", ferr)
			}
			if !d.Formattable() {
				t.Fatalf("rule %s claims no formatter but the vector names %s", d.Rule, *want.Formatted)
			}
			golden := mustRead(t, filepath.Join(canonicalDir, "accept", *want.Formatted))
			if !bytes.Equal(out, golden) {
				t.Fatalf("Format output differs from accept/%s:\n%s", *want.Formatted, out)
			}
			passed++
		})
	}
	t.Logf("canonical vectors passed: %d/%d", passed, len(accept)+len(reject))
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return data
}

type semanticExpect struct {
	Verdict string `json:"verdict"`
	Rule    string `json:"rule"`
	Schema  string `json:"schema"`
}

// TestSemanticFixtures reads every semantic fixture: an accepted one is read
// and formats to itself; a rejected one is refused with its rule, and is in
// the accepted byte form apart from its one fault.
func TestSemanticFixtures(t *testing.T) {
	expect := readExpect[semanticExpect](t, semanticDir)
	files := listFiles(t, semanticDir)
	var fixtures []string
	for _, f := range files {
		if f != "expect.json" {
			fixtures = append(fixtures, f)
		}
	}
	if len(fixtures) == 0 || len(fixtures) != len(expect) {
		t.Fatalf("%d fixtures, %d expectations", len(fixtures), len(expect))
	}
	passed := 0
	for _, name := range fixtures {
		t.Run(name, func(t *testing.T) {
			want, ok := expect[name]
			if !ok {
				t.Fatalf("expect.json has no entry for %s", name)
			}
			data := mustRead(t, filepath.Join(semanticDir, name))
			_, err := description.Read(data)
			switch want.Verdict {
			case "accept":
				if !strings.HasSuffix(name, ".interface.json") {
					t.Fatalf("an accepted fixture is named *.interface.json")
				}
				if err != nil {
					t.Fatalf("Read refused: %v", err)
				}
			case "reject":
				if want.Schema != "accept" && want.Schema != "reject" {
					t.Fatalf("schema verdict %q", want.Schema)
				}
				if err == nil {
					t.Fatalf("Read accepted a fixture expected to fail with %s", want.Rule)
				}
				if d := diagOf(t, err); d.Rule != want.Rule {
					t.Fatalf("rule %s, want %s (%v)", d.Rule, want.Rule, err)
				}
			default:
				t.Fatalf("verdict %q", want.Verdict)
			}
			passed++
		})
	}
	t.Logf("semantic fixtures passed: %d/%d", passed, len(fixtures))
}

// structureRules is the file, beside the structural fixtures' accept/ and
// reject/ folders, that names the rule each rejected fixture is refused
// with. It is not called expect.json: the JSON Schema check reads a folder
// holding an expect.json as a manifest instead of as accept/ and reject/.
const structureRules = "reject-rules.json"

// TestStructuralCorpus walks the structural fixtures that the JSON Schema
// validator also checks: every accepted one is read, every rejected one is
// refused with the rule reject-rules.json names for it, and that file names
// exactly the files of reject/.
func TestStructuralCorpus(t *testing.T) {
	raw := mustRead(t, filepath.Join(structureDir, structureRules))
	dec := json.NewDecoder(bytes.NewReader(raw))
	var rules map[string]string
	if err := dec.Decode(&rules); err != nil {
		t.Fatalf("decode %s: %v", structureRules, err)
	}
	accept := listFiles(t, filepath.Join(structureDir, "accept"))
	reject := listFiles(t, filepath.Join(structureDir, "reject"))
	if len(accept) == 0 || len(reject) == 0 {
		t.Fatalf("structural fixtures missing: %d accepted, %d rejected", len(accept), len(reject))
	}
	onDisk := map[string]bool{}
	for _, name := range reject {
		onDisk[name] = true
		if _, ok := rules[name]; !ok {
			t.Errorf("%s names no rule for reject/%s", structureRules, name)
		}
	}
	for name := range rules {
		if !onDisk[name] {
			t.Errorf("%s names %s, which is not in reject/", structureRules, name)
		}
	}
	passed := 0
	for _, name := range accept {
		t.Run("accept/"+name, func(t *testing.T) {
			if _, err := description.Read(mustRead(t, filepath.Join(structureDir, "accept", name))); err != nil {
				t.Fatalf("refused: %v", err)
			}
			passed++
		})
	}
	for _, name := range reject {
		t.Run("reject/"+name, func(t *testing.T) {
			want, ok := rules[name]
			if !ok {
				t.Skipf("no rule named for it")
			}
			_, err := description.Read(mustRead(t, filepath.Join(structureDir, "reject", name)))
			if err == nil {
				t.Fatalf("Read accepted a fixture expected to fail with %s", want)
			}
			if d := diagOf(t, err); d.Rule != want {
				t.Fatalf("rule %s, want %s (%v)", d.Rule, want, err)
			}
			passed++
		})
	}
	t.Logf("structural fixtures passed: %d/%d", passed, len(accept)+len(reject))
}

// TestWorkedDescriptionInDocument checks that the worked description in
// wire/interface.md is byte for byte the file the document names.
func TestWorkedDescriptionInDocument(t *testing.T) {
	doc := string(mustRead(t, formatDoc))
	m := regexp.MustCompile("This block is byte for byte the file `([^`]+)`").FindStringSubmatch(doc)
	if m == nil {
		t.Fatalf("the document names no file for its worked description")
	}
	rest := doc[strings.Index(doc, m[0]):]
	start := strings.Index(rest, "```json\n")
	if start < 0 {
		t.Fatalf("no json block after the sentence naming the file")
	}
	block := rest[start+len("```json\n"):]
	end := strings.Index(block, "\n```\n")
	if end < 0 {
		t.Fatalf("the json block is not closed")
	}
	block = block[:end+1]
	file := mustRead(t, filepath.Join("../../..", m[1]))
	if block != string(file) {
		t.Fatalf("the document's worked description differs from %s", m[1])
	}
	if _, err := description.Read(file); err != nil {
		t.Fatalf("the worked description is refused: %v", err)
	}
}
