package definition

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/structure"
)

const corpusDir = "../testdata/definition"

// folder lists the JSON files at any depth below one folder of the corpus.
func folder(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := fs.WalkDir(os.DirFS(corpusDir), dir, func(name string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && path.Ext(name) == ".json" {
			out = append(out, name)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(out) == 0 {
		t.Fatalf("%s holds no JSON file", dir)
	}
	return out
}

func readFile(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(corpusDir, name))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// tree decodes JSON into maps and lists, with each number as it is written.
func tree(t *testing.T, src []byte) any {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(src))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("%s: %v", src, err)
	}
	return v
}

func fromJSON(src []byte) (Definition, error) {
	dec := json.NewDecoder(bytes.NewReader(src))
	dec.DisallowUnknownFields()
	var d Definition
	err := dec.Decode(&d)
	return d, err
}

func encode(t *testing.T, v any) []byte {
	t.Helper()
	out, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("encoding: %v", err)
	}
	return out
}

// check encodes a definition and judges the result with the schema.
func check(t *testing.T, d Definition) []structure.Failure {
	t.Helper()
	s, err := structure.Definition()
	if err != nil {
		t.Fatal(err)
	}
	return s.Check(tree(t, encode(t, d)))
}

// fractions returns the numbers in a tree that are not written as whole ones.
func fractions(v any) []string {
	var out []string
	switch v := v.(type) {
	case json.Number:
		if strings.ContainsAny(v.String(), ".eE") {
			out = append(out, v.String())
		}
	case []any:
		for _, x := range v {
			out = append(out, fractions(x)...)
		}
	case map[string]any:
		for _, x := range v {
			out = append(out, fractions(x)...)
		}
	}
	return out
}

func TestRoundTrip(t *testing.T) {
	for _, dir := range []string{"schema/accept", "valid/accept"} {
		names, equal := folder(t, dir), 0
		for _, name := range names {
			t.Run(name, func(t *testing.T) {
				src := readFile(t, name)
				want := tree(t, src)
				if f := fractions(want); f != nil {
					t.Errorf("the file writes %q, and a whole number is written without a fraction here", f)
				}
				d, err := fromJSON(src)
				if err != nil {
					t.Fatal(err)
				}
				if got := encode(t, d); !reflect.DeepEqual(tree(t, got), want) {
					t.Fatalf("the file\n%s\ncomes back as\n%s", src, got)
				}
				equal++
			})
		}
		t.Logf("%s: %d files, %d of them equal after a round trip", dir, len(names), equal)
	}
}

// TestWholeNumberWithFraction shows what encoding/json does with a number the
// schema takes for an integer and Go does not.
func TestWholeNumberWithFraction(t *testing.T) {
	for _, number := range []string{"1.0", "1e0"} {
		_, err := fromJSON(entry(`{"triggers":[{"queue":{"from":"jobs","batch":` + number + `}}]}`))
		var wrong *json.UnmarshalTypeError
		if !errors.As(err, &wrong) || wrong.Value != "number "+number {
			t.Errorf("batch: %s gives %v, want a type error for that number", number, err)
		}
	}
}

// TestRejectedFiles requires that no fault of a rejected file is lost in the
// types, which would turn the file into one the schema accepts.
func TestRejectedFiles(t *testing.T) {
	names := folder(t, "schema/reject")
	undecoded, refused := 0, 0
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			d, err := fromJSON(readFile(t, name))
			if err != nil {
				undecoded++
				return
			}
			if check(t, d) == nil {
				t.Fatalf("decodes, and comes back as a document the schema accepts:\n%s", encode(t, d))
			}
			refused++
		})
	}
	t.Logf("%d files: %d do not decode, %d decode and are refused by the schema when encoded again", len(names), undecoded, refused)
}

// entry returns the smallest definition with its one entry, web, as given.
func entry(web string) []byte {
	return []byte(`{"caravan":"0.1","name":"shop","entries":{"web":` + web + `},"targets":{"local":{"runtime":"docker-compose"}}}`)
}

// smallest returns the smallest definition, built in Go.
func smallest() Definition {
	return Definition{
		Caravan: Version01,
		Name:    "shop",
		Entries: map[string]Entry{"web": {}},
		Targets: map[string]Target{"local": {Runtime: RuntimeDockerCompose}},
	}
}

func withEntry(e Entry) Definition {
	d := smallest()
	d.Entries["web"] = e
	return d
}

// TestStatedAndAbsent goes both ways for each pair: from JSON, where the two
// must decode to different values, and from a value built in Go.
func TestStatedAndAbsent(t *testing.T) {
	http := func(port *int) Entry { return Entry{Triggers: []Trigger{{HTTP: &HTTPTrigger{Port: port}}}} }
	queue := func(batch *int) Entry {
		return Entry{Triggers: []Trigger{{Queue: &QueueTrigger{From: "jobs", Batch: batch}}}}
	}
	const (
		trigger = "/entries/web/triggers/0"
		minimum = "minimum"
	)
	for _, tc := range []struct {
		name    string
		json    string
		built   Entry
		pointer string // where the schema refuses it, with the keyword
		keyword string
	}{
		{"port absent", `{"triggers":[{"http":{}}]}`, http(nil), "", ""},
		{"port 0", `{"triggers":[{"http":{"port":0}}]}`, http(new(0)), trigger + "/http/port", minimum},
		{"batch absent", `{"triggers":[{"queue":{"from":"jobs"}}]}`, queue(nil), "", ""},
		{"batch 0", `{"triggers":[{"queue":{"from":"jobs","batch":0}}]}`, queue(new(0)), trigger + "/queue/batch", minimum},
		{"singleton absent", `{}`, Entry{}, "", ""},
		{"singleton false", `{"singleton":false}`, Entry{Singleton: new(false)}, "", ""},
		{"path empty", `{"path":""}`, Entry{Path: new("")}, "/entries/web/path", "pattern"},
		{"uses empty", `{"uses":[]}`, Entry{Uses: []Use{}}, "", ""},
		{"triggers empty", `{"triggers":[]}`, Entry{Triggers: []Trigger{}}, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := entry(tc.json)
			d, err := fromJSON(src)
			if err != nil {
				t.Fatal(err)
			}
			built := withEntry(tc.built)
			if !reflect.DeepEqual(d, built) {
				t.Errorf("%s decodes to %+v, want %+v", tc.json, d.Entries["web"], tc.built)
			}
			if got := encode(t, built); !reflect.DeepEqual(tree(t, got), tree(t, src)) {
				t.Errorf("the built value encodes to\n%s\nwant\n%s", got, src)
			}
			requireFailure(t, check(t, built), tc.pointer, tc.keyword, "")
		})
	}
}

// TestStatedAndAbsentMaps covers a map, which only a target's entries tell
// apart in meaning.
func TestStatedAndAbsentMaps(t *testing.T) {
	for _, tc := range []struct {
		entries map[string]EntryPlacement
		want    string
	}{
		{nil, `{"runtime":"aws"}`},
		{map[string]EntryPlacement{}, `{"runtime":"aws","entries":{}}`},
	} {
		if got := string(encode(t, Target{Runtime: RuntimeAWS, Entries: tc.entries})); got != tc.want {
			t.Errorf("got %s, want %s", got, tc.want)
		}
		var back Target
		if err := json.Unmarshal([]byte(tc.want), &back); err != nil || (back.Entries == nil) != (tc.entries == nil) {
			t.Errorf("%s decodes to entries %#v, %v", tc.want, back.Entries, err)
		}
	}
}

// requireFailure requires one failure with the pointer, the keyword and the
// member given, or none when the keyword is empty.
func requireFailure(t *testing.T, got []structure.Failure, pointer, keyword, member string) {
	t.Helper()
	if keyword == "" {
		if got != nil {
			t.Errorf("the schema refuses the value: %+v", got)
		}
		return
	}
	if len(got) != 1 || got[0].Pointer != pointer || got[0].Keyword != keyword || got[0].Member != member {
		t.Errorf("the schema gives %+v, want one failure at %q for %s %s", got, pointer, keyword, member)
	}
}

func TestBuiltInGo(t *testing.T) {
	const (
		use      = "/entries/web/uses/0"
		trigger  = "/entries/web/triggers/0"
		override = "/targets/local/composition/db"
	)
	uses := func(u Use) Definition { return withEntry(Entry{Uses: []Use{u}}) }
	triggers := func(tr Trigger) Definition { return withEntry(Entry{Triggers: []Trigger{tr}}) }
	target := func(tg Target) Definition {
		d := smallest()
		d.Targets["local"] = tg
		return d
	}
	overrides := func(o CompositionOverride) Definition {
		return target(Target{Runtime: RuntimeAWS, Composition: map[string]CompositionOverride{"db": o}})
	}
	without := func(change func(*Definition)) Definition {
		d := smallest()
		change(&d)
		return d
	}
	grant := &Grant{Resource: "db", Access: AccessRead}

	for _, tc := range []struct {
		name                     string
		d                        Definition
		pointer, keyword, member string
	}{
		{"the smallest", smallest(), "", "", ""},
		{"use: an id", uses(Use{ID: "db"}), "", "", ""},
		{"use: a grant", uses(Use{Grant: grant}), "", "", ""},
		{"trigger: one kind", triggers(Trigger{Cron: &CronTrigger{Schedule: "0 0 * * *", Path: "/run"}}), "", "", ""},
		{"override: a composition", overrides(CompositionOverride{Composition: CompositionManaged}), "", "", ""},
		{"override: a detail", overrides(CompositionOverride{Detail: &OverrideDetail{Variant: new(VariantMySQL)}}), "", "", ""},

		{"no version", without(func(d *Definition) { d.Caravan = "" }), "/caravan", "const", ""},
		{"no name", without(func(d *Definition) { d.Name = "" }), "/name", "pattern", ""},
		{"nil entries", without(func(d *Definition) { d.Entries = nil }), "/entries", "type", ""},
		{"no entry", without(func(d *Definition) { d.Entries = map[string]Entry{} }), "/entries", "minProperties", ""},
		{"no runtime", target(Target{}), "/targets/local/runtime", "enum", ""},
		{"an unknown runtime", target(Target{Runtime: "other"}), "/targets/local/runtime", "enum", ""},
		{"use: neither form", uses(Use{}), use, "pattern", ""},
		{"use: both forms", uses(Use{ID: "db", Grant: grant}), use, "additionalProperties", "id"},
		{"use: an unknown access", uses(Use{Grant: &Grant{Resource: "db", Access: "own"}}), use + "/access", "enum", ""},
		{"trigger: no kind", triggers(Trigger{}), trigger, "oneOf", ""},
		{"trigger: two kinds", triggers(Trigger{HTTP: &HTTPTrigger{}, Queue: &QueueTrigger{From: "jobs"}}), trigger, "oneOf", ""},
		{"override: neither form", overrides(CompositionOverride{}), override, "enum", ""},
		{"override: both forms", overrides(CompositionOverride{Composition: CompositionLocal,
			Detail: &OverrideDetail{Mode: new(CompositionLocal)}}), override, "additionalProperties", "composition"},
		{"override: an empty detail", overrides(CompositionOverride{Detail: &OverrideDetail{}}), override, "minProperties", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requireFailure(t, check(t, tc.d), tc.pointer, tc.keyword, tc.member)
		})
	}
}

// TestBuiltWithoutWhatMustBeStated leaves out the members a cron trigger and a
// backend must have. They are written as empty texts, and the schema refuses
// each one.
func TestBuiltWithoutWhatMustBeStated(t *testing.T) {
	backend := smallest()
	backend.Targets["local"] = Target{Runtime: RuntimeAWS, Backend: &Backend{}}
	for _, tc := range []struct {
		name string
		d    Definition
		want []string
	}{
		{"cron trigger", withEntry(Entry{Triggers: []Trigger{{Cron: &CronTrigger{}}}}), []string{
			"/entries/web/triggers/0/cron/path pattern", "/entries/web/triggers/0/cron/schedule pattern"}},
		{"backend", backend, []string{
			"/targets/local/backend/bucket pattern", "/targets/local/backend/lock_table pattern"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			for _, f := range check(t, tc.d) {
				got = append(got, f.Pointer+" "+f.Keyword)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("the schema refuses %q, want %q", got, tc.want)
			}
		})
	}
}

// TestUnionsKeepTheirForm decodes each form and encodes it again.
func TestUnionsKeepTheirForm(t *testing.T) {
	for _, tc := range []struct {
		src  string
		into any
		want any
	}{
		{`"db"`, &Use{}, &Use{ID: "db"}},
		{`{"resource":"db","access":"read"}`, &Use{}, &Use{Grant: &Grant{Resource: "db", Access: AccessRead}}},
		{`{"http":{}}`, &Trigger{}, &Trigger{HTTP: &HTTPTrigger{}}},
		{`{"http":{},"queue":{"from":"jobs"}}`, &Trigger{}, &Trigger{HTTP: &HTTPTrigger{}, Queue: &QueueTrigger{From: "jobs"}}},
		{`"oss-local"`, &CompositionOverride{}, &CompositionOverride{Composition: CompositionLocal}},
		{`{"mode":"oss-local"}`, &CompositionOverride{}, &CompositionOverride{Detail: &OverrideDetail{Mode: new(CompositionLocal)}}},
	} {
		if err := json.Unmarshal([]byte(tc.src), tc.into); err != nil {
			t.Errorf("%s: %v", tc.src, err)
			continue
		}
		if !reflect.DeepEqual(tc.into, tc.want) {
			t.Errorf("%s decodes to %+v, want %+v", tc.src, tc.into, tc.want)
		}
		if got := string(encode(t, tc.into)); got != tc.src {
			t.Errorf("%s comes back as %s", tc.src, got)
		}
	}
}

// TestDecodingRefusesWhatItCannotHold uses json.Unmarshal, whose own settings
// would let an unknown member and a null pass.
func TestDecodingRefusesWhatItCannotHold(t *testing.T) {
	unknown := `json: unknown field "retry"`
	for _, tc := range []struct{ web, want string }{
		{`{"retry":1}`, unknown},
		{`{"uses":[{"resource":"db","access":"read","retry":1}]}`, unknown},
		{`{"triggers":[{"http":{},"retry":1}]}`, unknown},
		{`null`, errNull.Error()},
		{`{"uses":null}`, errNull.Error()},
		{`{"triggers":[{"http":null}]}`, errNull.Error()},
		{`{"triggers":[{"cron":{"schedule":"0 0 * * *","path":"/run","retry":1}}]}`, unknown},
		{`{"triggers":[{"cron":{"schedule":"0 0 * * *","path":null}}]}`, errNull.Error()},
	} {
		d := smallest()
		err := json.Unmarshal(entry(tc.web), &d)
		if err == nil || err.Error() != tc.want {
			t.Errorf("%s gives %v, want %s", tc.web, err, tc.want)
		}
		if !reflect.DeepEqual(d, smallest()) {
			t.Errorf("%s: the refused document changed the value", tc.web)
		}
	}
	for _, tc := range []struct{ backend, want string }{
		{`{"bucket":"state","lock_table":"locks","retry":1}`, unknown},
		{`{"bucket":"state","lock_table":"locks","key":null}`, errNull.Error()},
	} {
		src := `{"targets":{"cloud":{"runtime":"aws","backend":` + tc.backend + `}}}`
		if err := json.Unmarshal([]byte(src), &Definition{}); err == nil || err.Error() != tc.want {
			t.Errorf("%s gives %v, want %s", tc.backend, err, tc.want)
		}
	}
	for _, src := range []string{`null`, `[]`, `"x"`} {
		if err := json.Unmarshal([]byte(src), &Definition{}); err == nil {
			t.Errorf("%s decodes", src)
		}
	}
	for _, src := range []string{`null`, `5`, `["db"]`} {
		for _, into := range []any{&Use{}, &Trigger{}, &CompositionOverride{}} {
			if err := json.Unmarshal([]byte(src), into); err == nil {
				t.Errorf("%s decodes into %T", src, into)
			}
		}
	}
}
