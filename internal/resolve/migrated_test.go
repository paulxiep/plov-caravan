package resolve

import (
	"bytes"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/load"
)

const (
	unversionedDir = "testdata/unversioned"
	migratedDir    = "testdata/migrated"
)

// migrations are two real definitions from before the format had a version. Each stands
// in unversionedDir, once more with CR LF in crlf/ there, and as 0.1 has it in migratedDir.
// Beside the first is what the rows of the old format's keys find in it.
var migrations = []struct {
	file string
	// changed are the parts that differ in 0.1, each with the finding that asks for the
	// change, or with why it was made if none does.
	changed map[string]string
}{
	{"invoice-parse-bootstrap", map[string]string{
		"added /caravan":                                                     "the missing version",
		"removed /entries/processing/dockerfile":                             "/entries/processing/dockerfile",
		"removed /entries/processing/uses/3":                                 "no finding: a target cannot deliver the secret",
		"added /resources/invoice_db/database":                               "/resources/invoice_db",
		"removed /seams/LLMExtraction/dockerfile":                            "/seams/LLMExtraction/dockerfile",
		"removed /seams/LLMExtraction/env_file":                              "/seams/LLMExtraction/env_file",
		"removed /seams/LLMExtraction/impl":                                  "/seams/LLMExtraction/impl",
		"removed /seams/LLMExtraction/path":                                  "/seams/LLMExtraction/path",
		"added /seams/LLMExtraction/provider":                                "/seams/LLMExtraction/path",
		"removed /seams/LLMExtraction/uses":                                  "/seams/LLMExtraction/uses",
		"removed /secrets/gemini_key/path":                                   "/secrets/gemini_key/path",
		"added /secrets/gemini_key/name":                                     "/secrets/gemini_key/path",
		"removed /targets/dev-rabbitmq-flip/composition/invoice_queue/kind":  "/targets/dev-rabbitmq-flip/composition/invoice_queue/kind",
		"added /targets/dev-rabbitmq-flip/composition/invoice_queue/variant": "/targets/dev-rabbitmq-flip/composition/invoice_queue/kind",
	}},
	{"invoice-parse-two-seams", map[string]string{
		"added /caravan":                          "the missing version",
		"removed /entries/processing/dockerfile":  "/entries/processing/dockerfile",
		"removed /entries/processing/uses/3":      "no finding: a target cannot deliver the secret",
		"added /resources/invoice_db/database":    "/resources/invoice_db",
		"removed /seams/LLMExtraction/dockerfile": "/seams/LLMExtraction/dockerfile",
		"removed /seams/LLMExtraction/env_file":   "/seams/LLMExtraction/env_file",
		"removed /seams/LLMExtraction/impl":       "/seams/LLMExtraction/impl",
		"removed /seams/LLMExtraction/path":       "/seams/LLMExtraction/path",
		"added /seams/LLMExtraction/provider":     "/seams/LLMExtraction/path",
		"removed /seams/LLMExtraction/uses":       "/seams/LLMExtraction/uses",
		"removed /seams/OCRText/dockerfile":       "/seams/OCRText/dockerfile",
		"removed /seams/OCRText/impl":             "/seams/OCRText/impl",
		"removed /seams/OCRText/path":             "/seams/OCRText/path",
		"added /seams/OCRText/provider":           "/seams/OCRText/path",
		"removed /seams/OCRText/uses":             "/seams/OCRText/uses",
		"removed /secrets/gemini_key/path":        "/secrets/gemini_key/path",
		"added /secrets/gemini_key/name":          "/secrets/gemini_key/path",
	}},
}

func fileOf(t *testing.T, path ...string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(path...))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// readUnversioned reads a definition that must read and state no version.
func readUnversioned(t *testing.T, data []byte) load.Result {
	t.Helper()
	r, found := load.Read("caravan.yaml", data)
	if len(found) > 0 || r.Tree == nil || r.Version != load.VersionAbsent {
		t.Fatalf("version class %v, and the findings are\n%s", r.Version, found.Text())
	}
	return r
}

// The two copies of an old definition differ in the ends of their lines alone, and both
// read as one tree that states no version.
func TestUnversionedInBothLineEnds(t *testing.T) {
	for _, m := range migrations {
		t.Run(m.file, func(t *testing.T) {
			lf, crlf := fileOf(t, unversionedDir, m.file+".yaml"), fileOf(t, unversionedDir, "crlf", m.file+".yaml")
			if bytes.Contains(lf, []byte("\r")) {
				t.Fatal("the first copy has a CR: a checkout has changed it")
			}
			if !bytes.Equal(crlf, bytes.ReplaceAll(lf, []byte("\n"), []byte("\r\n"))) {
				t.Fatal("the second copy is not the first with CR LF at the end of each line")
			}
			if one, other := readUnversioned(t, lf), readUnversioned(t, crlf); !reflect.DeepEqual(one.Tree, other.Tree) {
				t.Error("the two copies read as different trees")
			}
		})
	}
}

// expectedPointers reads the list of what the rows find in an old definition, and fails
// unless it is in order and each line has a code of the area and a part that is there.
func expectedPointers(t *testing.T, name string, r load.Result) []string {
	t.Helper()
	var lines [][2]string
	var pointers []string
	for line := range strings.Lines(string(fileOf(t, unversionedDir, name+".expect"))) {
		line = strings.TrimSuffix(line, "\n")
		if strings.HasPrefix(line, "#") {
			continue
		}
		code, pointer, ok := strings.Cut(line, "\t")
		if _, known := diag.Lookup(code); !ok || !known || !strings.HasPrefix(code, "fate.") {
			t.Errorf("not a finding of a row: %q", line)
		}
		if _, there := r.Places.At(pointer); !there {
			t.Errorf("the definition has no part %s", pointer)
		}
		lines, pointers = append(lines, [2]string{pointer, code}), append(pointers, pointer)
	}
	if !slices.IsSortedFunc(lines, func(a, b [2]string) int { return slices.Compare(a[:], b[:]) }) {
		t.Error("the list is not in order")
	}
	return pointers
}

// differences writes where two trees differ, as "added", "removed" or "changed" and a
// pointer. No key of these files needs an escape in it.
func differences(at string, one, other any) []string {
	a, isMap := one.(map[string]any)
	b, bothMaps := other.(map[string]any)
	if as, ok := one.([]any); ok {
		if bs, ok := other.([]any); ok {
			a, b, isMap, bothMaps = byIndex(as), byIndex(bs), true, true
		}
	}
	if !isMap || !bothMaps {
		if reflect.DeepEqual(one, other) {
			return nil
		}
		return []string{"changed " + at}
	}
	var out []string
	for key, value := range a {
		if now, ok := b[key]; ok {
			out = append(out, differences(at+"/"+key, value, now)...)
		} else {
			out = append(out, "removed "+at+"/"+key)
		}
	}
	for key := range b {
		if _, ok := a[key]; !ok {
			out = append(out, "added "+at+"/"+key)
		}
	}
	return out
}

func byIndex(items []any) map[string]any {
	out := map[string]any{}
	for i, item := range items {
		out[strconv.Itoa(i)] = item
	}
	return out
}

// The 0.1 form of each old definition loads with no finding. It differs from the old one
// where a finding asks for it and in what is listed besides, and every finding has led
// to a change.
func TestMigratedDefinitions(t *testing.T) {
	for _, m := range migrations {
		t.Run(m.file, func(t *testing.T) {
			old := readUnversioned(t, fileOf(t, unversionedDir, m.file+".yaml"))
			now, found := load.Definition("caravan.yaml", fileOf(t, migratedDir, m.file+".yaml"))
			if len(found) > 0 || now.Definition == nil {
				t.Fatalf("the 0.1 form does not load clean:\n%s", found.Text())
			}
			same(t, differences("", old.Tree, now.Tree), slices.Collect(maps.Keys(m.changed)))

			pointers := expectedPointers(t, m.file, old)
			led := map[string]bool{}
			for what, why := range m.changed {
				led[why] = true
				if strings.HasPrefix(why, "/") && !slices.Contains(pointers, why) {
					t.Errorf("%s: no finding is expected at %s", what, why)
				}
			}
			for _, pointer := range pointers {
				if !led[pointer] {
					t.Errorf("the finding at %s has led to no change", pointer)
				}
			}
		})
	}
}

// What the rules find in the 0.1 forms, with the compose file and the source tree beside
// them.
func TestRulesOnMigratedDefinitions(t *testing.T) {
	for _, m := range migrations {
		t.Run(m.file, func(t *testing.T) {
			d := loaded(t, string(fileOf(t, migratedDir, m.file+".yaml")))
			r := Check(d, Inputs{
				Compose: &ComposeFile{Name: "compose.yaml", Data: fileOf(t, migratedDir, "compose.yaml")},
				Source:  os.DirFS(migratedDir),
			}, EveryTarget())
			// The provider of both is written in Python.
			same(t, told(r.Findings), map[string][]string{
				"invoice-parse-bootstrap": {
					"target.python-provider-apart /targets/dev-bootstrap/seams/LLMExtraction@dev-bootstrap",
					"target.python-provider-apart /targets/dev-rabbitmq-flip/seams/LLMExtraction@dev-rabbitmq-flip",
				},
				"invoice-parse-two-seams": {
					"target.python-provider-apart /targets/dev-bootstrap-twoseams/seams/LLMExtraction@dev-bootstrap-twoseams",
					"target.python-provider-apart /targets/dev-bootstrap-twoseams/seams/OCRText@dev-bootstrap-twoseams",
					"target.python-provider-apart /targets/dev-split-llm/seams/LLMExtraction@dev-split-llm",
				},
			}[m.file])
			if len(r.Diagnostics) > 0 {
				t.Log(r.Diagnostics.Text())
			}
			e, _ := r.Facts.Entry("processing")
			if language, _ := e.Language.Get(); language != "python" {
				t.Errorf("the language of the entry is %q", language)
			}
		})
	}
}
