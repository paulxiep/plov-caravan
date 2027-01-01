package structure

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// corpusCopy is a copy of the corpus for a test to change. Its coverage is the
// decoded coverage.json, written back before the copy is checked, on one line
// and then as respell, if set, changes that text.
type corpusCopy struct {
	t        *testing.T
	dir      string
	coverage map[string]any
	respell  func(text string) string
}

func copyCorpus(t *testing.T) *corpusCopy {
	t.Helper()
	c := &corpusCopy{t: t, dir: t.TempDir()}
	if err := os.CopyFS(c.dir, os.DirFS(corpusDir)); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(c.read("coverage.json")), &c.coverage); err != nil {
		t.Fatal(err)
	}
	return c
}

func (c *corpusCopy) check(s *Schema) []string {
	c.t.Helper()
	raw, err := json.Marshal(c.coverage)
	if err != nil {
		c.t.Fatal(err)
	}
	text := string(raw)
	if c.respell != nil {
		if text = c.respell(text); text == string(raw) {
			c.t.Fatal("the text of coverage.json did not change")
		}
	}
	c.write("coverage.json", text)
	return checkCorpus(c.dir, keysFile, s).problems
}

func (c *corpusCopy) read(name string) string {
	c.t.Helper()
	raw, err := os.ReadFile(filepath.Join(c.dir, name))
	if err != nil {
		c.t.Fatal(err)
	}
	return string(raw)
}

func (c *corpusCopy) write(name, content string) {
	c.t.Helper()
	file := filepath.Join(c.dir, name)
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		c.t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
		c.t.Fatal(err)
	}
}

func (c *corpusCopy) remove(name string) {
	c.t.Helper()
	if err := os.Remove(filepath.Join(c.dir, name)); err != nil {
		c.t.Fatal(err)
	}
}

func (c *corpusCopy) files() map[string]any { return c.coverage["files"].(map[string]any) }

// entry returns what coverage.json says of a file.
func (c *corpusCopy) entry(name string) map[string]any {
	c.t.Helper()
	e, ok := c.files()[name].(map[string]any)
	if !ok {
		c.t.Fatalf("coverage.json does not list %s", name)
	}
	return e
}

func (c *corpusCopy) row(key string) map[string]any {
	c.t.Helper()
	for _, r := range c.coverage["rows"].([]any) {
		if r := r.(map[string]any); r["key"] == key {
			return r
		}
	}
	c.t.Fatalf("no row %s", key)
	return nil
}

// edit replaces text in a file and gives coverage.json the new digest.
func (c *corpusCopy) edit(name, old, new string) {
	c.t.Helper()
	was := c.read(name)
	if strings.Count(was, old) != 1 {
		c.t.Fatalf("%s does not hold %q once", name, old)
	}
	c.write(name, strings.Replace(was, old, new, 1))
	c.entry(name)["sha256"] = digestOf(c.read(name))
}

// move moves a file and its entry in coverage.json.
func (c *corpusCopy) move(from, to string) {
	c.t.Helper()
	c.write(to, c.read(from))
	c.remove(from)
	c.files()[to] = c.entry(from)
	delete(c.files(), from)
}

// TestCorpusCheckNotices makes one change to a copy of the corpus at a time and
// requires the problems the change causes, and no others.
func TestCorpusCheckNotices(t *testing.T) {
	t.Parallel()
	const (
		port        = "schema/accept/trigger-http-port.json"
		portHighest = "schema/accept/trigger-http-port-highest.json"
		absolute    = "schema/reject/compose-absolute.json"
		driveLetter = "schema/reject/compose-drive-letter.json"
		cronUnknown = "schema/reject/cron-unknown-member.json"
		sizeLargest = "valid/accept/refused/volume-size-largest.json"
		cronPath    = "entries.*.triggers[].cron.path"
	)
	// A problem begins with its subject and holds the text.
	type problem struct{ subject, text string }
	s := definition(t)
	for _, tc := range []struct {
		name   string
		change func(c *corpusCopy)
		want   []problem
	}{
		{"nothing changed", func(*corpusCopy) {}, nil},

		{"coverage.json indented", func(c *corpusCopy) {
			c.respell = func(text string) string {
				var b bytes.Buffer
				if err := json.Indent(&b, []byte(text), "", "    "); err != nil {
					c.t.Fatal(err)
				}
				return b.String()
			}
		}, nil},
		{"a second value after coverage.json's", func(c *corpusCopy) {
			c.respell = func(text string) string { return text + "\n{}\n" }
		}, []problem{{"coverage.json", "has text after its JSON value"}}},
		{"a stray bracket after coverage.json's value", func(c *corpusCopy) {
			c.respell = func(text string) string { return text + "}" }
		}, []problem{{"coverage.json", "has text after its JSON value"}}},
		{"files written twice", func(c *corpusCopy) {
			c.respell = func(text string) string { return strings.Replace(text, `"files":{`, `"files":{},"files":{`, 1) }
		}, []problem{{"coverage.json", `the member "files" is written more than once, at /files`}}},
		{"a file listed twice", func(c *corpusCopy) {
			c.respell = func(text string) string {
				return strings.Replace(text, `"`+port+`":{`, `"`+port+`":{},"`+port+`":{`, 1)
			}
		}, []problem{{"coverage.json", `the member "` + port + `" is written more than once, at /files/schema~1accept~1trigger-http-port.json`}}},
		{"a member of a row written twice", func(c *corpusCopy) {
			c.respell = func(text string) string {
				return strings.Replace(text, `"key":"compose"`, `"key":"name","key":"compose"`, 1)
			}
		}, []problem{{"coverage.json", `the member "key" is written more than once, at /rows/1/key`}}},
		{"Files beside files", func(c *corpusCopy) {
			c.respell = func(text string) string {
				ghost := `{"shows":"nothing","sha256":"` + digestOf("") + `"}`
				return strings.Replace(text, `"files":{`, `"Files":{"schema/accept/ghost.json":`+ghost+`},"files":{`, 1)
			}
		}, []problem{
			{"coverage.json", `the member "Files", at /Files, is not in the letter case`},
			{"coverage.json", `the member "files" is written more than once, at /files, after "Files"`},
			{"schema/accept/ghost.json", "does not exist"},
		}},
		{"Files in place of files", func(c *corpusCopy) {
			c.respell = func(text string) string { return strings.Replace(text, `"files":{`, `"Files":{`, 1) }
		}, []problem{{"coverage.json", `the member "Files", at /Files, is not in the letter case`}}},
		{"KEY beside key in a row", func(c *corpusCopy) {
			c.respell = func(text string) string {
				return strings.Replace(text, `"key":"compose"`, `"KEY":"name","key":"compose"`, 1)
			}
		}, []problem{
			{"coverage.json", `the member "KEY", at /rows/1/KEY, is not in the letter case`},
			{"coverage.json", `the member "key" is written more than once, at /rows/1/key, after "KEY"`},
		}},
		{"Shows in place of shows", func(c *corpusCopy) {
			e := c.entry(port)
			e["Shows"] = e["shows"]
			delete(e, "shows")
		}, []problem{{"coverage.json", `the member "Shows", at /files/schema~1accept~1trigger-http-port.json/Shows, is not in the letter case`}}},
		{"a file listed twice in another letter case", func(c *corpusCopy) {
			c.respell = func(text string) string {
				return strings.Replace(text, `"`+port+`":{`, `"`+strings.ToUpper(port)+`":{},"`+port+`":{`, 1)
			}
		}, []problem{
			{"coverage.json", `the member "` + port + `" is written more than once, at /files/schema~1accept~1trigger-http-port.json, after "SCHEMA/`},
			{strings.ToUpper(port), "has no place in the corpus"},
			{strings.ToUpper(port), "does not say what it shows"},
			{strings.ToUpper(port), `gives "" for its SHA-256`},
			{strings.ToUpper(port), "does not exist"},
		}},
		{"an unknown member of a row", func(c *corpusCopy) {
			c.row(cronPath)["note"] = "any"
		}, []problem{{"corpus", `coverage.json: json: unknown field "note"`}}},

		{"an accepted file replaced by another", func(c *corpusCopy) {
			c.write(portHighest, c.read(port))
		}, []problem{{portHighest, "its content has changed"}, {port, "the same document as " + portHighest}}},
		{"a rejected file replaced by another", func(c *corpusCopy) {
			c.write(driveLetter, c.read(absolute))
		}, []problem{{driveLetter, "its content has changed"}, {driveLetter, "the same document as " + absolute}}},
		{"another boundary in a file", func(c *corpusCopy) {
			c.write(portHighest, strings.Replace(c.read(portHighest), "65535", "65534", 1))
		}, []problem{{portHighest, "its content has changed"}}},
		{"two files with one content and its digest", func(c *corpusCopy) {
			c.write(portHighest, c.read(port))
			c.entry(portHighest)["sha256"] = c.entry(port)["sha256"]
		}, []problem{{port, "the same document as " + portHighest}}},
		{"no digest", func(c *corpusCopy) {
			delete(c.entry(portHighest), "sha256")
		}, []problem{{portHighest, `gives "" for its SHA-256`}}},
		{"a digest in capitals", func(c *corpusCopy) {
			c.entry(portHighest)["sha256"] = strings.ToUpper(digestOf(c.read(portHighest)))
		}, []problem{{portHighest, "not 64 lower-case hexadecimal digits"}}},

		{"a row with the fault of the member beside it", func(c *corpusCopy) {
			c.row(cronPath)["reject"] = "schema/reject/cron-without-schedule.json"
		}, []problem{{"row " + cronPath, `cron-without-schedule.json is at "/entries/api/triggers/0/cron/schedule", which is neither`}}},
		{"a row with a fault of the object above", func(c *corpusCopy) {
			c.row(cronPath)["reject"] = "schema/reject/trigger-cron-string.json"
		}, []problem{{"row " + cronPath, `trigger-cron-string.json is at "/entries/api/triggers/0/cron", which is neither`}}},
		{"a row with no accepted file", func(c *corpusCopy) {
			c.row(cronPath)["accept"] = nil
		}, []problem{{"row " + cronPath, "names no accepted file"}}},
		{"a row with no rejected file", func(c *corpusCopy) {
			c.row(cronPath)["reject"] = nil
		}, []problem{{"row " + cronPath, "names no rejected file"}}},
		{"a row with an accepted file without the member", func(c *corpusCopy) {
			c.row(cronPath)["accept"] = port
		}, []problem{{"row " + cronPath, port + " does not state that member"}}},
		{"a row with its files exchanged", func(c *corpusCopy) {
			r := c.row(cronPath)
			r["accept"], r["reject"] = r["reject"], r["accept"]
		}, []problem{
			{"row " + cronPath, "cron-without-path.json is no file of schema/accept or valid/accept"},
			{"row " + cronPath, "trigger-cron.json is no file of schema/reject"},
		}},
		{"a row missing", func(c *corpusCopy) {
			c.coverage["rows"] = c.coverage["rows"].([]any)[1:]
		}, []problem{{"rows", "not the key paths, in order"}}},

		{"a file in a nested folder", func(c *corpusCopy) {
			c.move(portHighest, "schema/accept/nested/trigger-http-port-highest.json")
		}, []problem{{"schema/accept/nested/trigger-http-port-highest.json", "has no place in the corpus"}}},
		{"a file directly in valid/accept", func(c *corpusCopy) {
			c.move(sizeLargest, "valid/accept/volume-size-largest.json")
		}, []problem{{"valid/accept/volume-size-largest.json", "has no place in the corpus"}}},
		{"a file in an unknown folder of valid/accept", func(c *corpusCopy) {
			c.move(sizeLargest, "valid/accept/other/volume-size-largest.json")
		}, []problem{{"valid/accept/other/volume-size-largest.json", "has no place in the corpus"}}},
		{"a file in another known folder of valid/accept", func(c *corpusCopy) {
			c.move(sizeLargest, "valid/accept/mixed/volume-size-largest.json")
		}, nil},
		{"an unlisted file in a fourth folder", func(c *corpusCopy) {
			c.write("schema/other/extra.json", "{}\n")
		}, []problem{{"schema/other/extra.json", "has no place in the corpus"}, {"schema/other/extra.json", "is not listed"}}},
		{"an unlisted file", func(c *corpusCopy) {
			c.write("schema/accept/extra.json", c.read(port))
		}, []problem{{"schema/accept/extra.json", "is not listed"}}},
		{"a listed file deleted", func(c *corpusCopy) {
			c.remove(portHighest)
		}, []problem{{portHighest, "does not exist"}}},
		{"a file that shows nothing", func(c *corpusCopy) {
			delete(c.entry(portHighest), "shows")
		}, []problem{{portHighest, "does not say what it shows"}}},

		{"an accepted file made invalid", func(c *corpusCopy) {
			c.edit(portHighest, "65535", "65536")
		}, []problem{{portHighest, "is refused: {Pointer:/entries/processing/triggers/0/http/port Keyword:maximum"}}},
		{"a file of valid/accept made invalid", func(c *corpusCopy) {
			c.edit(sizeLargest, `"caravan": "0.1"`, `"caravan": 0.1`)
		}, []problem{{sizeLargest, "is refused: {Pointer:/caravan Keyword:type"}}},
		{"a rejected file made valid", func(c *corpusCopy) {
			c.edit(cronUnknown, `"method"`, `"timezone"`)
		}, []problem{{cronUnknown, "is accepted"}}},
		{"a rejected file with a second fault", func(c *corpusCopy) {
			c.edit(driveLetter, `"caravan": "0.1"`, `"caravan": 0.1`)
		}, []problem{{driveLetter, "has 2 faults"}, {driveLetter, `the schema gives place "/caravan", keyword "type"`}}},
		{"another place for a fault", func(c *corpusCopy) {
			c.entry(driveLetter)["at"] = "/name"
		}, []problem{{driveLetter, `gives its fault as place "/name", keyword "pattern", member ""; the schema gives place "/compose", keyword "pattern"`}}},
		{"another keyword for a fault", func(c *corpusCopy) {
			c.entry(driveLetter)["keyword"] = "type"
		}, []problem{{driveLetter, `gives its fault as place "/compose", keyword "type", member ""; the schema gives place "/compose", keyword "pattern"`}}},
		{"another member for a fault", func(c *corpusCopy) {
			c.entry(cronUnknown)["member"] = "path"
		}, []problem{{cronUnknown, `keyword "additionalProperties", member "path"; the schema gives place "/entries/api/triggers/0/cron", keyword "additionalProperties", member "method"`}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := copyCorpus(t)
			tc.change(c)
			got := c.check(s)
			for _, w := range tc.want {
				i := slices.IndexFunc(got, func(p string) bool {
					return strings.HasPrefix(p, w.subject+": ") && strings.Contains(p, w.text)
				})
				if i < 0 {
					t.Errorf("no problem of %s that says %q", w.subject, w.text)
					continue
				}
				got = slices.Delete(got, i, i+1)
			}
			for _, p := range got {
				t.Errorf("unexpected: %s", p)
			}
		})
	}
}

func TestKeyPaths(t *testing.T) {
	const doc = `{"a":{"x":{},"y":{"b":[{"c":1},{"d":null}]}}}`
	for key, want := range map[string]bool{
		"a": true, "a.*": true, "a.*.b": true, "a.*.b[].c": true, "a.*.b[].d": true,
		"b": false, "a.b": false, "a.*.c": false, "a.*.b[].e": false, "a[]": false, "a.*.b.*": false, "a.*.b[].c.*": false,
	} {
		if got := states(decode(t, doc), steps(key)); got != want {
			t.Errorf("%s holds %s: %t, want %t", doc, key, got, want)
		}
	}
	for pointer, want := range map[string]bool{
		"/a/x/b/0/c": true, "/a/x/b/0/c/d": true, "/a/x~1y/b/0/c": true,
		"": false, "/a/x/b": false, "/a/x/b/0": false, "/a/x/b/0/d": false,
		"/a/x/b/y/c": false, "/a/x/b/-1/c": false, "/b/x/b/0/c": false,
	} {
		if got := onPath(pointer, steps("a.*.b[].c")); got != want {
			t.Errorf("%q on the path a.*.b[].c: %t, want %t", pointer, got, want)
		}
	}
	if onPath("", steps("a")) || !onPath("/a~1b~01", []string{"a/b~1"}) {
		t.Error("the whole document is no member of itself, and a name is compared without its escapes")
	}

	for _, tc := range []struct {
		at, keyword, member, place string
	}{
		{"", "required", "a", "/a"},
		{"/a/x", "required", "b", "/a/x/b"},
		{"/a", "additionalProperties", "x/y~1", "/a/x~1y~01"},
		{"/a/x", "type", "", "/a/x"},
	} {
		f := listed{At: &tc.at, Keyword: tc.keyword, Member: tc.member}
		if got := f.faultPlace(); got != tc.place {
			t.Errorf("%s at %q of member %q: place %q, want %q", tc.keyword, tc.at, tc.member, got, tc.place)
		}
	}
}
