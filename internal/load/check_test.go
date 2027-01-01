package load

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/display"
	"github.com/paulxiep/caravan/internal/structure"
)

// check holds one result to what is true of every result.
func check(t testing.TB, data []byte, res Result, found diag.Diagnostics) {
	t.Helper()
	if err := checkRead(data, res, found); err != nil {
		t.Fatal(err)
	}
}

// failed returns an error when a finding says that Caravan failed. No text may
// bring that about, so every check of a result asks this first.
func failed(found diag.Diagnostics) error {
	for _, d := range found {
		if d.Code == diag.DefinitionInternal.String() {
			return fmt.Errorf("the reader failed: %+v", d)
		}
	}
	return nil
}

func checkRead(data []byte, res Result, found diag.Diagnostics) error {
	if err := failed(found); err != nil {
		return err
	}
	if (res.Tree == nil) != found.HasErrors() || len(found) > maxFindings {
		return fmt.Errorf("tree %v with the findings %v", res.Tree, found)
	}
	if _, isMap := res.Tree.(map[string]any); isMap != (res.Tree != nil) || len(found) > 0 && res.Version == VersionAbsent {
		return fmt.Errorf("tree %v, version %v, findings %v", res.Tree, res.Version, found)
	}
	for _, d := range found {
		if d.Code == "" || d.Message == "" || d.Line < 0 || d.Column < 0 || d.Column > 0 && d.Line == 0 {
			return fmt.Errorf("finding %+v", d)
		}
	}
	if res.Tree == nil {
		if res.Places.root != nil {
			return errors.New("places without a tree")
		}
		return nil
	}
	size := sizeOf(res.Tree)
	if size.values > maxValues || size.pointers > maxPointers || size.written > maxWritten {
		return fmt.Errorf("a value of %+v was read", size)
	}
	r := &reading{}
	if r.read(data); r.written != size.written {
		return fmt.Errorf("%d bytes of JSON were counted, and there are %d", r.written, size.written)
	}
	return sameShape(res.Tree, res.Places.root, newText(data).lines, len(data))
}

// size is what the reader counts of a value: how many values it is, the bytes of
// their pointers, and those of the value as encoding/json writes it.
type size struct{ values, pointers, written int }

func sizeOf(v any) size {
	total := sizeUnder(v, 0)
	data, _ := json.Marshal(v) // what a reader makes never fails
	total.written = len(data)
	return total
}

// sizeUnder counts a value that stands under a pointer of some length, and leaves
// out what it comes to as JSON.
func sizeUnder(v any, length int) size {
	total := size{1, length, 0}
	add := func(key string, part any) {
		s := sizeUnder(part, length+1+len(escape.Replace(key)))
		total.values += s.values
		total.pointers += s.pointers
	}
	switch v := v.(type) {
	case map[string]any:
		for key, member := range v {
			add(key, member)
		}
	case []any:
		for i, item := range v {
			add(strconv.Itoa(i), item)
		}
	}
	return total
}

// sameShape says where a value and its places differ in what they hold, and
// whether a position is outside the text.
func sameShape(v any, n *node, lines []int, size int) error {
	if n == nil {
		return fmt.Errorf("%v has no place", v)
	}
	if n.sharedKey && !n.tiedKey || n.sharedValue && !n.tiedValue {
		return fmt.Errorf("the place at %v is plain, and its text is not its own", n.Key)
	}
	for _, at := range []Position{n.Key, n.Value} {
		if at.Line < 1 || at.Line > len(lines) || at.Column < 1 || lines[at.Line-1]+at.Column-1 > size {
			return fmt.Errorf("position %v is not in the text", at)
		}
	}
	switch v := v.(type) {
	case map[string]any:
		if len(v) != len(n.members) || n.items != nil {
			return fmt.Errorf("places of a map with %d members: %d members, %d items", len(v), len(n.members), len(n.items))
		}
		for key, member := range v {
			if err := sameShape(member, n.members[key], lines, size); err != nil {
				return err
			}
			if n.members[key].tiedKey && !n.tiedValue {
				return fmt.Errorf("the key %q is not plain, and the map around it is", key)
			}
		}
	case []any:
		if len(v) != len(n.items) || n.members != nil {
			return fmt.Errorf("places of a list with %d items: %d items, %d members", len(v), len(n.items), len(n.members))
		}
		for i, item := range v {
			if err := sameShape(item, n.items[i], lines, size); err != nil {
				return err
			}
			if n.items[i].tiedValue && !n.tiedValue {
				return fmt.Errorf("item %d is not plain, and the list around it is", i)
			}
		}
	case nil, bool, string, json.Number:
		if n.members != nil || n.items != nil {
			return fmt.Errorf("the scalar %v has places inside it", v)
		}
	default:
		return fmt.Errorf("a value of type %T", v)
	}
	return nil
}

// loadTwice fails a test when loadedTwice does.
func loadTwice(t testing.TB, data []byte) {
	t.Helper()
	if err := loadedTwice(data); err != nil {
		t.Fatal(err)
	}
}

// loadedTwice reads a text, alone and as a definition, checks both results, and
// requires the same of a second reading.
func loadedTwice(data []byte) error {
	res, found := Read("f", data)
	if err := checkRead(data, res, found); err != nil {
		return err
	}
	again, foundAgain := Read("f", data)
	if !reflect.DeepEqual(res, again) || !reflect.DeepEqual(found, foundAgain) {
		return fmt.Errorf("two readings differ: %v and %v", found, foundAgain)
	}

	loaded, foundLoading := Definition("f", data)
	if err := checkDefinition(res, found, loaded, foundLoading); err != nil {
		return err
	}
	loadedAgain, foundAgain := Definition("f", data)
	if !reflect.DeepEqual(loaded, loadedAgain) || !reflect.DeepEqual(foundLoading, foundAgain) {
		return fmt.Errorf("two loadings differ: %v and %v", foundLoading, foundAgain)
	}
	return nil
}

// checkDefinition holds a loaded definition to what Read made of the same text.
func checkDefinition(res Result, found diag.Diagnostics, loaded Loaded, foundLoading diag.Diagnostics) error {
	if err := failed(foundLoading); err != nil {
		return err
	}
	if loaded.Version != res.Version || (loaded.Definition == nil) != (foundLoading.HasErrors() || res.Version == VersionAbsent) || (loaded.Tree == nil) != foundLoading.HasErrors() {
		return fmt.Errorf("definition %v, tree %v, version %v, findings %v", loaded.Definition, loaded.Tree, loaded.Version, foundLoading)
	}
	for _, d := range foundLoading {
		if d.Hint == "" && d.Code != diag.DefinitionSyntax.String() {
			return fmt.Errorf("no hint in %+v", d)
		}
	}
	sorted := slices.Clone(foundLoading)
	sorted.Sort()
	if !slices.Equal(sorted, foundLoading) {
		return fmt.Errorf("not sorted: %v", foundLoading)
	}
	if res.Tree == nil {
		if !slices.Equal(found, foundLoading) {
			return fmt.Errorf("reading gives %v and loading %v", found, foundLoading)
		}
		return nil
	}
	return foundInPlace(res, foundLoading)
}

// foundInPlace requires that each finding stands at the place it is about, or at the
// key there. That place is looked up by the exact pointer: the public one can be that
// of a part further out, and two findings can have the same.
func foundInPlace(res Result, found diag.Diagnostics) error {
	schema, err := structure.Definition()
	if err != nil {
		return err
	}
	exact := map[diag.Diagnostic][]string{}
	bare := func(d diag.Diagnostic) diag.Diagnostic {
		return diag.Diagnostic{Code: d.Code, Pointer: d.Pointer, Message: d.Message}
	}
	report := schema.Diagnose(res.Tree, structure.Given{Plain: res.Places.Plain, View: display.Written(res.Places.Own)})
	for i := range report.Len() {
		f := report.Finding(i)
		if !strings.HasPrefix(f.Exact, f.Pointer) {
			return fmt.Errorf("the pointer %q for %q", f.Pointer, f.Exact)
		}
		exact[bare(f.Diagnostic)] = append(exact[bare(f.Diagnostic)], f.Exact)
	}
	for _, d := range found {
		if d.Code == diag.DefinitionFindingsCut.String() {
			if d.Severity != diag.SeverityWarning || d.File != "f" || d.Pointer != "" || d.Line != 0 || d.Column != 0 {
				return fmt.Errorf("the notice is %+v", d)
			}
			continue
		}
		where := Position{d.Line, d.Column}
		if d.File != "f" || d.Line < 1 || !slices.ContainsFunc(exact[bare(d)], func(pointer string) bool {
			at, ok := res.Places.At(pointer)
			return ok && (where == at.Key || where == at.Value)
		}) {
			return fmt.Errorf("finding %+v, with its place among %q", d, exact[bare(d)])
		}
	}
	return nil
}

// TestChecksNoticeFailures puts a YAML library that panics in place of the real
// one, and requires that every check says so: the one a fuzzed text goes through,
// and each of the two it is made of by itself.
func TestChecksNoticeFailures(t *testing.T) {
	text := []byte("caravan: \"0.1\"\n")
	if err := loadedTwice(text); err != nil {
		t.Fatalf("with the library as it is: %v", err)
	}
	library := newDecoder
	t.Cleanup(func() { newDecoder = library })
	newDecoder = func([]byte) decoder { return &documents{func(*yaml.Node) error { panic("impossible") }} }

	res, found := Read("f", text)
	loaded, foundLoading := Definition("f", text)
	_, fixture := readFixture("definitions/a.yaml", text)
	for name, err := range map[string]error{
		"loadedTwice":     loadedTwice(text),
		"checkRead":       checkRead(text, res, found),
		"checkDefinition": checkDefinition(res, found, loaded, foundLoading),
		"a fixture":       failed(fixture),
	} {
		if err == nil || !strings.Contains(err.Error(), diag.DefinitionInternal.String()) {
			t.Errorf("%s: %v", name, err)
		}
	}
	want := map[string]expected{"definitions/a.yaml": {Findings: findings(fixture)}}
	if got := differences(map[string][]byte{"definitions/a.yaml": text}, want); len(got) != 1 || !strings.Contains(got[0], "the reader failed") {
		t.Errorf("a fixture that expects the failure: %q", got)
	}
}
