package resolve

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/load"
)

// inputCase is a definition that is checked with a compose file and a source tree.
type inputCase struct {
	name, text string
	compose    string   // "" for none
	files      []string // of the source tree, nil for no tree
	want       []string
	source     fs.FS // in place of files
}

func (c inputCase) inputs() Inputs {
	var in Inputs
	if c.compose != "" {
		in.Compose = &ComposeFile{Name: "compose.yaml", Data: []byte(c.compose)}
	}
	if c.files != nil {
		tree := fstest.MapFS{}
		for _, name := range c.files {
			tree[name] = &fstest.MapFile{}
		}
		in.Source = tree
	}
	if c.source != nil {
		in.Source = c.source
	}
	return in
}

// allCases are the cases of every rule: those that read the definition alone, with
// a compose file that has what they need, and those that read the project.
func allCases(t *testing.T) []inputCase {
	t.Helper()
	var out []inputCase
	for _, c := range ruleCases {
		text := head + c.bad
		out = append(out, inputCase{name: c.name, text: text, compose: string(composeFor(loaded(t, text)).Data), want: c.want})
	}
	return slices.Concat(out, composeCases(), languageCases)
}

func TestInputCases(t *testing.T) {
	for _, c := range slices.Concat(composeCases(), languageCases) {
		t.Run(c.name, func(t *testing.T) {
			r := Check(loaded(t, c.text), c.inputs(), EveryTarget())
			same(t, told(r.Findings), c.want)
			for _, f := range r.Findings {
				d := f.Diagnostic
				if d.File == "" || c.compose != "\n" && (d.Line == 0 || d.Column == 0) || d.Hint == "" || strings.Contains(d.Message+d.Hint, "%!") {
					t.Errorf("no position, or words that are not whole: %s", d.Text())
				}
				t.Log(d.Text())
			}
		})
	}
}

// Every code of the rules, of the compose file and of the source tree has a case
// that raises it. That a target must be chosen is a fault of the call, see
// TestSelection.
func TestCodesReached(t *testing.T) {
	raised := map[string]bool{}
	for _, c := range allCases(t) {
		for _, w := range c.want {
			code := strings.Fields(w)[0]
			if !strings.Contains(code, ".") {
				code = "definition." + code
			}
			raised[code] = true
		}
	}
	for _, code := range []diag.Code{
		diag.DefinitionDuplicateID, diag.DefinitionUnknownReference, diag.DefinitionAccessNotAllowed, diag.DefinitionNotAQueue,
		diag.DefinitionPlacementNotLegal, diag.DefinitionUnknownTarget, diag.DefinitionProviderRequired, diag.DefinitionCallerOutsideCodeSet,
		diag.DefinitionInterfaceRequired, diag.DefinitionVariantNotLegal, diag.DefinitionKeyNotForType, diag.DefinitionPassthroughInvalid,
		diag.DefinitionRegionRequired, diag.DefinitionDuplicateItem, diag.DefinitionDuplicateTrigger, diag.DefinitionKeyWithoutEffect,
		diag.DefinitionInvalidName, diag.DefinitionCronSchedule, diag.DefinitionCronTimezone,
		diag.DefinitionLanguageRequired, diag.DefinitionLanguageNoSDK, diag.DefinitionNameCollision,
		diag.SourcePathMissing, diag.SourcePathUnreadable, diag.SourceLanguageConflict, diag.SourceLanguageAmbiguous,
		diag.ComposeRequired, diag.ComposeSyntax, diag.ComposeServiceMissing, diag.ComposePort, diag.ComposeReplicas, diag.ComposeUndecided,
		diag.SettingsCollision, diag.SettingsUnknownDetail,
	} {
		if !raised[code.String()] {
			t.Errorf("no case raises %s", code)
		}
	}
}

// asJSON writes a definition as JSON, which the reader takes too.
func asJSON(t *testing.T, tree any) []byte {
	t.Helper()
	data, err := json.MarshalIndent(tree, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// A definition written as JSON has the findings it has as YAML.
func TestWrittenAsJSON(t *testing.T) {
	for _, c := range allCases(t) {
		d := loaded(t, c.text)
		twin, found := load.Definition("caravan.json", asJSON(t, treeOf(d)))
		if twin.Definition == nil {
			t.Fatalf("%s: %s", c.name, found.Text())
		}
		first, second := Check(d, c.inputs(), EveryTarget()), Check(twin.Definition, c.inputs(), EveryTarget())
		same(t, told(second.Findings), told(first.Findings))
		for i := range min(len(first.Findings), len(second.Findings)) {
			a, b := first.Findings[i].Diagnostic, second.Findings[i].Diagnostic
			if a.Code != b.Code || a.Pointer != b.Pointer || a.Message != b.Message || a.Hint != b.Hint {
				t.Errorf("%s: as YAML %s\nas JSON %s", c.name, a.Text(), b.Text())
			}
		}
	}
}

// subjects writes what findings are about, without where they stand.
func subjects(found []Finding) []string {
	out := []string{}
	for _, f := range found {
		out = append(out, fmt.Sprint(f.Code, f.Target, f.Subject))
	}
	return out
}

// The same, for a definition that was loaded, one changed since and one built in
// Go. The change is one that no rule reads.
func TestWaysToMakeOneWithInputs(t *testing.T) {
	for _, c := range allCases(t) {
		d := loaded(t, c.text)
		first := Check(d, c.inputs(), EveryTarget())
		built := Check(builtFrom(d), c.inputs(), EveryTarget())
		d.Name = "marker"
		changed := Check(d, c.inputs(), EveryTarget())
		same(t, subjects(built.Findings), subjects(first.Findings))
		same(t, subjects(changed.Findings), subjects(first.Findings))
		for _, f := range slices.Concat(built.Findings, changed.Findings) {
			if d := f.Diagnostic; f.Subject.Kind != OfCompose && (d.File != "" || d.Line != 0 || d.Column != 0) {
				t.Errorf("%s: a position without a text: %s", c.name, d.Text())
			}
		}
	}
}

// Warnings that a definition really has are cut after its errors.
func TestCutOfWarnings(t *testing.T) {
	text := func(entries int, target string) string {
		var b strings.Builder
		b.WriteString(head + "entries:\n")
		for i := range entries {
			fmt.Fprintf(&b, "  e%03d: {path: app, language: kotlin}\n", i)
		}
		b.WriteString("seams: {W: {provider: e000, interface: w, callers: [")
		for i := range entries {
			fmt.Fprintf(&b, "e%03d, ", i)
		}
		// All of them are left off the target, and the wagon is in their process.
		b.WriteString("]}}\ntargets: {t: {" + target + ", entries: {}}}\n")
		return b.String()
	}
	for _, c := range []struct {
		name             string
		entries          int
		target           string
		errors, warnings int
		notice           string
	}{
		{"a hundred", 100, "runtime: docker-compose", 0, 100, ""},
		{"one more", 101, "runtime: docker-compose", 0, 99, "2 more findings are not shown"},
		{"an error after a hundred", 100, "runtime: docker-compose, backend: {bucket: b, lock_table: l}", 1, 98, "2 more findings are not shown"},
	} {
		t.Run(c.name, func(t *testing.T) {
			check := func() diag.Diagnostics {
				return every(t, loaded(t, text(c.entries, c.target))).Diagnostics
			}
			got := check()
			errors, warnings, notice := 0, 0, ""
			for _, d := range got {
				switch d.Code {
				case diag.DefinitionRegionRequired.String():
					errors++
				case diag.DefinitionLanguageNoSDK.String():
					warnings++
				case diag.DefinitionFindingsCut.String():
					notice += d.Message
				default:
					t.Errorf("unexpected: %s", d.Text())
				}
			}
			if errors != c.errors || warnings != c.warnings || notice != c.notice {
				t.Errorf("%d errors, %d warnings and the notice %q", errors, warnings, notice)
			}
			if again := check(); !slices.Equal(got, again) {
				t.Error("another run gives another list")
			}
		})
	}
}

// corpusCases are the fixtures of the corpus, with the files each is judged with.
func corpusCases(t *testing.T) []inputCase {
	t.Helper()
	var out []inputCase
	for _, c := range judged(t) {
		out = append(out, inputCase{name: c.Fixture + " with " + c.ComposeName + " and " + c.SourceName, text: string(c.Definition), compose: string(c.Compose), source: c.Source})
	}
	return out
}
