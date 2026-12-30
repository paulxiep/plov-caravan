package load_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan"
	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/load"
)

// silent loads a text through the public call, and requires that no marker that may not be
// said of it is, in the message, the hint or the pointer.
func silent(t *testing.T, m load.MarkedText, text string) caravan.Diagnostics {
	t.Helper()
	d, ds := caravan.LoadDefinition(caravan.Document{Name: "f", Bytes: []byte(text)})
	if d != nil || !ds.HasErrors() {
		t.Errorf("%s: a definition: %t, diagnostics %+v\n%s", m.Name, d != nil, ds, text)
	}
	for _, f := range ds {
		if found := m.Said(f.Message, f.Hint, f.Pointer); len(found) > 0 {
			t.Errorf("%s: %q is said in\n%+v\nof\n%s", m.Name, found, f, text)
		}
	}
	return ds
}

func places(ds diag.Diagnostics) []string {
	var out []string
	for _, d := range ds {
		out = append(out, d.Code+" "+d.Pointer)
	}
	slices.Sort(out)
	return out
}

// TestPublicCallOfMarkedDefinitions has every definition that the schema refuses, with a
// marker in each text, through the public call. That call has hints of its own for the keys
// of the format from before there was a version. The findings are those of the schema, at the
// same pointers, but for a missing key that an old one stands for. The same text without its
// version is judged by the rows of the old format, and they do not say a marker either.
func TestPublicCallOfMarkedDefinitions(t *testing.T) {
	const version = "\"caravan\": \"0.1\"\n"
	texts, former := load.MarkedDefinitions(t), 0
	for _, m := range texts {
		ds := silent(t, m, m.Text)
		_, plain := load.Definition("f", []byte(m.Text))
		left := places(plain)
		for _, place := range places(ds) {
			if i := slices.Index(left, place); i >= 0 {
				left = slices.Delete(left, i, i+1)
			} else {
				t.Errorf("%s: %s is not a finding of the schema", m.Name, place)
			}
		}
		for _, place := range left {
			if !strings.HasPrefix(place, diag.DefinitionMissingKey.String()+" ") {
				t.Errorf("%s: %s is not reported", m.Name, place)
			}
		}

		text, stated := strings.CutPrefix(m.Text, version)
		if !stated {
			t.Fatalf("%s does not begin with its version:\n%s", m.Name, m.Text)
		}
		ds = silent(t, m, text)
		if !slices.Contains(places(ds), diag.DefinitionVersionMissing.String()+" ") {
			t.Errorf("%s: without its version it gives %+v", m.Name, ds)
		}
		if former += len(ds) - 1; slices.ContainsFunc(ds, func(d diag.Diagnostic) bool {
			return d.Code != diag.DefinitionVersionMissing.String() && !strings.HasPrefix(d.Code, "fate.")
		}) {
			t.Errorf("%s: without its version it gives %+v", m.Name, ds)
		}
	}
	t.Logf("%d texts, with %d findings of the old format", len(texts), former)
	if len(texts) < 700 || former < 300 {
		t.Error("too few for a test")
	}
}

// TestPublicCallOfMarkedFaults has every text that the reader refuses, with its markers. The
// call returns what the reader says, whether or not the text states a version, and nothing
// of what is written in a place whose text is shared or secret.
func TestPublicCallOfMarkedFaults(t *testing.T) {
	texts, placed := load.MarkedFaults(t), 0
	for _, m := range texts {
		ds := silent(t, m, m.Text)
		if _, read := load.Read("f", []byte(m.Text)); !slices.Equal(ds, read) {
			t.Errorf("%s: the call says\n%+v\nand the reader\n%+v", m.Name, ds, read)
		}
		if above, ok := m.Above(); ok {
			placed++
			for _, d := range ds {
				if d.Pointer != above && d.Pointer != "" {
					t.Errorf("%s: a diagnostic at %q, want %q", m.Name, d.Pointer, above)
				}
			}
		}
	}
	t.Logf("%d texts, %d of them inside another", len(texts), placed)
	if len(texts) < 280 || placed < 220 {
		t.Error("too few for a test")
	}
}
