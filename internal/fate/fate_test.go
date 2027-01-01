package fate

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/edit"
	"github.com/paulxiep/caravan/internal/load"
)

func read(t testing.TB, text string) load.Result {
	t.Helper()
	result, found := load.Read("caravan.yaml", []byte(text))
	if len(found) > 0 {
		t.Fatalf("the text does not read: %v\n%s", found, text)
	}
	return result
}

func fileOf(t testing.TB, text string) *file {
	t.Helper()
	r := read(t, text)
	return newFile("caravan.yaml", r.Tree, r.Places, unlimited())
}

func label(f finding) string {
	return f.row.id + " " + strings.TrimPrefix(f.diagnostic.Code, "fate.") + " " + f.diagnostic.Pointer
}

func labels(found []finding) []string {
	var out []string
	for _, f := range found {
		out = append(out, label(f))
	}
	return out
}

func TestRows(t *testing.T) {
	fired := map[string]bool{}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			file := fileOf(t, c.text)
			found := file.findings()
			if got := labels(found); !slices.Equal(got, c.want) {
				t.Errorf("found\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(c.want, "\n  "))
			}
			for i, f := range found {
				fired[f.row.id] = true
				f.diagnostic.Hint = alone(file, f.hit)
				t.Logf("%s\n    %s\n    %s", label(f), f.diagnostic.Message, f.diagnostic.Hint)
				if f.diagnostic.Hint == "" || strings.Contains(f.diagnostic.Message, "{}") || f.diagnostic.Line == 0 || f.diagnostic.File != "caravan.yaml" {
					t.Errorf("not a whole finding: %+v", f.diagnostic)
				}
				for _, says := range c.says {
					if i == 0 && !strings.Contains(f.diagnostic.Hint, says) {
						t.Errorf("the hint does not say %q:\n%s", says, f.diagnostic.Hint)
					}
				}
				if all := f.diagnostic.Message + f.diagnostic.Hint; strings.Contains(all, "marker") {
					t.Errorf("a finding prints a value: %s", all)
				}
			}
		})
	}
	for _, r := range Rows() {
		if !fired[r.ID] {
			t.Errorf("no case has the row %s", r.ID)
		}
	}
}

// choices are values of the right form for the parts that the cases leave open.
func (c oneCase) with(t *testing.T, o offer) []edit.Edit {
	t.Helper()
	edits := slices.Clone(o.edits)
	for i, e := range edits {
		if e.Choose {
			value, ok := c.choose[e.Pointer[strings.LastIndexByte(e.Pointer, '/')+1:]]
			if !ok {
				t.Fatalf("the case chooses nothing for %s", e.Pointer)
			}
			edits[i] = e.With(value)
		}
	}
	return edits
}

// TestOffers applies each offer to the tree by itself: the row that made it is silent then,
// and no row finds anything that was not there, other than what is written out here.
func TestOffers(t *testing.T) {
	// What an offer brings up, by the row of the offer. Each is a finding that the hint of
	// the offer has announced, or one that stood behind a refused value.
	brings := map[string][]string{
		// To remove a member shows what the format does without it.
		"aws-profile":   {"aws-profile-default"},
		"database-name": {"database-name-default"},
		// What a trigger repeats, and what a path is for, is known once the rest is settled.
		"unknown-key": {"http-repeated-otherwise"},
		"secret-from": {"secret-path-environment"},
		// The queue that replaces another is one that the entry did not use.
		"queue-from": {"queue-not-used"},
		// The entry uses both now, and before only the wagon used the other one.
		"wagon-uses": {"shared-type-name"},
	}
	offered := 0
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			before := fileOf(t, c.text)
			found := before.findings()
			for _, f := range found {
				for _, o := range adviceOf(before, f.hit).offers {
					offered++
					after, fault := edit.Apply(before.tree, c.with(t, o)...)
					if fault != nil {
						t.Errorf("%s: %q does not apply: %v", label(f), o.words, fault)
						continue
					}
					text, err := json.Marshal(after)
					if err != nil {
						t.Fatal(err)
					}
					left := fileOf(t, string(text)).findings()
					if same := count(left, f); same >= count(found, f) {
						t.Errorf("%s stays after %q:\n%s", label(f), o.words, text)
					}
					for _, l := range left {
						if count(found, l) == 0 && !slices.Contains(brings[f.row.id], l.row.id) {
							t.Errorf("%s: %q brings %s:\n%s", label(f), o.words, label(l), text)
						}
					}
				}
			}
		})
	}
	if offered < 100 {
		t.Errorf("only %d offers were tried", offered)
	}
}

// count counts the findings that are like one: of its row, in a place that differs at most
// in the number of an item.
func count(found []finding, like finding) int {
	n := 0
	for _, f := range found {
		if f.row == like.row && f.entry == like.entry && slices.Equal(numberless(f), numberless(like)) {
			n++
		}
	}
	return n
}

// numberless is the place of a finding without the numbers of items.
func numberless(f finding) []string { return withoutIndexes(append(slices.Clone(f.names), f.key)) }

func withoutIndexes(names []string) []string {
	return slices.DeleteFunc(slices.Clone(names), func(n string) bool { _, ok := indexOf(n); return ok })
}

// TestRowsView holds what a reference made from the rows needs.
func TestRowsView(t *testing.T) {
	rows := Rows()
	seen := map[string]bool{}
	for _, r := range rows {
		if r.ID == "" || seen[r.ID] || r.Code == (diag.Code{}) || r.Message == "" || r.Rule == "" || (r.Place == "") != (r.ID == "unknown-key") {
			t.Errorf("not a whole row, or a second one: %+v", r)
		}
		seen[r.ID] = true
	}
	rows[0].ID = "changed"
	if Rows()[0].ID == "changed" {
		t.Error("the view is not a copy")
	}
}

func TestCheck(t *testing.T) {
	r := read(t, "entries:\n  api:\n    path: a\n    dockerfile: D\nresources:\n  db: &x\n    type: db.sql\n  two: *x\n")
	got := Check("f.yaml", r.Tree, r.Places)
	var lines []string
	for _, d := range got {
		lines = append(lines, fmt.Sprintf("%s:%d:%d %s %s", d.File, d.Line, d.Column, d.Code, d.Pointer))
	}
	want := []string{
		"f.yaml:4:5 fate.moved /entries/api/dockerfile",
		"f.yaml:6:3 fate.default-changed /resources/db",
		"f.yaml:6:7 fate.default-changed /resources/two",
	}
	slices.Sort(lines)
	if !slices.Equal(lines, want) {
		t.Errorf("found %q", lines)
	}
}

// TestEveryRowRuns: a row at a level that nothing visits would never fire.
func TestEveryRowRuns(t *testing.T) {
	for _, r := range table {
		stands, _ := split(r.at)
		if !slices.ContainsFunc(levels, func(l level) bool { return l.at == stands }) {
			t.Errorf("the row %s is at %s, which no level has", r.id, r.at)
		}
	}
}

func applied(t *testing.T, tree any, edits []edit.Edit) any {
	t.Helper()
	after, fault := edit.Apply(tree, edits...)
	if fault != nil {
		t.Fatal(fault)
	}
	return after
}

// TestRealFiles has the two definitions that the old format was used with.
func TestRealFiles(t *testing.T) {
	first := []string{
		"entry-dockerfile moved /entries/processing/dockerfile",
		"wagon-path dropped /seams/LLMExtraction/path",
		"wagon-dockerfile dropped /seams/LLMExtraction/dockerfile",
		"wagon-uses dropped /seams/LLMExtraction/uses",
		"wagon-impl dropped /seams/LLMExtraction/impl",
		"wagon-env-file dropped /seams/LLMExtraction/env_file",
		"database-name-default default-changed /resources/invoice_db",
		"secret-path-environment renamed /secrets/gemini_key/path",
		"override-kind renamed /targets/dev-rabbitmq-flip/composition/invoice_queue/kind",
	}
	for name, want := range map[string]int{"invoice-parse-bootstrap": 9, "invoice-parse-two-seams": 12} {
		data, err := os.ReadFile("../compiler/testdata/" + name + ".yaml")
		if err != nil {
			t.Fatal(err)
		}
		for _, text := range []string{string(data), strings.ReplaceAll(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n", "\r\n")} {
			got := labels(fileOf(t, text).findings())
			if len(got) != want {
				t.Errorf("%s: %d findings\n%s", name, len(got), strings.Join(got, "\n"))
			}
			if name == "invoice-parse-bootstrap" {
				slices.Sort(got)
				slices.Sort(first)
				if !slices.Equal(got, first) {
					t.Errorf("%s:\n%s", name, strings.Join(got, "\n"))
				}
			}
		}
	}
}

// TestKeyWrittenFirst: a trigger with two keys names the one that is written first, in each
// form of text and in both orders, and names none where a merge brought one of them.
func TestKeyWrittenFirst(t *testing.T) {
	values := map[string]string{"http": `{"port": 80}`, "queue": `{"from": "jobs"}`}
	const before = "resources: {jobs: {type: queue}}\nentries:\n  api:\n    uses: [jobs]\n    triggers:\n      - "
	for _, order := range [][2]string{{"http", "queue"}, {"queue", "http"}} {
		one, two := order[0], order[1]
		for form, c := range map[string]struct {
			text  string
			names bool
		}{
			"block":  {before + one + ": " + values[one] + "\n        " + two + ": " + values[two] + "\n", true},
			"flow":   {before + "{" + one + ": " + values[one] + ", " + two + ": " + values[two] + "}\n", true},
			"JSON":   {`{"resources": {"jobs": {"type": "queue"}}, "entries": {"api": {"uses": ["jobs"], "triggers": [{"` + one + `": ` + values[one] + `, "` + two + `": ` + values[two] + `}]}}}`, true},
			"merged": {before + "{<<: {" + one + ": " + values[one] + "}, " + two + ": " + values[two] + "}\n", false},
		} {
			file := fileOf(t, c.text)
			found := file.findings()
			if got := labels(found); !slices.Equal(got, []string{"trigger-keys changed /entries/api/triggers/0"}) {
				t.Errorf("%s, %s first: %q", form, one, got)
				continue
			}
			hint := alone(file, found[0].hit)
			if c.names != strings.Contains(hint, `written first, "`+one+`"`) || !c.names && (strings.Contains(hint, `"http"`) || strings.Contains(hint, `"queue"`)) {
				t.Errorf("%s, %s first: %s", form, one, hint)
			}
		}
	}
}
