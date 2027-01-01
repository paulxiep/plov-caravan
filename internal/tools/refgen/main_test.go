package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/fate"
	"github.com/paulxiep/caravan/schema"
)

const committed = "../../../docs/" + outputName

// generate runs the command into an empty directory and returns the one file it wrote.
func generate(t *testing.T) []byte {
	t.Helper()
	dir := t.TempDir()
	var stderr bytes.Buffer
	if status := run([]string{dir}, &stderr); status != 0 {
		t.Fatalf("status %d: %s", status, &stderr)
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0].Name() != outputName {
		t.Fatalf("wrote %v, want %s alone", files, outputName)
	}
	data, err := os.ReadFile(filepath.Join(dir, outputName))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestCommittedReferenceIsCurrent(t *testing.T) {
	got := generate(t)
	want, err := os.ReadFile(committed)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(got, want) {
		return
	}
	g, w := strings.Split(string(got), "\n"), strings.Split(string(want), "\n")
	line := 0
	for line < len(g)-1 && line < len(w)-1 && g[line] == w[line] {
		line++
	}
	t.Errorf("docs/%s is not what is generated; run: %s\nfirst difference in line %d\n generated: %q\n committed: %q",
		outputName, command, line+1, g[line], w[line])
}

func TestTwoRunsGiveTheSameBytes(t *testing.T) {
	first := generate(t)
	for range 20 { // the order of a map differs from one loop to the next
		if !bytes.Equal(first, generate(t)) {
			t.Fatal("the bytes differ between runs")
		}
	}
	if bytes.ContainsRune(first, '\r') {
		t.Error("the file has a CR")
	}
}

// escape matches a backslash before a punctuation mark, which markdown does not show.
var escape = regexp.MustCompile("\\\\([\\\\`*_{}\\[\\]<|])")

// section returns what stands under a heading of the second level, as a reader sees it.
func section(t *testing.T, doc []byte, title string) string {
	t.Helper()
	_, after, found := strings.Cut(string(doc), "\n## "+title+"\n")
	if !found {
		t.Fatalf("no section %q", title)
	}
	body, _, _ := strings.Cut(after, "\n## ")
	return body
}

func unescaped(s string) string { return escape.ReplaceAllString(s, "$1") }

// The list of key paths is kept by hand beside the schema.
func TestEveryKeyHasOneRow(t *testing.T) {
	keys := section(t, generate(t), "Keys")
	list, err := os.ReadFile("../../../schema/testdata/definition-keys.txt")
	if err != nil {
		t.Fatal(err)
	}
	paths := strings.Fields(string(list))
	for _, path := range paths {
		if n := strings.Count(keys, "\n| `"+path+"` |"); n != 1 {
			t.Errorf("the key %s has %d rows", path, n)
		}
	}
	rows := regexp.MustCompile("(?m)^\\| `[a-z]").FindAllString(keys, -1)
	if len(rows) != len(paths) {
		t.Errorf("%d rows of keys, %d paths in the list", len(rows), len(paths))
	}
}

func TestEveryCodeIsInItsArea(t *testing.T) {
	codes := section(t, generate(t), "Diagnostic codes")
	for _, c := range diag.Codes() {
		_, after, found := strings.Cut(codes, "\n### Area `"+c.Area()+"`\n")
		if !found {
			t.Fatalf("no area %s", c.Area())
		}
		area, _, _ := strings.Cut(after, "\n### ")
		meaning := c.Meaning()
		if c.Reserved() {
			meaning = "**Reserved.** " + meaning
		}
		row := "| `" + c.String() + "` | " + c.Severity().String() + " | " + meaning + " |"
		if !strings.Contains(unescaped(area), row) {
			t.Errorf("no row %q", row)
		}
	}
}

func TestEveryRowOfTheEarlierFormatIsToldOnce(t *testing.T) {
	earlier := unescaped(section(t, generate(t), "From a file without a version"))
	var lines []string
	for _, line := range strings.Split(earlier, "\n") {
		if strings.HasPrefix(line, "| ") && strings.Contains(line, "`fate.") {
			lines = append(lines, line)
		}
	}
	rows := fate.Rows()
	if len(lines) != len(rows) {
		t.Fatalf("%d lines for %d rows", len(lines), len(rows))
	}
	seen := map[string]string{}
	for i, r := range rows {
		line := lines[i]
		for _, part := range []string{r.When, r.Rule, "| `" + r.Code.String() + "` |"} {
			if !strings.Contains(line, part) {
				t.Errorf("row %s: %q is not in %q", r.ID, part, line)
			}
		}
		// The last part of the place is a key, and it ends the first cell.
		key := r.Place[strings.LastIndex(r.Place, "/")+1:]
		if first := strings.Split(line, " | ")[0]; key != "" && key != "*" && !strings.HasSuffix(first, key+"`") && !strings.HasSuffix(first, key+"[]`") {
			t.Errorf("row %s: the place %q is not told by %q", r.ID, r.Place, first)
		}
		if other, ok := seen[line]; ok {
			t.Errorf("the rows %s and %s read the same", other, r.ID)
		}
		seen[line] = r.ID
	}
}

// The names are read from the file itself, without the types that the generator reads it into.
func TestEverySettingNameIsTold(t *testing.T) {
	settings := section(t, generate(t), "Settings a process receives")
	var table any
	if err := json.Unmarshal(schema.Settings(), &table); err != nil {
		t.Fatal(err)
	}
	var names []string
	var walk func(any)
	walk = func(v any) {
		switch v := v.(type) {
		case map[string]any:
			for key, one := range v {
				if name, ok := one.(string); ok && key == "setting" {
					names = append(names, name)
				}
				walk(one)
			}
		case []any:
			for _, one := range v {
				walk(one)
			}
		}
	}
	walk(table)
	if len(names) < 10 {
		t.Fatalf("only %d names were read from the table", len(names))
	}
	for _, name := range names {
		if !strings.Contains(settings, "| `"+name+"` |") {
			t.Errorf("the setting %s is not told", name)
		}
	}
}

// Written from the format, not from the tables.
func TestTheTablesReadAsTheFormatSays(t *testing.T) {
	doc := string(generate(t))
	for _, line := range []string{
		"| `db.sql` | `postgres`, `mysql` (no target runs it yet) | takes none | `database`, `extensions`, `version` |",
		"| `queue` | `redis-streams`, `rabbitmq`; names the local engine only | `producer`, `consumer` | `retention`, `max_message_bytes` |",
		"| `volume` | none to name | `mount` | `size_gib` |",
		"| `docker-compose` | `container`, `external` | `inproc`, `container`, `external` |",
		"| `rust` | yes | yes | yes |",
		"| `python` | no | yes | yes |",
		"| `queue` | created by Caravan | `sqs` | `url`: from the resource |",
		"| `oss-local` | `aws` | refused: the target runs no local engine |",
		"| `cloud-managed` | `docker-compose` with `creds_passthrough` | created by Caravan |",
		"| `cloud-managed` | `docker-compose` without `creds_passthrough` | supplied by whoever runs the target |",
		"| `resources.*.size_gib` | when `type` is `volume` |",
		"| `target.local-engine` | `aws` | — |",
		"No target provides these types yet: `kv`, `volume`.",
		"| 1 | the target's `composition.<id>`, as a word or as its `mode` |",
		"| 2 | the `composition` of the resource | the `variant` of the resource |",
		"| `region` | `aws`; `docker-compose` with `creds_passthrough`; `docker-compose` with a `backend` |",
		"| `backend` | `aws`; `docker-compose` with `creds_passthrough`.",
		"| `target.state-backend-required` | `aws`; `docker-compose` with `creds_passthrough` | — |",
		"| `target.resource-property` | any | — | a resource, used or not, has `version`, `extensions` with at least one item, `retention`, `max_message_bytes` or `public_read: true`; or its engine on the target is one that no target runs: `mysql` |",
	} {
		if !strings.Contains(doc, "\n"+line) {
			t.Errorf("no line %q", line)
		}
	}
}

func TestWhatCannotBeRenderedIsAnError(t *testing.T) {
	const described = `"description":"d",`
	schemaWith := func(key, defs string) []byte {
		return []byte(`{"type":"object","properties":{"a":` + key + `},"$defs":{` + defs + `}}`)
	}
	if _, _, err := walkSchema(schemaWith(`{`+described+`"type":"boolean"}`, "")); err != nil {
		t.Fatalf("the plain schema: %v", err)
	}
	for name, c := range map[string]struct{ schema, want string }{
		"keyword":        {string(schemaWith(`{`+described+`"type":"string","format":"uri"}`, "")), `keyword "format"`},
		"keyword of def": {string(schemaWith(`{"$ref":"#/$defs/b"}`, `"b":{`+described+`"type":"array","uniqueItems":true}`)), `keyword "uniqueItems"`},
		"type":           {string(schemaWith(`{`+described+`"type":"null"}`, "")), "does not render"},
		"unused def":     {string(schemaWith(`{`+described+`"type":"boolean"}`, `"b":{"type":"string"}`)), `definition "b"`},
		"no description": {string(schemaWith(`{"type":"boolean"}`, "")), "no description"},
		"other if": {string(schemaWith(`{`+described+`"type":"object","if":{"required":["x"]},"then":{"required":["y"]}}`, "")),
			"does not render"},
		"more in if": {string(schemaWith(`{`+described+`"type":"object","if":{"required":["x"],"properties":{"x":{"const":"v","type":"string"}}},"then":{"required":["y"],"properties":{"y":true}}}`, "")),
			"does not render"},
		"more in then": {string(schemaWith(`{`+described+`"type":"object","if":{"required":["x"],"properties":{"x":{"const":"v"}}},"then":{"required":["y"],"properties":{"y":{"minLength":2}}}}`, "")),
			"does not render"},
		"another key in then": {string(schemaWith(`{`+described+`"type":"object","if":{"required":["x"],"properties":{"x":{"const":"v"}}},"then":{"required":["y"],"properties":{"y":true,"z":true}}}`, "")),
			"does not render"},
	} {
		_, _, err := walkSchema([]byte(c.schema))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: error %v, want one with %q", name, err, c.want)
		}
	}
	if _, err := reference(schema.Definition(), []byte(`{"types":{"queue":{"fresh":1}}}`)); err == nil {
		t.Error("a new member of the table of setting names was left out without an error")
	}
}

func TestUsage(t *testing.T) {
	for _, args := range [][]string{nil, {"a", "b"}, {filepath.Join(t.TempDir(), "missing")}} {
		var stderr bytes.Buffer
		if status := run(args, &stderr); status != 2 || stderr.Len() == 0 {
			t.Errorf("%v: status %d, %q", args, status, &stderr)
		}
	}
}
