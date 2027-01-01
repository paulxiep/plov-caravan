package caravan_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/paulxiep/caravan"
	"github.com/paulxiep/caravan/definition"
)

// smallest returns a definition built in Go with which nothing is wrong, once it is changed.
func smallest(change func(d *definition.Definition)) *definition.Definition {
	d := &definition.Definition{
		Caravan: definition.Version01,
		Name:    "shop",
		Entries: map[string]definition.Entry{"api": {}},
		Targets: map[string]definition.Target{"local": {Runtime: definition.RuntimeDockerCompose}},
	}
	if change != nil {
		change(d)
	}
	return d
}

// services is a compose file with a service for each entry of a definition.
func services(d *definition.Definition) *caravan.Document {
	var b strings.Builder
	b.WriteString("services:\n  unrelated: { image: example }\n")
	for id := range d.Entries {
		fmt.Fprintf(&b, "  %q: { image: example }\n", id)
	}
	return &caravan.Document{Name: "compose.yaml", Bytes: []byte(b.String())}
}

// validated checks an input whose faults, if any, are all in the definition.
func validated(t *testing.T, in caravan.Inputs) caravan.Diagnostics {
	t.Helper()
	ds, err := caravan.Validate(context.Background(), in)
	if err != nil {
		t.Fatalf("an error beside a definition: %v", err)
	}
	if _, err := ds.AppendJSON(nil); err != nil {
		t.Errorf("the diagnostics cannot be written as JSON: %v", err)
	}
	return ds
}

// placed writes each diagnostic as its code without the area "definition" and its pointer.
func placed(ds caravan.Diagnostics) []string {
	out := []string{}
	for _, d := range ds {
		out = append(out, strings.TrimPrefix(d.Code, "definition.")+" "+d.Pointer)
	}
	return out
}

func TestValidateNoDefinition(t *testing.T) {
	for name, in := range map[string]caravan.Inputs{
		"nothing":           {},
		"all but that":      {Target: "local", Compose: &caravan.Document{}, Source: fstest.MapFS{}},
		"what did not load": {Definition: func() *definition.Definition { d, _ := loadText("a: ["); return d }()},
	} {
		ds, err := caravan.Validate(context.Background(), in)
		var refused *caravan.Error
		if ds != nil || !errors.As(err, &refused) {
			t.Errorf("%s: diagnostics %+v, error %v", name, ds, err)
			continue
		}
		if refused.Kind != caravan.ErrInvalid || refused.Op != "validate" || refused.Err != nil {
			t.Errorf("%s: got %+v", name, refused)
		}
		if got := refused.Diagnostics; !slices.Equal(placed(got), []string{"input-invalid "}) || !got.HasErrors() || got[0].Message == "" || got[0].Hint == "" || got[0].File != "" {
			t.Errorf("%s: it holds %+v", name, got)
		}
	}
}

// endsAfter is a context that is asked so many times whether it has ended before it has. It
// makes each place where a call asks the one at which the context ends.
type endsAfter struct {
	context.Context
	left int
	seen bool // it has said that it ended
}

func (c *endsAfter) Err() error {
	if c.left > 0 {
		c.left--
		return nil
	}
	c.seen = true
	return context.Canceled
}

// endsWhenListed is a tree that ends a context as soon as anything in it is asked for.
type endsWhenListed struct {
	fs.FS
	end    context.CancelFunc
	listed *bool
}

func (f endsWhenListed) Open(name string) (fs.File, error) {
	f.end()
	*f.listed = true
	return f.FS.Open(name)
}

func TestValidateEndedContext(t *testing.T) {
	good := smallest(nil)
	wrong := smallest(func(d *definition.Definition) { d.Name = "" })

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	late, cancel := context.WithTimeout(context.Background(), 0)
	defer cancel()
	for _, d := range []*definition.Definition{good, wrong} {
		if ds, err := caravan.Validate(canceled, caravan.Inputs{Definition: d}); ds != nil || !errors.Is(err, context.Canceled) {
			t.Errorf("canceled before: diagnostics %+v, error %v", ds, err)
		}
		if ds, err := caravan.Validate(late, caravan.Inputs{Definition: d}); ds != nil || !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("too late before: diagnostics %+v, error %v", ds, err)
		}
	}

	during, cancel := context.WithCancel(context.Background())
	defer cancel()
	listed := false
	source := endsWhenListed{fstest.MapFS{"api/go.mod": {}}, cancel, &listed}
	d := smallest(func(d *definition.Definition) { d.Entries["api"] = definition.Entry{Path: new("api")} })
	ds, err := caravan.Validate(during, caravan.Inputs{Definition: d, Compose: services(d), Source: source})
	if !listed {
		t.Fatal("the tree was not asked for anything")
	}
	if ds != nil || !errors.Is(err, context.Canceled) {
		t.Errorf("canceled while the tree is listed: diagnostics %+v, error %v", ds, err)
	}
}

// TestValidateContextEndsAnywhere: wherever a call learns that its context has ended, it returns
// that error and no diagnostics. Where it does not learn it, it returns all that it returns.
func TestValidateContextEndsAnywhere(t *testing.T) {
	for name, d := range map[string]*definition.Definition{
		"nothing wrong":            smallest(nil),
		"a wrong structure":        smallest(func(d *definition.Definition) { d.Caravan = "" }),
		"wrong references":         smallest(func(d *definition.Definition) { unknownUses(d, 900) }), // enough to be asked while it works
		"a text that is not UTF-8": smallest(func(d *definition.Definition) { d.Name = "a\xff" }),
		"too many values":          smallest(func(d *definition.Definition) { shareUses(d, 200) }),
	} {
		in := caravan.Inputs{Definition: d, Compose: services(d)}
		whole := validated(t, in)
		asked := 0
		for {
			ctx := &endsAfter{Context: context.Background(), left: asked}
			ds, err := caravan.Validate(ctx, in)
			if !ctx.seen {
				if err != nil || !reflect.DeepEqual(ds, whole) {
					t.Errorf("%s: asked %d times and not ended: diagnostics %+v, error %v", name, asked, ds, err)
				}
				break
			}
			if ds != nil || !errors.Is(err, context.Canceled) {
				t.Errorf("%s: ended when asked for the time %d: diagnostics %+v, error %v", name, asked+1, ds, err)
			}
			asked++
		}
		// Once before the work and once after it, at the least: the context can end in between.
		if asked < 2 {
			t.Errorf("%s: the context is asked %d times, so one that ends during the call is not noticed", name, asked)
		}
		t.Logf("%s: asked %d times", name, asked)
	}
}

// shareUses gives so many entries one list of a thousand uses.
func shareUses(d *definition.Definition, entries int) {
	uses := slices.Repeat([]definition.Use{{ID: "api"}}, 1000)
	for i := range entries {
		d.Entries[fmt.Sprintf("e%d", i)] = definition.Entry{Uses: uses}
	}
}

// TestValidateWrongValues: whatever a value built in Go holds, what is wrong with it is a
// diagnostic and no error. The codes and pointers are those of the same fault in a file.
func TestValidateWrongValues(t *testing.T) {
	entry := func(e definition.Entry) func(d *definition.Definition) {
		return func(d *definition.Definition) { d.Entries["api"] = e }
	}
	const notUTF8 = "syntax "
	for name, c := range map[string]struct {
		change func(d *definition.Definition)
		want   []string
	}{
		"nothing wrong": {nil, []string{}},
		"nothing at all": {func(d *definition.Definition) { *d = definition.Definition{} },
			[]string{"invalid-name /name", "invalid-value /caravan", "wrong-type /entries", "wrong-type /targets"}},
		"an empty version":   {func(d *definition.Definition) { d.Caravan = "" }, []string{"invalid-value /caravan"}},
		"another version":    {func(d *definition.Definition) { d.Caravan = "0.2" }, []string{"invalid-value /caravan"}},
		"nil maps":           {func(d *definition.Definition) { d.Entries, d.Targets = nil, nil }, []string{"wrong-type /entries", "wrong-type /targets"}},
		"empty maps":         {func(d *definition.Definition) { clear(d.Entries); clear(d.Targets) }, []string{"invalid-value /entries", "invalid-value /targets"}},
		"an unknown runtime": {func(d *definition.Definition) { d.Targets["local"] = definition.Target{Runtime: "podman"} }, []string{"invalid-value /targets/local/runtime"}},
		"a target that says nothing": {func(d *definition.Definition) { d.Targets["local"] = definition.Target{} },
			[]string{"invalid-value /targets/local/runtime"}},
		"a trigger of two kinds": {entry(definition.Entry{Triggers: []definition.Trigger{{HTTP: &definition.HTTPTrigger{}, Queue: &definition.QueueTrigger{From: "jobs"}}}}),
			[]string{"invalid-value /entries/api/triggers/0"}},
		"a trigger of no kind": {entry(definition.Entry{Triggers: []definition.Trigger{{}}}), []string{"invalid-value /entries/api/triggers/0"}},
		"a use of both forms": {entry(definition.Entry{Uses: []definition.Use{{ID: "db", Grant: &definition.Grant{Resource: "db", Access: definition.AccessRead}}}}),
			[]string{"unknown-key /entries/api/uses/0/id"}},
		"a use of no form":   {entry(definition.Entry{Uses: []definition.Use{{}}}), []string{"invalid-name /entries/api/uses/0"}},
		"a port of zero":     {entry(definition.Entry{Triggers: []definition.Trigger{{HTTP: &definition.HTTPTrigger{Port: new(0)}}}}), []string{"invalid-value /entries/api/triggers/0/http/port"}},
		"an id with a space": {func(d *definition.Definition) { d.Entries["a b"] = definition.Entry{} }, []string{"invalid-name /entries/a b"}},
		"an empty id":        {func(d *definition.Definition) { d.Entries[""] = definition.Entry{} }, []string{"invalid-name /entries/"}},
		"an id that is used for two things": {func(d *definition.Definition) {
			d.Secrets = map[string]definition.Secret{"api": {}}
		}, []string{"duplicate-id /secrets/api"}},

		// JSON cannot hold such a text, so it is said of the whole and nothing else is asked.
		"a name that is not UTF-8": {func(d *definition.Definition) { d.Name = "a\xff" }, []string{notUTF8}},
		"an id that is not UTF-8":  {func(d *definition.Definition) { d.Entries["a\xff"] = definition.Entry{} }, []string{notUTF8}},
		"a text that is not UTF-8": {func(d *definition.Definition) {
			d.Caravan, d.Secrets = "", map[string]definition.Secret{"stripe": {ID: new("\xe2\x80")}}
		}, []string{notUTF8}},

		"a list that many entries share": {func(d *definition.Definition) { shareUses(d, 200) }, []string{"too-large "}},
	} {
		d := smallest(c.change)
		ds := validated(t, caravan.Inputs{Definition: d, Compose: services(d)})
		got := placed(ds)
		slices.Sort(got)
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: got %q, want %q", name, got, c.want)
		}
		if ds.HasErrors() != (len(c.want) > 0) {
			t.Errorf("%s: an error among %+v: %t", name, ds, ds.HasErrors())
		}
		for _, f := range ds {
			if f.Message == "" || f.Hint == "" || f.File != "" || f.Line != 0 || f.Column != 0 {
				t.Errorf("%s: no words, or a place in no file: %+v", name, f)
			}
		}
	}
}

// TestValidateStructureAlone: while the structure is wrong, nothing that depends on it is said,
// though there is no compose file and a reference names nothing.
func TestValidateStructureAlone(t *testing.T) {
	d := smallest(func(d *definition.Definition) {
		d.Entries["api"] = definition.Entry{Uses: []definition.Use{{ID: "no"}}, Triggers: []definition.Trigger{{}}}
	})
	if got, want := placed(validated(t, caravan.Inputs{Definition: d, Target: "none"})), []string{"invalid-value /entries/api/triggers/0"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	d.Entries["api"] = definition.Entry{Uses: []definition.Use{{ID: "no"}}}
	got := placed(validated(t, caravan.Inputs{Definition: d}))
	slices.Sort(got)
	if want := []string{"compose.required /targets/local", "unknown-reference /entries/api/uses/0"}; !slices.Equal(got, want) {
		t.Errorf("once it is right: got %q, want %q", got, want)
	}
}

// TestValidateTarget: one target is checked, the named one, or the sole one, or the default one.
// There is no compose file, so each target that is checked has a diagnostic of its own.
func TestValidateTarget(t *testing.T) {
	const one, two = "compose.required /targets/one", "compose.required /targets/two"
	both, sole := []string{"one", "two"}, []string{"one"}
	for name, c := range map[string]struct {
		targets []string
		preset  string // the default target, "" for none
		target  string
		want    []string
	}{
		"the sole one":                    {sole, "", "", []string{one}},
		"the sole one by its name":        {sole, "", "one", []string{one}},
		"a named one":                     {both, "", "two", []string{two}},
		"the default one":                 {both, "two", "", []string{two}},
		"a named one before the default":  {both, "two", "one", []string{one}},
		"none of several":                 {both, "", "", []string{"target-required "}},
		"an unknown name":                 {both, "", "three", []string{"unknown-target /targets"}},
		"an unknown name and a default":   {both, "one", "three", []string{"unknown-target /targets"}},
		"an unknown name beside one":      {sole, "", "three", []string{"unknown-target /targets"}},
		"a name in another letter case":   {sole, "", "One", []string{"unknown-target /targets"}},
		"a name that is not UTF-8":        {sole, "", "one\xff", []string{"unknown-target /targets"}},
		"a default that is not there":     {both, "three", "", []string{"unknown-target /default_target"}},
		"the same with a named one":       {both, "three", "two", []string{two, "unknown-target /default_target"}},
		"the same with the sole one":      {sole, "three", "", []string{one, "unknown-target /default_target"}},
		"the same with an unknown target": {sole, "three", "four", []string{"unknown-target /default_target", "unknown-target /targets"}},
	} {
		d := smallest(func(d *definition.Definition) {
			d.Targets = map[string]definition.Target{}
			for _, id := range c.targets {
				d.Targets[id] = definition.Target{Runtime: definition.RuntimeDockerCompose}
			}
			if c.preset != "" {
				d.DefaultTarget = &c.preset
			}
		})
		ds := validated(t, caravan.Inputs{Definition: d, Target: c.target})
		got := placed(ds)
		slices.Sort(got)
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: got %q, want %q", name, got, c.want)
		}
		if !ds.HasErrors() {
			t.Errorf("%s: no error in %+v", name, ds)
		}
		for _, f := range ds {
			if f.Code != "definition.unknown-target" && f.Code != "definition.target-required" {
				continue
			}
			for _, id := range c.targets {
				if !strings.Contains(f.Hint, `"`+id+`"`) {
					t.Errorf("%s: the target %q is not listed in %q", name, id, f.Hint)
				}
			}
		}
	}
}

// TestValidateOneTargetAlone: what is wrong with the definition is said whatever target is
// selected, and what is wrong with another target only when that one is.
func TestValidateOneTargetAlone(t *testing.T) {
	d := smallest(func(d *definition.Definition) {
		d.Entries["api"] = definition.Entry{Uses: []definition.Use{{ID: "no"}}}
		d.Targets["cloud"] = definition.Target{Runtime: definition.RuntimeAWS}
	})
	const region, reference = "region-required /targets/cloud", "unknown-reference /entries/api/uses/0"
	for target, there := range map[string]bool{"local": false, "cloud": true} {
		got := placed(validated(t, caravan.Inputs{Definition: d, Compose: services(d), Target: target}))
		if slices.Contains(got, region) != there || !slices.Contains(got, reference) {
			t.Errorf("%s: got %q", target, got)
		}
		if target == "local" && len(got) != 1 {
			t.Errorf("%s: more than the reference: %q", target, got)
		}
	}
}

// TestValidatePositions: a diagnostic has the place in the file as long as the definition is what
// the file says. While it is another, the diagnostic has neither a place nor a written key.
func TestValidatePositions(t *testing.T) {
	d, _ := loadText(stated + shop + "entries: { api: { uses: [no] } }\n")
	in := caravan.Inputs{Definition: d, Compose: services(d)}
	const code = "definition.unknown-reference"
	first := validated(t, in)
	if len(first) != 1 || first[0].Code != code || first[0].Pointer != "/entries/api/uses/0" ||
		first[0].File != "f" || first[0].Line != 4 || first[0].Column != 26 || !strings.HasPrefix(first[0].Text(), "f:4:26: error: ") {
		t.Fatalf("as loaded: %+v", first)
	}

	d.Name = "other"
	changed := validated(t, in)
	if len(changed) != 1 || changed[0].Code != code || changed[0].Pointer != "/entries" ||
		changed[0].File != "" || changed[0].Line != 0 || changed[0].Column != 0 {
		t.Errorf("changed: %+v", changed)
	}
	if strings.Contains(changed[0].Message+changed[0].Hint, `"no"`) || strings.Contains(changed[0].Message+changed[0].Hint, `"api"`) {
		t.Errorf("changed: a written text is shown in %+v", changed[0])
	}

	d.Name = "shop"
	if back := validated(t, in); !reflect.DeepEqual(back, first) {
		t.Errorf("changed back: %+v, want %+v", back, first)
	}

	// A change that makes the structure wrong has no place either.
	d.Targets["local"] = definition.Target{Runtime: "podman"}
	if got := validated(t, in); len(got) != 1 || got[0].Code != "definition.invalid-value" || got[0].File != "" || got[0].Line != 0 || got[0].Pointer != "/targets" {
		t.Errorf("a wrong structure: %+v", got)
	}
}

// countsOf returns how often each code is there.
func countsOf(ds caravan.Diagnostics) map[string]int {
	out := map[string]int{}
	for _, d := range ds {
		out[d.Code]++
	}
	return out
}

// TestValidateLoadedAndBuilt: for every definition among the fixtures and each of its targets, a
// loaded value, an equal one that was never loaded, and one that was changed have the same codes,
// as often, and the same verdict.
func TestValidateLoadedAndBuilt(t *testing.T) {
	compared, wrong := 0, 0
	for _, dir := range []string{"definition", "load"} {
		err := filepath.WalkDir(filepath.Join("testdata", dir), func(name string, e fs.DirEntry, err error) error {
			if err != nil || e.IsDir() || path.Ext(name) != ".yaml" && path.Ext(name) != ".json" {
				return err
			}
			data, err := os.ReadFile(name)
			if err != nil {
				return err
			}
			d, _ := caravan.LoadDefinition(caravan.Document{Name: name, Bytes: data})
			if d == nil {
				return nil
			}
			written, err := json.Marshal(d)
			if err != nil {
				return err
			}
			built := &definition.Definition{}
			if err := json.Unmarshal(written, built); err != nil {
				return err
			}
			changed := *d
			changed.Name = "another-name"
			for target := range d.Targets {
				for _, compose := range []*caravan.Document{nil, services(d)} {
					in := caravan.Inputs{Definition: d, Target: target, Compose: compose}
					want := validated(t, in)
					for kind, other := range map[string]*definition.Definition{"built": built, "changed": &changed} {
						in.Definition = other
						got := validated(t, in)
						if !maps.Equal(countsOf(got), countsOf(want)) || got.HasErrors() != want.HasErrors() {
							t.Errorf("%s, target %s, %s: %v, want %v", name, target, kind, countsOf(got), countsOf(want))
						}
					}
					compared++
					if want.HasErrors() {
						wrong++
					}
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("%d inputs, %d with an error", compared, wrong)
	if compared < 100 || wrong == 0 || wrong == compared {
		t.Error("too few, or all of one kind")
	}
}

// unknownUses is a definition in which so many entries use what is not there.
func unknownUses(d *definition.Definition, n int) {
	clear(d.Entries)
	for i := range n {
		d.Entries[fmt.Sprintf("e%d", i)] = definition.Entry{Uses: []definition.Use{{ID: "no"}}}
	}
}

// TestValidateCut: a hundred findings are all returned. Of more there are 99, and a warning that
// says how many are not shown.
func TestValidateCut(t *testing.T) {
	for _, n := range []int{100, 101, 250} {
		for name, change := range map[string]func(d *definition.Definition){
			"references": func(d *definition.Definition) { unknownUses(d, n) },
			"structure": func(d *definition.Definition) {
				for i := range n {
					d.Entries[fmt.Sprintf("E%d", i)] = definition.Entry{}
				}
			},
		} {
			d := smallest(change)
			ds := validated(t, caravan.Inputs{Definition: d, Compose: services(d)})
			cut := 0
			for _, f := range ds {
				if f.Code == "definition.findings-cut" {
					cut++
					if want := fmt.Sprintf("%d more findings are not shown", n-99); f.Severity != caravan.SeverityWarning || f.Message != want || f.Pointer != "" {
						t.Errorf("%d, %s: the notice is %+v", n, name, f)
					}
				}
			}
			if want := min(1, max(0, n-100)); len(ds) != 100 || cut != want || !ds.HasErrors() {
				t.Errorf("%d, %s: %d diagnostics and %d notices, an error: %t", n, name, len(ds), cut, ds.HasErrors())
			}
		}
	}
}

// several is a loaded definition with many faults, and with all that a call is given beside it.
func several(t *testing.T) caravan.Inputs {
	t.Helper()
	text := stated + "name: shop\ndefault_target: nowhere\ntargets: { local: { runtime: docker-compose, seams: { Later: inproc } } }\n" +
		"seams: { Billing: { provider: api, callers: [nobody, web] } }\nentries:\n"
	for i := range 60 {
		text += fmt.Sprintf("  e%d: { path: ./e%d, uses: [no, db, db] }\n", i, i%7)
	}
	text += "  api: { path: ./api, triggers: [ { http: {} }, { http: {} } ] }\n  web: { path: ./web }\nresources: { db: { type: db.sql, retention: 4d } }\n"
	d, ds := loadText(text)
	if d == nil {
		t.Fatal(ds.Text())
	}
	return caravan.Inputs{
		Definition: d, Compose: services(d),
		Source: fstest.MapFS{"api/go.mod": {}, "api/Cargo.toml": {}, "web/package.json": {}},
	}
}

// TestValidateChangesNothing: what a call is given is afterwards as it was, and a second call
// says the same in the same order.
func TestValidateChangesNothing(t *testing.T) {
	// Whether a list or a map is absent or empty is compared too.
	for name, change := range map[string]func(d *definition.Definition){
		"all that can be absent": nil,
		"empty lists and maps": func(d *definition.Definition) {
			d.Entries["api"] = definition.Entry{Uses: []definition.Use{}, Triggers: []definition.Trigger{}}
			d.Seams, d.Resources, d.Secrets = map[string]definition.Wagon{}, map[string]definition.Resource{}, map[string]definition.Secret{}
		},
		"a wrong structure": func(d *definition.Definition) { *d = definition.Definition{} },
	} {
		d := smallest(change)
		validated(t, caravan.Inputs{Definition: d, Compose: services(d)})
		if twin := smallest(change); !reflect.DeepEqual(d, twin) {
			t.Errorf("%s: %+v became %+v", name, twin, d)
		}
	}

	in, twin := several(t), several(t)
	in.Compose.Bytes, twin.Compose.Bytes = slices.Clone(twin.Compose.Bytes), slices.Clone(twin.Compose.Bytes)
	first := validated(t, in)
	if !reflect.DeepEqual(in.Definition, twin.Definition) || !bytes.Equal(in.Compose.Bytes, twin.Compose.Bytes) || in.Compose.Name != twin.Compose.Name || in.Target != "" {
		t.Error("the input was changed")
	}
	if len(first) != 100 {
		t.Fatalf("%d diagnostics, and it was made to have more than are returned", len(first))
	}
	sorted := slices.Clone(first)
	sorted.Sort()
	if !reflect.DeepEqual(sorted, first) {
		t.Error("the diagnostics are not in their order")
	}
	for range 5 {
		if again := validated(t, in); !reflect.DeepEqual(again, first) {
			t.Fatalf("a second call says\n%s\nand the first\n%s", again.Text(), first.Text())
		}
	}

	// What a caller does to the returned list does not reach another call.
	for i := range first {
		first[i] = caravan.Diagnostic{}
	}
	if again := validated(t, in); !reflect.DeepEqual(again, sorted) {
		t.Error("the returned list is shared with the next call")
	}
}

// TestValidateConcurrently: calls at the same time on one definition, one compose file and one
// tree say what one call says. The race detector sees whether they write anything they share.
func TestValidateConcurrently(t *testing.T) {
	loaded := several(t)
	built := loaded
	value := *loaded.Definition
	value.Positions = definition.Positions{}
	built.Definition = &value
	for name, in := range map[string]caravan.Inputs{"loaded": loaded, "built": built} {
		want := validated(t, in)
		got := make([]caravan.Diagnostics, 8)
		var wg sync.WaitGroup
		for i := range got {
			wg.Go(func() {
				ds, err := caravan.Validate(context.Background(), in)
				if err != nil {
					t.Error(err)
				}
				got[i] = ds
			})
		}
		wg.Wait()
		for i, ds := range got {
			if !reflect.DeepEqual(ds, want) {
				t.Errorf("%s: call %d says\n%s\nand one alone\n%s", name, i, ds.Text(), want.Text())
			}
		}
	}
}
