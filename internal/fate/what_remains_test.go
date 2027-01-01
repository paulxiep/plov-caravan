package fate

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/edit"
	"github.com/paulxiep/caravan/internal/load"
	"github.com/paulxiep/caravan/internal/resolve"
)

// remains begins the comment of a list that has a finding of the rules: a code and a
// pointer. No edit for the old format answers for it, and it is there once the rest is done.
const remains = "# remains "

func recorded(t testing.TB, name string) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(corpusRoot, filepath.FromSlash(name)+".expect"))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for line := range strings.Lines(string(data)) {
		if line, ok := strings.CutPrefix(line, remains); ok {
			line = strings.TrimSuffix(line, "\n")
			code, pointer, _ := strings.Cut(line, " ")
			if _, known := diag.Lookup(code); !known || !strings.HasPrefix(pointer, "/") {
				t.Errorf("%s: not a code and a pointer: %q", name, line)
			}
			out = append(out, line)
		}
	}
	return out
}

// ruleFindings returns the errors of the rules in a file once it states the version. What
// is about the compose file and the source tree, which are not given, is left out.
func ruleFindings(t testing.TB, tree any) diag.Diagnostics {
	t.Helper()
	loaded, found := load.Definition("caravan.yaml", []byte(textOfTree(t, versioned(t, tree))))
	if len(found) > 0 {
		t.Fatalf("it does not load:\n%s", found.Text())
	}
	all := resolve.Check(loaded.Definition, resolve.Inputs{}, resolve.EveryTarget()).Diagnostics
	return slices.DeleteFunc(all, func(d diag.Diagnostic) bool { return d.Severity != diag.SeverityError || besides(d) })
}

// TestWhatRemains follows the advice for each file whose list has something that remains,
// states the version, and finds exactly that.
func TestWhatRemains(t *testing.T) {
	files := 0
	remaining := slices.DeleteFunc(fixtures(t), func(file fixture) bool { return len(recorded(t, file.name)) == 0 })
	for _, file := range someOf(remaining) {
		want := recorded(t, file.name)
		files++
		way, ends := checked(t, completed(t, file.text)).toTheEnd(t, 0)
		last := way[len(way)-1]
		if !ends || last.hasErrors() {
			t.Errorf("%s: the advice ends with %q", file.name, labels(last.found))
			continue
		}
		var got []string
		for _, d := range ruleFindings(t, last.tree) {
			got = append(got, d.Code+" "+d.Pointer)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: %q remains, and the list has %q", file.name, got, want)
		}
	}
	if files*oneIn < 3 {
		t.Errorf("only %d files have something that remains", files)
	}
}

// Half of the edit for a wagon's path is to write "provider" alone. No row speaks of the
// file then, and once the version is stated the rules name "callers", which is the other half.
func TestProviderAloneAsksForCallers(t *testing.T) {
	const path = "wagon-path dropped /seams/Search/path"
	s := checked(t, fixtureText(t, "seams/path-held-by-one"))
	c := told(t, s, path)
	wants(t, c, path, 1, []string{`"provider"`, `"callers"`}, nil)
	var alone []edit.Edit
	for _, e := range c.offers[0].edits {
		if e.Pointer != "/seams/Search/callers" {
			alone = append(alone, e)
		}
	}
	if len(alone) != len(c.offers[0].edits)-1 {
		t.Fatalf("the offer does not write the callers: %+v", c.offers[0].edits)
	}
	half := s.next(t, alone)
	if want := read(t, fixtureText(t, "seams/provider-without-callers")).Tree; !reflect.DeepEqual(half.tree, want) || len(half.found) > 0 {
		t.Errorf("half of the edit gives %s with %q", textOfTree(t, half.tree), labels(half.found))
	}

	found := ruleFindings(t, read(t, completed(t, textOfTree(t, half.tree))).Tree)
	codes := []string{diag.DefinitionCallerOutsideCodeSet.String(), diag.DefinitionInterfaceRequired.String()}
	if len(found) != len(codes) {
		t.Errorf("the rules find\n%s", found.Text())
	}
	for i, d := range found[:min(len(found), len(codes))] {
		if d.Code != codes[i] || d.Pointer != "/seams/Search" || !strings.Contains(d.Hint, `"callers"`) {
			t.Errorf("not a finding that names the callers: %+v", d)
		}
		t.Log(d.Message + "\n" + d.Hint)
	}
	whole := s.next(t, c.offers[0].edits)
	if found := ruleFindings(t, read(t, completed(t, textOfTree(t, whole.tree))).Tree); len(found) > 0 {
		t.Errorf("with the whole edit the rules find\n%s", found.Text())
	}
}
