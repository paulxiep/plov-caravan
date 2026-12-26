package structure

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// decode keeps each number as json.Number, as Check asks: the validator's own
// reader sets UseNumber.
func decode(t *testing.T, src string) any {
	t.Helper()
	v, err := jsonschema.UnmarshalJSON(strings.NewReader(src))
	if err != nil {
		t.Fatalf("%s: %v", src, err)
	}
	return v
}

func definition(t *testing.T) *Schema {
	t.Helper()
	s, err := Definition()
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// counter counts the documents asked of a loader and those it gave.
type counter struct {
	inner        jsonschema.URLLoader
	asked, given int
}

func (c *counter) Load(url string) (any, error) {
	c.asked++
	v, err := c.inner.Load(url)
	if err == nil {
		c.given++
	}
	return v, err
}

// TestCompileLoadsNothing refers a schema to a file that exists and is a
// valid schema, which the validator's own loader would open: were that loader
// in place, Compile would succeed and the test would fail.
func TestCompileLoadsNothing(t *testing.T) {
	file := filepath.Join(t.TempDir(), "other.json")
	if err := os.WriteFile(file, []byte(`{"type":"string"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.ToSlash(file)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path // a Windows path begins with its drive
	}
	fileURL := "file://" + path

	const head = `{"$schema":"https://json-schema.org/draft/2020-12/schema",`
	for _, tc := range []struct{ name, schema, url string }{
		{"a file", head + `"$ref":"` + fileURL + `"}`, fileURL},
		{"an address", head + `"$ref":"https://example.invalid/x.json"}`, "https://example.invalid/x.json"},
		{"a relative address", head + `"$id":"https://example.invalid/a/b.json","$ref":"x.json"}`, "https://example.invalid/a/x.json"},
		{"a definition in use", head + `"$ref":"#/$defs/a","$defs":{"a":{"$ref":"https://example.invalid/x.json"}}}`, "https://example.invalid/x.json"},
		{"an unknown meta-schema", `{"$schema":"https://example.invalid/meta.json"}`, "https://example.invalid/meta.json"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := Compile([]byte(tc.schema))
			var refused *LoadRefusedError
			if s != nil || !errors.As(err, &refused) {
				t.Fatalf("Compile gives %v, %v; want a refused load", s, err)
			}
			if !slices.Equal(refused.URLs, []string{tc.url}) {
				t.Errorf("refused %q, want %q", refused.URLs, tc.url)
			}

			c := &counter{inner: &refuser{}}
			if _, err := compile([]byte(tc.schema), c); err == nil {
				t.Error("the schema compiles with a loader that refuses")
			}
			if c.asked == 0 || c.given != 0 {
				t.Errorf("%d documents asked for and %d loaded, want at least one asked for and none loaded", c.asked, c.given)
			}
		})
	}

	// The control: the same count sees a load when the loader opens files.
	c := &counter{inner: jsonschema.FileLoader{}}
	if _, err := compile([]byte(head+`"$ref":"`+fileURL+`"}`), c); err != nil || c.given != 1 {
		t.Errorf("with a loader that opens files: %v, %d documents loaded, want none and 1", err, c.given)
	}
}

func TestCompileRefusesWhatIsNoSchema(t *testing.T) {
	for _, src := range []string{``, `{`, `{} {}`, `{"type":5}`, `{"pattern":"("}`, `{"$ref":"#/$defs/absent"}`} {
		if s, err := Compile([]byte(src)); err == nil || s != nil {
			t.Errorf("%q compiles", src)
		}
	}
}

const smallest = `{"caravan":"0.1","name":"shop","entries":{"web":{}},"targets":{"local":{"runtime":"docker-compose"}}}`

func TestSmallestDefinition(t *testing.T) {
	if got := definition(t).Check(decode(t, smallest)); got != nil {
		t.Errorf("the smallest definition is refused: %+v", got)
	}
}

// with returns the smallest definition with members added or replaced.
func with(t *testing.T, members string) any {
	t.Helper()
	v := decode(t, smallest).(map[string]any)
	for k, x := range decode(t, "{"+members+"}").(map[string]any) {
		v[k] = x
	}
	return v
}

func TestFailures(t *testing.T) {
	triggers := func(s string) string { return `"entries":{"web":{"triggers":[` + s + `]}}` }
	uses := func(s string) string { return `"entries":{"web":{"uses":[` + s + `]}}` }
	override := func(s string) string {
		return `"targets":{"local":{"runtime":"aws","composition":{"db":` + s + `}}}`
	}
	const (
		trigger  = "/entries/web/triggers/0"
		use      = "/entries/web/uses/0"
		db       = "/targets/local/composition/db"
		id       = "^[a-z][a-z0-9_-]{0,62}$"
		oneOfTr  = "#/$defs/trigger/oneOf"
		oneOfUse = "#/$defs/use/oneOf"
		oneOfDB  = "#/$defs/compositionOverride/oneOf"
	)
	kinds := []string{"cron", "http", "queue"}
	modes := []string{"oss-local", "cloud-managed"}

	for _, tc := range []struct {
		name, members string
		want          []Failure
	}{
		{"an unknown member", `"nmae":"x"`,
			[]Failure{{"", "additionalProperties", "#/additionalProperties", "nmae", nil}}},
		{"two missing members", `"targets":{"local":{"runtime":"aws","backend":{}}}`, []Failure{
			{"/targets/local/backend", "required", "#/$defs/backend/required", "bucket", nil},
			{"/targets/local/backend", "required", "#/$defs/backend/required", "lock_table", nil}}},
		{"a wrong type", `"entries":{"web":null}`,
			[]Failure{{"/entries/web", "type", "#/$defs/entry/type", "", []string{"object"}}}},
		{"a wrong constant", `"caravan":"0.2"`,
			[]Failure{{"/caravan", "const", "#/properties/caravan/const", "", []string{"0.1"}}}},
		{"an unlisted value", `"resources":{"db":{"type":"stream"}}`,
			[]Failure{{"/resources/db/type", "enum", "#/$defs/resource/properties/type/enum", "",
				[]string{"db.sql", "queue", "bucket", "cache", "kv", "search", "volume"}}}},
		{"a pattern, below a reference", `"default_target":"A"`,
			[]Failure{{"/default_target", "pattern", "#/$defs/id/pattern", "", []string{id}}}},
		{"a name too long", `"name":"a` + strings.Repeat("b", 40) + `"`,
			[]Failure{{"/name", "maxLength", "#/properties/name/maxLength", "", []string{"40"}}}},
		{"an empty map", `"targets":{}`,
			[]Failure{{"/targets", "minProperties", "#/properties/targets/minProperties", "", []string{"1"}}}},
		{"a number too small", triggers(`{"queue":{"from":"q","batch":0}}`),
			[]Failure{{trigger + "/queue/batch", "minimum", "#/$defs/queueTrigger/properties/batch/minimum", "", []string{"1"}}}},
		{"a number too large", triggers(`{"queue":{"from":"q","batch":101}}`),
			[]Failure{{trigger + "/queue/batch", "maximum", "#/$defs/queueTrigger/properties/batch/maximum", "", []string{"100"}}}},
		{"a number no integer can hold", triggers(`{"queue":{"from":"q","batch":1e999999999}}`),
			[]Failure{{trigger + "/queue/batch", "type", "#/$defs/queueTrigger/properties/batch/type", "", []string{"integer"}}}},
		{"a volume without its size", `"resources":{"data":{"type":"volume"}}`,
			[]Failure{{"/resources/data", "required", "#/$defs/resource/then/required", "size_gib", nil}}},
		{"a store secret without its entry", `"secrets":{"key":{"from":"store"}}`,
			[]Failure{{"/secrets/key", "required", "#/$defs/secret/then/required", "id", nil}}},
		{"a pointer that needs escapes", `"a/b~c":1,"entries":{"a/b~c":{}}`, []Failure{
			{"", "additionalProperties", "#/additionalProperties", "a/b~c", nil},
			{"/entries", "additionalProperties", "#/properties/entries/additionalProperties", "a/b~c", nil}}},

		{"use: the id is meant", uses(`"A"`),
			[]Failure{{use, "pattern", "#/$defs/id/pattern", "", []string{id}}}},
		{"use: the object is meant", uses(`{"resource":"db"}`),
			[]Failure{{use, "required", oneOfUse + "/1/required", "access", nil}}},
		{"use: neither", uses(`5`),
			[]Failure{{use, "type", oneOfUse, "", []string{"object", "string"}}}},

		{"trigger: one kind, wrong within", triggers(`{"cron":{"schedule":"0 0 * * *","path":"x"}}`),
			[]Failure{{trigger + "/cron/path", "pattern", "#/$defs/cronTrigger/properties/path/pattern", "", []string{"^/"}}}},
		{"trigger: one kind and an unknown member", triggers(`{"http":{},"retry":1}`),
			[]Failure{{trigger, "additionalProperties", oneOfTr + "/0/additionalProperties", "retry", nil}}},
		{"trigger: none", triggers(`{}`),
			[]Failure{{trigger, "oneOf", oneOfTr, "", kinds}}},
		{"trigger: an unknown kind", triggers(`{"stream":{}}`),
			[]Failure{{trigger, "additionalProperties", oneOfTr, "stream", kinds}}},
		{"trigger: two kinds", triggers(`{"http":{},"queue":{"from":"q"}}`),
			[]Failure{{trigger, "oneOf", oneOfTr, "", kinds}}},
		{"trigger: every kind and an unknown one", triggers(`{"http":{},"queue":{},"cron":{},"stream":{}}`), []Failure{
			{trigger, "additionalProperties", oneOfTr, "stream", kinds},
			{trigger, "oneOf", oneOfTr, "", kinds}}},
		{"trigger: no object", triggers(`"http"`),
			[]Failure{{trigger, "type", oneOfTr, "", []string{"object"}}}},

		{"override: the mode is meant", override(`"by-id"`),
			[]Failure{{db, "enum", "#/$defs/composition/enum", "", modes}}},
		{"override: a wrong mode in the object", override(`{"mode":"by-id"}`),
			[]Failure{{db + "/mode", "enum", "#/$defs/composition/enum", "", modes}}},
		{"override: an object that states nothing", override(`{}`),
			[]Failure{{db, "minProperties", oneOfDB + "/1/minProperties", "", []string{"1"}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := definition(t).Check(with(t, tc.members)); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got\n%+v\nwant\n%+v", got, tc.want)
			}
		})
	}
}

// TestSeveralFaults repeats one check, because the validator reads maps in a
// random order.
func TestSeveralFaults(t *testing.T) {
	v := decode(t, `{
		"caravan": "0.1", "name": "Shop", "colour": 1, "aim": 2,
		"entries": {"web": {"uses": ["db", 5, {"resource": "B", "access": "own"}], "port": 80}, "job": {"singleton": "yes"}},
		"resources": {"data": {"type": "volume", "retension": "4d"}},
		"targets": {"local": {}}
	}`)
	want := []string{
		" additionalProperties aim",
		" additionalProperties colour",
		"/entries/job/singleton type ",
		"/entries/web additionalProperties port",
		"/entries/web/uses/1 type ",
		"/entries/web/uses/2/access enum ",
		"/entries/web/uses/2/resource pattern ",
		"/name pattern ",
		"/resources/data additionalProperties retension",
		"/resources/data required size_gib",
		"/targets/local required runtime",
	}
	for range 100 {
		var got []string
		for _, f := range definition(t).Check(v) {
			got = append(got, f.Pointer+" "+f.Keyword+" "+f.Member)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
	}
}

// TestRefusalWithoutDetail covers what the definition's schema never gives: a
// schema that refuses everything, a value several alternatives accept, and a
// value that is not JSON.
func TestRefusalWithoutDetail(t *testing.T) {
	for _, tc := range []struct {
		name, schema string
		value        any
		want         []Failure
	}{
		{"nothing is accepted", `false`, "x", []Failure{{Location: "#"}}},
		{"two alternatives accept", `{"oneOf":[{"type":"string"},{"maxLength":3}]}`, "x",
			[]Failure{{Keyword: "oneOf", Location: "#/oneOf"}}},
		{"no JSON value", `{"type":"string"}`, struct{}{}, []Failure{{Keyword: "type", Location: "#/type"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := Compile([]byte(tc.schema))
			if err != nil {
				t.Fatal(err)
			}
			if got := s.Check(tc.value); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestPaths(t *testing.T) {
	for p, ok := range map[string]bool{
		".": true, "a": true, "app": true, "./app": true, "../lib": true, "app/": true, "services/api": true,
		".cache": true, "1:x": true, "app/a:b": true, "caf\u00e9/b": true,
		"": false, "/": false, "/app": false, "C:": false, "c:/app": false, "C:app": false,
		`\app`: false, `a\b`: false, `app\`: false, `a/b\c`: false,
	} {
		v := with(t, "").(map[string]any)
		v["output_dir"] = p
		if got := definition(t).Check(v); (got == nil) != ok {
			t.Errorf("%q: accepted %t, want %t", p, got == nil, ok)
		}
	}
}

// TestNumbersKeepTheirDigits judges one document twice. Decoded without
// UseNumber, its fraction is lost and the schema accepts the number as an
// integer.
func TestNumbersKeepTheirDigits(t *testing.T) {
	src := strings.Replace(smallest, `"web":{}`,
		`"web":{"triggers":[{"queue":{"from":"jobs","batch":1.00000000000000000000001}}]}`, 1)
	want := []Failure{{"/entries/web/triggers/0/queue/batch", "type", "#/$defs/queueTrigger/properties/batch/type",
		"", []string{"integer"}}}
	if got := definition(t).Check(decode(t, src)); !reflect.DeepEqual(got, want) {
		t.Errorf("with the number as json.Number: got %+v, want %+v", got, want)
	}
	var rounded any
	if err := json.Unmarshal([]byte(src), &rounded); err != nil {
		t.Fatal(err)
	}
	if got := definition(t).Check(rounded); got != nil {
		t.Errorf("with the number as float64, which is 1: got %+v, want none", got)
	}
}

func TestTexts(t *testing.T) {
	for text, ok := range map[string]bool{
		"16": true, " ": true, "caf\u00e9 au lait": true,
		"": false, "\n": false, "a\n": false, "a\nb": false, "a\r": false,
	} {
		v := with(t, `"targets":{"cloud":{"runtime":"aws"}}`).(map[string]any)
		v["targets"].(map[string]any)["cloud"].(map[string]any)["region"] = text
		if got := definition(t).Check(v); (got == nil) != ok {
			t.Errorf("%q: accepted %t, want %t", text, got == nil, ok)
		}
	}
}
