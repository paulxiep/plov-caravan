package wagons

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/paulxiep/caravan/wagons"
)

// The JavaScript cases the README says the test constructs: no .js file can be
// committed, so each tree is made in memory and scanned with the published
// languages. The records are written here by hand, in the form of the cases'
// expected.json.

const (
	pkgImport = "import * as $ from \"caravan-rpc/generated\";\n"
)

// generated is a module of the given form and role, from the kit's Sample.
func generated(form, role string) []byte {
	return []byte(pkgImport + `const $pin = $.` + role + `("` + form + `", "sample.interface.json", "Sample", "1.0.0", "` + sampleDigest + "\");\n")
}

// sampleRow is the record's form of a wagon of Sample 1.0.0.
func sampleRow(file, language string, line int) string {
	return fmt.Sprintf(`{"description":{"digest":"%s","path":"sample.interface.json","version":"1.0.0"},"file":"%s","interface":"Sample","language":"%s","line":%d}`,
		sampleDigest, file, language, line)
}

// warning is a marker-not-listed record at file:line:column.
func warning(file string, line, column int, hint, message string) string {
	return fmt.Sprintf(`{"code":"wagons.marker-not-listed","column":%d,"file":"%s","hint":"%s","line":%d,"message":"%s","severity":"warning"}`, column, file, hint, line, message)
}

func notNamed(file string, line, column int) string {
	return warning(file, line, column, "scan the module the generator wrote, and exclude the directory of bundled output",
		`\"caravan-rpc/generated\" is named here, but not by the first statements of a generated module, so nothing is listed`)
}

func compiled(file string) string {
	return warning(file, 2, 1, "scan the source, or exclude the directory that holds the compiled output",
		"the marker is TypeScript compiled to JavaScript, so it is not listed")
}

func record(root, excluded, diagnostics, wagons string) string {
	return `{"diagnostics":[` + diagnostics + `],"excluded":[` + excluded + `],"format":"build.caravanserai.wagons","root":"` + root +
		`","schemaVersion":"0.1.0","wagons":[` + wagons + "]}\n"
}

func TestConstructedJavaScript(t *testing.T) {
	over := make([]byte, MaxFileSize+1)
	exact := make([]byte, MaxFileSize)
	for _, b := range [][]byte{over, exact} {
		for i := range b {
			b[i] = ';'
		}
	}
	sampleJSON := sample(t)
	tree := func(files map[string][]byte) fstest.MapFS {
		fsys := fstest.MapFS{"sample.interface.json": {Data: sampleJSON}}
		for name, data := range files {
			fsys[name] = &fstest.MapFile{Data: data}
		}
		return fsys
	}
	for _, tc := range []struct {
		name    string
		files   map[string][]byte
		exclude []string
		want    string
	}{
		{"a JavaScript provider and a caller",
			map[string][]byte{"svc.js": generated("js", "wagon"), "client.js": generated("js", "caller")},
			nil, record(".", "", "", sampleRow("svc.js", "javascript", 2))},
		{"a TypeScript provider and a JavaScript provider of one description, a repeated name",
			map[string][]byte{"svc.js": generated("js", "wagon"), "svc.ts": generated("ts", "wagon")},
			nil, record(".", "", "", sampleRow("svc.js", "javascript", 2)+","+sampleRow("svc.ts", "typescript", 2))},
		{"compiler output beside its source",
			map[string][]byte{"src/svc.ts": below(generated("ts", "wagon")), "dist/svc.js": generated("ts", "wagon"), "dist/client.js": generated("ts", "caller")},
			nil, record(".", "", compiled("dist/client.js")+","+compiled("dist/svc.js"), sampleRow("src/svc.ts", "typescript", 2))},
		{"compiler output, its directory excluded",
			map[string][]byte{"src/svc.ts": below(generated("ts", "wagon")), "dist/svc.js": generated("ts", "wagon")},
			[]string{"dist"}, record(".", `"dist"`, "", sampleRow("src/svc.ts", "typescript", 2))},
		{"a JavaScript module under a TypeScript name",
			map[string][]byte{"renamed.ts": generated("js", "wagon")},
			nil, record(".", "", warning("renamed.ts", 2, 1, "generate the module again",
				"the marker is a JavaScript module under a TypeScript name, so it is not listed"), "")},
		{"a bundle that keeps the import, and one that drops it",
			map[string][]byte{
				"bundle.js":  []byte("var a = 1;\nimport * as $ from \"caravan-rpc/generated\";\nconst $pin = $.wagon(\"js\", \"sample.interface.json\", \"Sample\", \"1.0.0\", \"" + sampleDigest + "\");\n"),
				"dropped.js": []byte("var a = 1;\nconst $pin = wagon(\"js\", \"sample.interface.json\", \"Sample\", \"1.0.0\", \"" + sampleDigest + "\");\n"),
			},
			nil, record(".", "", notNamed("bundle.js", 2, 20), "")},
		{"a minified unrelated file",
			map[string][]byte{"min.js": []byte(strings.Repeat("!function(e){return e+1}(1);", 5000))},
			nil, record(".", "", "", "")},
		{"an unrelated .js file of exactly the limit, and one byte over",
			map[string][]byte{"exact.js": exact, "over.js": over},
			nil, record(".", "", `{"code":"wagons.path-unreadable","file":"over.js","message":"the file is larger than 4194304 bytes and was not read","severity":"error"}`, "")},
		{"a large unrelated .js file, its directory excluded",
			map[string][]byte{"dist/bundle.js": over, "src/svc.ts": below(generated("ts", "wagon"))},
			[]string{"dist"}, record(".", `"dist"`, "", sampleRow("src/svc.ts", "typescript", 2))},
		{"a large unrelated .ts file",
			map[string][]byte{"big.ts": over},
			nil, record(".", "", `{"code":"wagons.path-unreadable","file":"big.ts","message":"the file is larger than 4194304 bytes and was not read","severity":"error"}`, "")},
		{"names the list does not read",
			map[string][]byte{"b.cjs": generated("js", "wagon"), "c.jsx": generated("js", "wagon"),
				"d.mts": generated("ts", "wagon"), "d.d.mts": generated("js", "wagon"), "e.cts": generated("ts", "wagon"), "f.tsx": generated("ts", "wagon"), "g.d.ts": generated("ts", "wagon"),
				"h.JS": generated("js", "wagon"), "i.js.map": generated("js", "wagon")},
			nil, record(".", "", "", "")},
		{"a module with carriage returns, a line separator and a byte-order mark",
			map[string][]byte{
				"crlf.js": []byte(strings.ReplaceAll(string(generated("js", "wagon")), "\n", "\r\n")),
				"bom.js":  append([]byte("\xef\xbb\xbf"), generated("js", "wagon")...),
				"sep.js":  []byte(strings.Replace(string(generated("js", "wagon")), ";\nconst", " const", 1)),
			},
			nil, record(".", "", "", sampleRow("bom.js", "javascript", 2)+","+sampleRow("crlf.js", "javascript", 2)+","+sampleRow("sep.js", "javascript", 1))},
		{"a JavaScript module that is stale",
			map[string][]byte{"stale.js": []byte(strings.Replace(string(generated("js", "wagon")), "1.0.0", "0.9.0", 1))},
			nil, record(".", "", `{"code":"wagons.generated-stale","column":1,"file":"stale.js","hint":"generate the module again","line":2,"message":"the module was generated from another version or other bytes of the description \"sample.interface.json\"","severity":"error"}`, "")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := wagons.Options{Exclude: tc.exclude}
			fsys := tree(tc.files)
			rec := newRecorder(t, fsys, opts)
			res, _, err := Scan(context.Background(), rec, opts)
			if err != nil {
				t.Fatal(err)
			}
			got, err := wagons.Encode(res.List)
			if err != nil {
				t.Fatal(err)
			}
			equalBytes(t, "record", got, []byte(tc.want))
		})
	}
}

// TestConstructedReferences: what a generated caller leaves for a later
// step, from both languages, checked as the scan holds it.
func TestConstructedReferences(t *testing.T) {
	fsys := fstest.MapFS{
		"sample.interface.json": {Data: sample(t)},
		"app/client.ts":         {Data: append([]byte("/* header */\n"), generated("ts", "caller")...)},
		"app/client.js":         {Data: append([]byte("\xef\xbb\xbf"), generated("js", "caller")...)},
		"app/svc.ts":            {Data: generated("ts", "wagon")},
	}
	// The module's description path is its own: app/ holds none, so the
	// callers name the root's through ../.
	for _, f := range []string{"app/client.ts", "app/client.js", "app/svc.ts"} {
		fsys[f].Data = []byte(strings.Replace(string(fsys[f].Data), `"sample.interface.json"`, `"../sample.interface.json"`, 1))
	}
	res, d, err := Scan(context.Background(), fsys, wagons.Options{})
	if err != nil {
		t.Fatal(err)
	}
	checkFindings(t, d)
	want := []Reference{
		{File: "app/client.js", Line: 2, Column: 1, Language: "javascript", Name: "Sample",
			Description: wagons.Description{Path: "sample.interface.json", Version: "1.0.0", Digest: sampleDigest}},
		{File: "app/client.ts", Line: 3, Column: 1, Language: "typescript", Name: "Sample",
			Description: wagons.Description{Path: "sample.interface.json", Version: "1.0.0", Digest: sampleDigest}},
	}
	if !slices.Equal(res.References, want) {
		t.Errorf("references\n got %+v\nwant %+v", res.References, want)
	}
	if got := interfaces(res.List); len(got) != 1 || got[0] != "app/svc.ts:2:Sample" {
		t.Errorf("rows %q", got)
	}
}

// TestUnreadableModules: a module or a description the process may not read.
func TestUnreadableModules(t *testing.T) {
	fsys := fstest.MapFS{
		"sample.interface.json": {Data: sample(t)},
		"a.js":                  {Data: generated("js", "wagon")},
		"b.ts":                  {Data: generated("ts", "wagon")},
		"c.ts":                  {Data: []byte(strings.Replace(string(generated("ts", "wagon")), "sample.interface.json", "locked.interface.json", 1))},
		"locked.interface.json": {Data: sample(t)},
	}
	d := denied{FS: fsys, paths: map[string]bool{"open a.js": true, "open b.ts": true, "open locked.interface.json": true}}
	res, _, err := Scan(context.Background(), d, wagons.Options{})
	if err != nil {
		t.Fatal(err)
	}
	checkFindings(t, res.List.Diagnostics,
		finding{"wagons.path-unreadable", "a.js", 0, "the file cannot be read"},
		finding{"wagons.path-unreadable", "b.ts", 0, "the file cannot be read"},
		finding{"wagons.description-unreadable", "c.ts", 2, `the description "locked.interface.json" cannot be read`},
	)
}

// below is a module that names the description from a directory below it.
func below(module []byte) []byte {
	return []byte(strings.Replace(string(module), `"sample.interface.json"`, `"../sample.interface.json"`, 1))
}

// TestNodeDirectoriesExcluded: node_modules and dist, which Git ignores and
// so no committed case can hold, hide a module that would be a row and a file
// over the size limit; without the exclusions the scan shows both.
func TestNodeDirectoriesExcluded(t *testing.T) {
	over := make([]byte, MaxFileSize+1)
	fsys := fstest.MapFS{
		"sample.interface.json":        {Data: sample(t)},
		"src/svc.ts":                   {Data: below(generated("ts", "wagon"))},
		"node_modules/pkg/vendored.ts": {Data: []byte(strings.Replace(string(generated("ts", "wagon")), `"sample.interface.json"`, `"../../sample.interface.json"`, 1))},
		"dist/bundle.js":               {Data: over},
	}
	scanned := func(exclude ...string) string {
		res, _, err := Scan(context.Background(), fsys, wagons.Options{Exclude: exclude})
		if err != nil {
			t.Fatal(err)
		}
		b, err := wagons.Encode(res.List)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	equalBytes(t, "without exclusions", []byte(scanned()), []byte(record(".", "",
		`{"code":"wagons.path-unreadable","file":"dist/bundle.js","message":"the file is larger than 4194304 bytes and was not read","severity":"error"}`,
		sampleRow("node_modules/pkg/vendored.ts", "typescript", 2)+","+sampleRow("src/svc.ts", "typescript", 2))))
	equalBytes(t, "with exclusions", []byte(scanned("node_modules", "dist")), []byte(record(".", `"dist","node_modules"`, "", sampleRow("src/svc.ts", "typescript", 2))))
}

func TestConstructedMjs(t *testing.T) {
	over := make([]byte, MaxFileSize+1)
	stale := []byte(strings.Replace(string(generated("js", "wagon")), "1.0.0", "0.9.0", 1))
	for _, tc := range []struct {
		name    string
		files   map[string][]byte
		exclude []string
		want    string
	}{
		{"a provider and a caller, with a declaration file beside each",
			map[string][]byte{"svc.mjs": generated("js", "wagon"), "client.mjs": generated("js", "caller"),
				"svc.d.mts": generated("js", "wagon"), "client.d.mts": generated("js", "caller")},
			nil, record(".", "", "", sampleRow("svc.mjs", "javascript", 2))},
		{"compiler output",
			map[string][]byte{"out.mjs": generated("ts", "wagon")},
			nil, record(".", "", compiled("out.mjs"), "")},
		{"a stale module",
			map[string][]byte{"stale.mjs": stale},
			nil, record(".", "", `{"code":"wagons.generated-stale","column":1,"file":"stale.mjs","hint":"generate the module again","line":2,"message":"the module was generated from another version or other bytes of the description \"sample.interface.json\"","severity":"error"}`, "")},
		{"an unrelated large file",
			map[string][]byte{"big.mjs": over},
			nil, record(".", "", `{"code":"wagons.path-unreadable","file":"big.mjs","message":"the file is larger than 4194304 bytes and was not read","severity":"error"}`, "")},
		{"a directory with .js and .mjs modules of different wagons",
			map[string][]byte{"a.js": generated("js", "wagon"), "b.mjs": []byte(strings.Replace(string(generated("js", "wagon")), `"Sample"`, `"Other"`, 1))},
			nil, record(".", "", `{"code":"wagons.name-mismatch","column":1,"file":"b.mjs","line":2,"message":"the marker declares \"Other\" and its description names \"Sample\"","severity":"error"}`, sampleRow("a.js", "javascript", 2))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fsys := fstest.MapFS{"sample.interface.json": {Data: sample(t)}}
			for name, data := range tc.files {
				fsys[name] = &fstest.MapFile{Data: data}
			}
			opts := wagons.Options{Exclude: tc.exclude}
			res, _, err := Scan(context.Background(), newRecorder(t, fsys, opts), opts)
			if err != nil {
				t.Fatal(err)
			}
			got, err := wagons.Encode(res.List)
			if err != nil {
				t.Fatal(err)
			}
			equalBytes(t, "record", got, []byte(tc.want))
		})
	}
}

// TestMjsReferences: a generated .mjs caller leaves its reference.
func TestMjsReferences(t *testing.T) {
	fsys := fstest.MapFS{"sample.interface.json": {Data: sample(t)}, "client.mjs": {Data: generated("js", "caller")}}
	res, d, err := Scan(context.Background(), fsys, wagons.Options{})
	if err != nil {
		t.Fatal(err)
	}
	checkFindings(t, d)
	want := []Reference{{File: "client.mjs", Line: 2, Column: 1, Language: "javascript", Name: "Sample",
		Description: wagons.Description{Path: "sample.interface.json", Version: "1.0.0", Digest: sampleDigest}}}
	if !slices.Equal(res.References, want) || len(res.List.Wagons) != 0 {
		t.Errorf("references %+v, rows %+v", res.References, res.List.Wagons)
	}
}
