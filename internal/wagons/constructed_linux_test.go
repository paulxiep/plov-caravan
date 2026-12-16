package wagons

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/paulxiep/caravan/wagons"
)

// The cases the README says the test constructs, each built in a temporary
// directory: links, named pipes, names a record cannot hold and files at the
// size limit cannot be committed.

// node is one entry of a constructed tree: a file's text, a directory, a link
// to target, or a named pipe.
type node struct {
	text  string
	dir   bool
	link  string
	fifo  bool
	bytes []byte
}

func build(t *testing.T, nodes map[string]node) string {
	t.Helper()
	root := t.TempDir()
	names := make([]string, 0, len(nodes))
	for n := range nodes {
		names = append(names, n)
	}
	slices.Sort(names)
	for _, n := range names {
		p := filepath.Join(root, n)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		var err error
		switch x := nodes[n]; {
		case x.dir:
			err = os.MkdirAll(p, 0o755)
		case x.link != "":
			err = os.Symlink(x.link, p)
		case x.fifo:
			err = syscall.Mkfifo(p, 0o644)
		case x.bytes != nil:
			err = os.WriteFile(p, x.bytes, 0o644)
		default:
			err = os.WriteFile(p, []byte(x.text), 0o644)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestConstructedStartingPath(t *testing.T) {
	root := build(t, map[string]node{
		"real/b/c/d.py": {text: "declare D\n"},
		"leaf":          {link: "real/b/c"},
		"x":             {link: "real"},
		"y/b":           {link: "../real/b"},
		"z/b/c":         {link: "../../real/b/c"},
	})
	for _, tc := range []struct{ name, dir, msg string }{
		{"a linked leaf", "leaf", `the directory "leaf" is a symbolic link`},
		{"a link at the first component", "x/b/c", `the directory "x" is a symbolic link`},
		{"a link at the second component", "y/b/c", `the directory "y/b" is a symbolic link`},
		{"a link at the last component", "z/b/c", `the directory "z/b/c" is a symbolic link`},
		{"a regular file", "real/b/c/d.py", `"real/b/c/d.py" is not a directory`},
		{"below a regular file", "real/b/c/d.py/e", `"real/b/c/d.py" is not a directory`},
		{"missing", "real/b/nowhere", `there is no directory "real/b/nowhere"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := wagons.Options{Dir: tc.dir}
			rec := newRecorder(t, os.DirFS(root), opts)
			res := scanWith(t, rec, opts)
			checkFindings(t, res.List.Diagnostics, finding{"wagons.root-unreadable", "", 0, tc.msg})
			if len(rec.listed)+len(rec.opened) != 0 || len(res.List.Wagons) != 0 {
				t.Errorf("listed %v, opened %v, rows %v", rec.listed, rec.opened, res.List.Wagons)
			}
		})
	}
}

func TestConstructedLinksAndExclusions(t *testing.T) {
	root := build(t, map[string]node{
		"out/f.py":                       {text: "declare F\n"},
		"out/g.py":                       {text: "declare G\n"},
		"out/sample.interface.json":      {bytes: sample(t)},
		"r/a.py":                         {text: "declare A\n"},
		"r/file-link.py":                 {link: "../out/f.py"},
		"r/dir-link":                     {link: "../out"},
		"r/sub/keep.py":                  {text: ""},
		"r/sub-link":                     {link: "sub"},
		"r/sample.interface.json":        {bytes: sample(t)},
		"r/vendor/sample.interface.json": {bytes: sample(t)},
		"r/vendor/v.py":                  {text: "declare V\n"},
		"r/refs.py": {text: strings.Join([]string{
			"declare Sample sample.interface.json",
			"declare Sample sub-link/../sample.interface.json",
			"declare Sample ../r/sample.interface.json",
			"declare Sample vendor/sample.interface.json",
			"declare Sample dir-link/sample.interface.json",
			"",
		}, "\n")},
	})
	opts := wagons.Options{Dir: "r", Exclude: []string{"r/vendor"}}
	rec := newRecorder(t, os.DirFS(root), opts)
	res := scanWith(t, rec, opts)
	const hint = "scan a directory that contains it, and do not exclude it"
	checkFindings(t, res.List.Diagnostics,
		finding{"wagons.description-outside-scan", "refs.py", 2, `the description "sub-link/../sample.interface.json" is outside the scan`},
		finding{"wagons.description-outside-scan", "refs.py", 3, `the description "../r/sample.interface.json" is outside the scan`},
		finding{"wagons.description-outside-scan", "refs.py", 4, `the description "vendor/sample.interface.json" is outside the scan`},
		finding{"wagons.description-outside-scan", "refs.py", 5, `the description "dir-link/sample.interface.json" is outside the scan`},
	)
	for _, d := range res.List.Diagnostics {
		if d.Hint != hint {
			t.Errorf("hint %q", d.Hint)
		}
	}
	if got := interfaces(res.List); !slices.Equal(got, []string{"a.py:1:A", "refs.py:1:Sample"}) {
		t.Errorf("rows %q: links below the root are not followed", got)
	}
	if !slices.Equal(res.List.Excluded, []string{"vendor"}) {
		t.Errorf("excluded %q", res.List.Excluded)
	}
}

func TestConstructedExcludedRoot(t *testing.T) {
	root := build(t, map[string]node{"r/a.py": {text: "declare A\n"}, "top.py": {text: "declare T\n"}})
	for _, opts := range []wagons.Options{
		{Dir: "r", Exclude: []string{"r"}},
		{Dir: "r", Exclude: []string{"."}},
		{Dir: ".", Exclude: []string{"."}},
		{Dir: "nowhere", Exclude: []string{"nowhere"}}, // nothing is examined, so a missing root is not reported
	} {
		rec := newRecorder(t, os.DirFS(root), opts)
		res := scanWith(t, rec, opts)
		checkFindings(t, res.List.Diagnostics)
		if !slices.Equal(res.List.Excluded, []string{"."}) || len(res.List.Wagons) != 0 || len(rec.listed)+len(rec.opened) != 0 {
			t.Errorf("%+v: excluded %q, rows %v, listed %v, opened %v", opts, res.List.Excluded, res.List.Wagons, rec.listed, rec.opened)
		}
	}
}

func TestConstructedNamedPipes(t *testing.T) {
	root := build(t, map[string]node{
		"p.py":                {fifo: true},
		"pipe.interface.json": {fifo: true},
		"s.py":                {text: "declare Sample pipe.interface.json\n"},
	})
	rec := newRecorder(t, os.DirFS(root), wagons.Options{})
	res := scanWith(t, rec, wagons.Options{})
	checkFindings(t, res.List.Diagnostics,
		finding{"wagons.description-missing", "s.py", 1, `there is no description at "pipe.interface.json"`})
	if rec.opened["p.py"]+rec.opened["pipe.interface.json"] != 0 {
		t.Errorf("a named pipe was opened: %v", rec.opened)
	}
}

func TestConstructedSizeLimit(t *testing.T) {
	pad := func(text string, n int) []byte { return []byte(text + strings.Repeat(" ", n-len(text))) }
	root := build(t, map[string]node{
		"exact.py":             {bytes: pad("declare Big\n", MaxFileSize)},
		"over.py":              {bytes: pad("declare Bigger\n", MaxFileSize+1)},
		"refs.py":              {text: "declare A exact.interface.json\ndeclare B over.interface.json\n"},
		"exact.interface.json": {bytes: pad("{}", MaxFileSize)},
		"over.interface.json":  {bytes: pad("{}", MaxFileSize+1)},
	})
	res := scanWith(t, newRecorder(t, os.DirFS(root), wagons.Options{}), wagons.Options{})
	d := res.List.Diagnostics
	for i := range d {
		if d[i].Code == "wagons.description-invalid" {
			d[i].Line, d[i].Message = 0, "read" // read, and refused by the reader
		}
	}
	checkFindings(t, d,
		finding{"wagons.description-invalid", "exact.interface.json", 0, "read"},
		finding{"wagons.path-unreadable", "over.py", 0, "the file is larger than 4194304 bytes and was not read"},
		finding{"wagons.description-unreadable", "refs.py", 2, `the description "over.interface.json" is larger than 4194304 bytes and was not read`},
	)
	if got := interfaces(res.List); !slices.Equal(got, []string{"exact.py:1:Big"}) {
		t.Errorf("rows %q", got)
	}
}

func TestConstructedUnwritableNames(t *testing.T) {
	root := build(t, map[string]node{
		"ok.py":              {text: "declare Ok\n"},
		"a:b.py":             {text: "declare A\n"},
		`c\d/x.py`:           {text: "declare X\n"},
		"\xff.py":            {text: "declare F\n"},
		"sub/e:f.txt":        {text: ""},
		"sub/y.py":           {text: "declare Y\n"},
		"vendor/g:h.py":      {text: "declare G\n"},
		"ref.py":             {text: "declare Sample q:r.interface.json\n"},
		"q:r.interface.json": {bytes: sample(t)},
	})
	opts := wagons.Options{Exclude: []string{"vendor"}}
	rec := newRecorder(t, os.DirFS(root), opts)
	res := scanWith(t, rec, opts)
	checkFindings(t, res.List.Diagnostics,
		finding{"wagons.path-unreadable", "", 0, `the name "\xff.py" cannot be written in a record, so it was not read`},
		finding{"wagons.path-unreadable", "", 0, `the name "a\x3ab.py" cannot be written in a record, so it was not read`},
		finding{"wagons.path-unreadable", "", 0, `the name "c\x5cd" cannot be written in a record, so it was not read`},
		finding{"wagons.path-unreadable", "", 0, `the name "q\x3ar.interface.json" cannot be written in a record, so it was not read`},
		finding{"wagons.description-unreadable", "ref.py", 1, `the description "q:r.interface.json" cannot be read`},
		finding{"wagons.path-unreadable", "sub", 0, `the name "e\x3af.txt" cannot be written in a record, so it was not read`},
	)
	if got := interfaces(res.List); !slices.Equal(got, []string{"ok.py:1:Ok", "sub/y.py:1:Y"}) {
		t.Errorf("rows %q", got)
	}
}

func TestConstructedPermission(t *testing.T) {
	// The container runs the tests as root, whom file modes do not stop, so
	// the refusal comes from a wrapper that returns fs.ErrPermission.
	root := build(t, map[string]node{"a.py": {text: "declare A\n"}, "b.py": {text: "declare B\n"}})
	res := scanWith(t, denied{os.DirFS(root), map[string]bool{"open b.py": true}}, wagons.Options{})
	checkFindings(t, res.List.Diagnostics, finding{"wagons.path-unreadable", "b.py", 0, "the file cannot be read"})
}

func TestConstructedTraversalOrder(t *testing.T) {
	root := build(t, map[string]node{
		"a/x.py":                  {text: "declare X\ndeclare Sample ../s/sample.interface.json\n"},
		"a/b/y.py":                {text: "declare 9bad\ndeclare Y\n"},
		"b.py":                    {text: "declare Sample s/gone.interface.json\n"},
		"s/sample.interface.json": {bytes: sample(t)},
		"z/z.py":                  {text: "call - ../s/sample.interface.json\ndeclare Z\n"},
		"z:z":                     {dir: true},
	})
	var records [2][]byte
	for i, wrap := range []func(*recorder) fs.FS{
		func(r *recorder) fs.FS { return r },
		func(r *recorder) fs.FS { return reversed{r} },
	} {
		rec := newRecorder(t, os.DirFS(root), wagons.Options{})
		b, err := wagons.Encode(scanWith(t, wrap(rec), wagons.Options{}).List)
		if err != nil {
			t.Fatal(err)
		}
		records[i] = b
	}
	equalBytes(t, "reversed listings", records[1], records[0])
}

// TestConstructedModuleLinks: a generated module that is a link is not read,
// and a description reached through a link is outside the scan, for the
// TypeScript and JavaScript languages as for the others.
func TestConstructedModuleLinks(t *testing.T) {
	through := func(path string) []byte {
		return []byte(strings.Replace(string(generated("ts", "wagon")), `"sample.interface.json"`, `"`+path+`"`, 1))
	}
	root := build(t, map[string]node{
		"out/moved.ts":              {bytes: generated("ts", "wagon")},
		"out/moved.js":              {bytes: generated("js", "wagon")},
		"out/sample.interface.json": {bytes: sample(t)},
		"r/sample.interface.json":   {bytes: sample(t)},
		"r/own.ts":                  {bytes: generated("ts", "wagon")},
		"r/file-link.ts":            {link: "../out/moved.ts"},
		"r/file-link.js":            {link: "../out/moved.js"},
		"r/dir-link":                {link: "../out"},
		"r/through-dir.ts":          {bytes: through("dir-link/sample.interface.json")},
		"r/sub/keep.ts":             {text: ""},
		"r/sub-link":                {link: "sub"},
		"r/through-sub.ts":          {bytes: through("sub-link/../sample.interface.json")},
	})
	opts := wagons.Options{Dir: "r"}
	rec := newRecorder(t, os.DirFS(root), opts)
	res, _, err := Scan(context.Background(), rec, opts)
	if err != nil {
		t.Fatal(err)
	}
	checkFindings(t, res.List.Diagnostics,
		finding{"wagons.description-outside-scan", "through-dir.ts", 2, `the description "dir-link/sample.interface.json" is outside the scan`},
		finding{"wagons.description-outside-scan", "through-sub.ts", 2, `the description "sub-link/../sample.interface.json" is outside the scan`},
	)
	if got := interfaces(res.List); !slices.Equal(got, []string{"own.ts:2:Sample"}) {
		t.Errorf("rows %q: a linked module is not read", got)
	}
}
