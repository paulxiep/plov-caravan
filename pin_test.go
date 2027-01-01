package caravan_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

// What version 0.1 of the definition means is held in files: the two schemas, the fixtures, what must be found in each,
// and the compose files and source trees they are judged with. The list has the SHA-256 of each, so that none can change
// without a change of the list, which says that the meaning changed.
const pinnedList = "testdata/definition-0.1.sha256"

const pinnedMeaning = "what version 0.1 means has changed; a later version is added beside it, " +
	"and the list is edited only when the change is meant"

var pinnedLine = regexp.MustCompile(`^([0-9a-f]{64})  (\S.*)$`)

// pinnedPaths returns the files that the list must have, in order.
func pinnedPaths(tree fs.FS) ([]string, error) {
	paths := map[string]bool{"schema/definition.json": true, "schema/settings.json": true}
	// below adds the files below a folder whose names end in the suffix, and returns them.
	below := func(dir, suffix string) ([]string, error) {
		var found []string
		err := fs.WalkDir(tree, dir, func(name string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() && strings.HasSuffix(name, suffix) {
				found = append(found, name)
				paths[name] = true
			}
			return err
		})
		return found, err
	}
	if _, err := below("testdata/definition", ".json"); err != nil {
		return nil, err
	}
	// It describes the fixtures and is judged by nothing.
	delete(paths, "testdata/definition/coverage.json")
	expectations, err := below("testdata/expectations", ".json")
	if err != nil {
		return nil, err
	}
	for _, name := range expectations {
		data, err := fs.ReadFile(tree, name)
		if err != nil {
			return nil, err
		}
		var file struct {
			Contexts []struct{ Compose, Source string }
		}
		if err := json.Unmarshal(data, &file); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		for _, c := range file.Contexts {
			if c.Compose != "" {
				paths[path.Join("testdata/compose", c.Compose)] = true
			}
			if c.Source != "" {
				if _, err := below(path.Join("testdata/source", c.Source), ""); err != nil {
					return nil, fmt.Errorf("%s: %w", name, err)
				}
			}
		}
	}
	return slices.Sorted(maps.Keys(paths)), nil
}

// pinFaults compares the files of a tree with the text of the list, in the format of sha256sum, and returns what is
// wrong: each fault names its file and ends with the line that would be right.
func pinFaults(tree fs.FS, list string) []string {
	want, err := pinnedPaths(tree)
	if err != nil {
		return []string{err.Error()}
	}
	right := map[string]string{} // the line of each file
	var faults []string
	for _, name := range want {
		data, err := fs.ReadFile(tree, name)
		if err != nil {
			faults = append(faults, fmt.Sprintf("%s: no such file, and it belongs to the version: %v", name, err))
			continue
		}
		right[name] = fmt.Sprintf("%x  %s", sha256.Sum256(data), name)
	}

	text, whole := strings.CutSuffix(list, "\n")
	if !whole {
		faults = append(faults, "the list does not end with a line end")
	}
	listed := map[string]bool{}
	last := ""
	for i, line := range strings.Split(text, "\n") {
		m := pinnedLine.FindStringSubmatch(line)
		if m == nil || strings.Contains(line, "\r") {
			faults = append(faults, fmt.Sprintf("line %d is not a SHA-256, two spaces and a path: %q", i+1, line))
			continue
		}
		name := m[2]
		switch {
		case listed[name]:
			faults = append(faults, fmt.Sprintf("%s: line %d lists it again; it takes one line", name, i+1))
			continue
		case name < last:
			faults = append(faults, fmt.Sprintf("%s: line %d is out of order; it goes before %s", name, i+1, last))
		}
		listed[name] = true
		last = max(last, name)
		switch is, ok := right[name]; {
		case slices.Contains(want, name) && !ok:
			// Told above.
		case !ok:
			_, err := fs.Stat(tree, name)
			why := "it does not belong to the version"
			if err != nil {
				why = "there is no such file"
			}
			faults = append(faults, fmt.Sprintf("%s: %s; the list takes no line for it", name, why))
		case is != line:
			faults = append(faults, fmt.Sprintf("%s: its bytes have changed; the line for them is\n%s", name, is))
		}
	}
	for _, name := range want {
		if line, ok := right[name]; ok && !listed[name] {
			faults = append(faults, fmt.Sprintf("%s: the list does not have it; its line is\n%s", name, line))
		}
	}
	return faults
}

func TestVersionIsPinned(t *testing.T) {
	list, err := os.ReadFile(pinnedList)
	if err != nil {
		t.Fatal(err)
	}
	if faults := pinFaults(os.DirFS("."), string(list)); len(faults) > 0 {
		t.Errorf("%s: %s\n%s", pinnedList, pinnedMeaning, strings.Join(faults, "\n"))
	}
	// A definition that a program writes has the same meaning as one a person writes, and one is kept.
	for _, name := range []string{
		"testdata/definition/valid/accept/mixed/definition-a-program-writes.json",
		"testdata/expectations/valid/accept/mixed/definition-a-program-writes.json",
	} {
		if !strings.Contains(string(list), "  "+name+"\n") {
			t.Errorf("%s does not list %s", pinnedList, name)
		}
	}
}

// Each way in which the files and the list can part is found, and told with its file and the line that would be right.
func TestPinFaults(t *testing.T) {
	const (
		settings    = "schema/settings.json"
		fixture     = "testdata/definition/valid/accept/rules/a.json"
		expectation = "testdata/expectations/valid/accept/rules/a.json"
		compose     = "testdata/compose/one.yaml"
		manifest    = "testdata/source/go/api/go.mod"
	)
	files := map[string]string{
		"schema/definition.json":                 "{}",
		settings:                                 "{}",
		"testdata/definition/coverage.json":      "{}",
		"testdata/definition/schema/reject.json": "[]",
		fixture:                                  `{"caravan": "0.1"}`,
		expectation:                              `{"contexts": [{"compose": "one.yaml", "source": "go"}, {"compose": null, "source": null}]}`,
		"testdata/expectations/README.md":        "# Expectations\n",
		compose:                                  "services: {}\n",
		"testdata/compose/other.yaml":            "services: {}\n",
		manifest:                                 "module api\n",
		"testdata/source/rust/Cargo.toml":        "[package]\n",
	}
	line := func(name, content string) string {
		return fmt.Sprintf("%x  %s\n", sha256.Sum256([]byte(content)), name)
	}
	// The names in order, written out: what belongs to the version and nothing beside it.
	lines := []string{
		line("schema/definition.json", "{}"),
		line(settings, "{}"),
		line(compose, files[compose]),
		line("testdata/definition/schema/reject.json", "[]"),
		line(fixture, files[fixture]),
		line(expectation, files[expectation]),
		line(manifest, files[manifest]),
	}
	sound := strings.Join(lines, "")
	without := func(i int) string { return strings.Join(slices.Delete(slices.Clone(lines), i, i+1), "") }

	changed := func(name string) string { return name + ": its bytes have changed; the line for them is\n" }
	for _, c := range []struct {
		name   string
		file   string // the file that is written with the content, or taken out when that is ""
		holds  string
		list   string
		faults []string
	}{
		{"nothing", "", "", sound, nil},
		{"a file beside the version", "testdata/compose/other.yaml", "services: {a: {}}\n", sound, nil},
		{"another schema", "schema/definition.json", `{"a": 1}`, sound,
			[]string{changed("schema/definition.json") + strings.TrimSuffix(line("schema/definition.json", `{"a": 1}`), "\n")}},
		{"another schema of the settings", settings, "{} ", sound,
			[]string{changed(settings) + strings.TrimSuffix(line(settings, "{} "), "\n")}},
		{"another expectation", expectation, `{"contexts": [{"compose": "one.yaml", "source": "go"}]}`, sound,
			[]string{changed(expectation) + strings.TrimSuffix(line(expectation, `{"contexts": [{"compose": "one.yaml", "source": "go"}]}`), "\n")}},
		{"another compose file", compose, "services:\n", sound,
			[]string{changed(compose) + strings.TrimSuffix(line(compose, "services:\n"), "\n")}},
		{"another source file", manifest, "module web\n", sound,
			[]string{changed(manifest) + strings.TrimSuffix(line(manifest, "module web\n"), "\n")}},
		{"a new file", "testdata/definition/valid/accept/rules/b.json", "{}", sound,
			[]string{"testdata/definition/valid/accept/rules/b.json: the list does not have it; its line is\n" +
				strings.TrimSuffix(line("testdata/definition/valid/accept/rules/b.json", "{}"), "\n")}},
		{"a new file in a source tree", "testdata/source/go/web/go.mod", "module web\n", sound,
			[]string{"testdata/source/go/web/go.mod: the list does not have it; its line is\n" +
				strings.TrimSuffix(line("testdata/source/go/web/go.mod", "module web\n"), "\n")}},
		{"a file taken out", fixture, "", sound,
			[]string{fixture + ": there is no such file; the list takes no line for it"}},
		{"a schema taken out", settings, "", sound,
			[]string{settings + ": no such file, and it belongs to the version: open " + settings + ": file does not exist"}},
		{"a file that no expectation names", "", "", sound[:len(sound)-len(lines[6])] + line("testdata/source/rust/Cargo.toml", "[package]\n"),
			[]string{"testdata/source/rust/Cargo.toml: it does not belong to the version; the list takes no line for it",
				manifest + ": the list does not have it; its line is\n" + strings.TrimSuffix(lines[6], "\n")}},
		{"a line taken out", "", "", without(1),
			[]string{settings + ": the list does not have it; its line is\n" + strings.TrimSuffix(lines[1], "\n")}},
		{"lines out of order", "", "", lines[1] + lines[0] + strings.Join(lines[2:], ""),
			[]string{"schema/definition.json: line 2 is out of order; it goes before " + settings}},
		{"a line twice", "", "", lines[0] + sound,
			[]string{"schema/definition.json: line 2 lists it again; it takes one line"}},
		{"no line end at the end", "", "", strings.TrimSuffix(sound, "\n"), []string{"the list does not end with a line end"}},
		{"one space", "", "", strings.Replace(sound, "  "+settings, " "+settings, 1),
			[]string{
				fmt.Sprintf("line 2 is not a SHA-256, two spaces and a path: %q", strings.Replace(strings.TrimSuffix(lines[1], "\n"), "  ", " ", 1)),
				settings + ": the list does not have it; its line is\n" + strings.TrimSuffix(lines[1], "\n")}},
	} {
		t.Run(c.name, func(t *testing.T) {
			tree := fstest.MapFS{}
			for name, content := range files {
				tree[name] = &fstest.MapFile{Data: []byte(content)}
			}
			if c.file != "" {
				tree[c.file] = &fstest.MapFile{Data: []byte(c.holds)}
				if c.holds == "" {
					delete(tree, c.file)
				}
			}
			if got := pinFaults(tree, c.list); !slices.Equal(got, c.faults) {
				t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(c.faults, "\n"))
			}
		})
	}
}
