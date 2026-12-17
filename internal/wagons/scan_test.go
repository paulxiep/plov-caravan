package wagons

import (
	"context"
	"errors"
	"io/fs"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/wagons/source"
	"github.com/paulxiep/caravan/wagons"
)

func TestOptionsInvalid(t *testing.T) {
	fsys := fstest.MapFS{"a.py": {Data: []byte("declare A\n")}}
	for _, tc := range []struct {
		name string
		fsys fs.FS
		opts wagons.Options
		msg  string
	}{
		{"Dir absolute", fsys, wagons.Options{Dir: "/app"}, `Dir "/app" is not a path below the file system's root`},
		{"Dir with ..", fsys, wagons.Options{Dir: "a/../b"}, `Dir "a/../b" is not a path below the file system's root`},
		{"Dir ..", fsys, wagons.Options{Dir: ".."}, `Dir ".." is not a path below the file system's root`},
		{"Dir starting ./", fsys, wagons.Options{Dir: "./app"}, `Dir "./app" is not a path below the file system's root`},
		{"Dir ending /", fsys, wagons.Options{Dir: "app/"}, `Dir "app/" is not a path below the file system's root`},
		{"Dir with an empty component", fsys, wagons.Options{Dir: "a//b"}, `Dir "a//b" is not a path below the file system's root`},
		{"Dir with a backslash", fsys, wagons.Options{Dir: `a\b`}, `Dir "a\b" is not a path below the file system's root`},
		{"Dir with a colon", fsys, wagons.Options{Dir: "a:b"}, `Dir "a:b" is not a path below the file system's root`},
		{"Dir with NUL", fsys, wagons.Options{Dir: "a\x00b"}, "Dir \"a\x00b\" is not a path below the file system's root"},
		{"Dir not UTF-8", fsys, wagons.Options{Dir: "a\xffb"}, `Dir "a\xffb" is not a path below the file system's root`},
		{"Exclude empty", fsys, wagons.Options{Exclude: []string{""}}, `the Exclude entry "" is not a path below the file system's root`},
		{"Exclude absolute", fsys, wagons.Options{Exclude: []string{"/vendor"}}, `the Exclude entry "/vendor" is not a path below the file system's root`},
		{"Exclude with a colon", fsys, wagons.Options{Exclude: []string{"a:b"}}, `the Exclude entry "a:b" is not a path below the file system's root`},
		{"Exclude with a backslash", fsys, wagons.Options{Exclude: []string{`a\b`}}, `the Exclude entry "a\b" is not a path below the file system's root`},
		{"Exclude with ..", fsys, wagons.Options{Exclude: []string{"ok", "../x"}}, `the Exclude entry "../x" is not a path below the file system's root`},
		{"Dir reported before Exclude", fsys, wagons.Options{Dir: "/a", Exclude: []string{"/b"}}, `Dir "/a" is not a path below the file system's root`},
		{"no file system", nil, wagons.Options{}, "there is no file system to scan"},
	} {
		res, d, err := scan(context.Background(), tc.fsys, tc.opts, []source.Language{lines()})
		if res != nil || !errors.Is(err, ErrInvalidOptions) {
			t.Errorf("%s: got %v, %v; want no result and ErrInvalidOptions", tc.name, res, err)
		}
		if len(d) != 1 || d[0].Code != diag.WagonsOptionsInvalid.String() || d[0].Message != tc.msg || d[0].File != "" {
			t.Errorf("%s: got %+v, want one options-invalid %q", tc.name, findings(d), tc.msg)
		}
	}
}

func TestExclusions(t *testing.T) {
	for _, tc := range []struct {
		name, root string
		exclude    []string
		want       []string
	}{
		{"none", ".", nil, []string{}},
		{"relative to the root, sorted, without duplicates", "app", []string{"app/vendor", "app/tests", "app/vendor"}, []string{"tests", "vendor"}},
		{"outside the root left out", "app", []string{"lib", "application"}, []string{}},
		{"the root itself is .", "app", []string{"app"}, []string{"."}},
		{"above the root is .", "app/src", []string{"app"}, []string{"."}},
		{"the file system's root is above every root", "app", []string{"."}, []string{"."}},
		{"from the file system's root", ".", []string{"vendor", "."}, []string{".", "vendor"}},
	} {
		if got := exclusions(tc.root, tc.exclude); !slices.Equal(got, tc.want) {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestStartingPath(t *testing.T) {
	fsys := fstest.MapFS{
		"app/a.py":    {Data: []byte("declare A\n")},
		"file":        {Data: []byte("x")},
		"link":        {Data: []byte("app"), Mode: fs.ModeSymlink},
		"app/inner":   {Data: []byte("."), Mode: fs.ModeSymlink},
		"deep/x/y.py": {Data: []byte("declare Y\n")},
	}
	for _, tc := range []struct {
		name, dir string
		want      finding
		hint      string
	}{
		{"missing", "nowhere", finding{"wagons.root-unreadable", "", 0, `there is no directory "nowhere"`}, ""},
		{"missing below", "deep/nowhere/z", finding{"wagons.root-unreadable", "", 0, `there is no directory "deep/nowhere"`}, ""},
		{"a regular file", "file", finding{"wagons.root-unreadable", "", 0, `"file" is not a directory`}, ""},
		{"below a regular file", "file/x", finding{"wagons.root-unreadable", "", 0, `"file" is not a directory`}, ""},
		{"a link", "link", finding{"wagons.root-unreadable", "", 0, `the directory "link" is a symbolic link`}, "name the real directory"},
		{"through a link", "link/inner", finding{"wagons.root-unreadable", "", 0, `the directory "link" is a symbolic link`}, "name the real directory"},
		{"a link last", "app/inner", finding{"wagons.root-unreadable", "", 0, `the directory "app/inner" is a symbolic link`}, "name the real directory"},
	} {
		for _, lstat := range []bool{true, false} {
			opts := wagons.Options{Dir: tc.dir}
			rec := newRecorder(t, fsys, opts)
			var f fs.FS = rec
			if !lstat {
				rec.parents = true
				f = withoutLstat{rec}
			}
			res := scanWith(t, f, opts)
			checkFindings(t, res.List.Diagnostics, tc.want)
			if len(res.List.Diagnostics) == 1 && res.List.Diagnostics[0].Hint != tc.hint {
				t.Errorf("%s: hint %q, want %q", tc.name, res.List.Diagnostics[0].Hint, tc.hint)
			}
			if res.List.Root != tc.dir || len(res.List.Wagons) != 0 || len(rec.opened) != 0 {
				t.Errorf("%s (Lstat %v): root %q, rows %v, opened %v", tc.name, lstat, res.List.Root, res.List.Wagons, rec.opened)
			}
		}
	}
	t.Run("an empty Dir is the root, written .", func(t *testing.T) {
		res := scanWith(t, fsys, wagons.Options{})
		if res.List.Root != "." {
			t.Errorf("root %q", res.List.Root)
		}
	})
}

// TestDescriptions resolves descriptions over a MapFS, each row naming the
// rule it shows.
func TestDescriptions(t *testing.T) {
	s := string(sample(t))
	other := strings.Replace(s, `"name": "Sample"`, `"name": "Other"`, 1)
	tree := fstest.MapFS{
		"app/sample.interface.json":        {Data: []byte(s)},
		"app/sub/sample.interface.json":    {Data: []byte(s)},
		"app/other.interface.json":         {Data: []byte(other)},
		"app/dir.interface.json/keep":      {Data: []byte("x")},
		"app/file":                         {Data: []byte("x")},
		"app/vendor/sample.interface.json": {Data: []byte(s)},
		"app/link":                         {Data: []byte("sub"), Mode: fs.ModeSymlink},
		"app/linked.interface.json":        {Data: []byte("sample.interface.json"), Mode: fs.ModeSymlink},
		"app/pipe.interface.json":          {Mode: fs.ModeNamedPipe},
		"app/broken.interface.json":        {Data: []byte("{}\n")},
		"outside.interface.json":           {Data: []byte(s)},
	}
	described := func(p string) *wagons.Description {
		return &wagons.Description{Path: p, Version: "1.0.0", Digest: sampleDigest}
	}
	for _, tc := range []struct {
		name, text string
		want       []finding
		row        *wagons.Description
		rowName    string
	}{
		{"a plain path", "declare Sample sample.interface.json", nil, described("sample.interface.json"), "Sample"},
		{". and empty components are skipped", "declare Sample ./sub//./sample.interface.json", nil, described("sub/sample.interface.json"), "Sample"},
		{".. is followed inside the root", "declare Sample sub/../sample.interface.json", nil, described("sample.interface.json"), "Sample"},
		{"a marker with no name takes the description's", "declare - sample.interface.json", nil, described("sample.interface.json"), "Sample"},
		{"an empty name is a stated name", `declare "" sample.interface.json`,
			[]finding{{"wagons.name-mismatch", "s.py", 1, `the marker declares "" and its description names "Sample"`}}, nil, ""},
		{"an empty name, without a description", `declare ""`,
			[]finding{{"wagons.name-invalid", "s.py", 1, `the name "" is not a valid interface name`}}, nil, ""},
		{"leaving the root", "declare Sample ../outside.interface.json",
			[]finding{{"wagons.description-outside-scan", "s.py", 1, `the description "../outside.interface.json" is outside the scan`}}, nil, ""},
		{"leaving the root and coming back", "declare Sample ../app/sample.interface.json",
			[]finding{{"wagons.description-outside-scan", "s.py", 1, `the description "../app/sample.interface.json" is outside the scan`}}, nil, ""},
		{"through a link, then ..", "declare Sample link/../sample.interface.json",
			[]finding{{"wagons.description-outside-scan", "s.py", 1, `the description "link/../sample.interface.json" is outside the scan`}}, nil, ""},
		{"a link to a description", "declare Sample linked.interface.json",
			[]finding{{"wagons.description-outside-scan", "s.py", 1, `the description "linked.interface.json" is outside the scan`}}, nil, ""},
		{"into an exclusion", "declare Sample vendor/sample.interface.json",
			[]finding{{"wagons.description-outside-scan", "s.py", 1, `the description "vendor/sample.interface.json" is outside the scan`}}, nil, ""},
		{"through an exclusion and back", "declare Sample vendor/../sample.interface.json",
			[]finding{{"wagons.description-outside-scan", "s.py", 1, `the description "vendor/../sample.interface.json" is outside the scan`}}, nil, ""},
		{"nothing there", "declare Sample gone.interface.json",
			[]finding{{"wagons.description-missing", "s.py", 1, `there is no description at "gone.interface.json"`}}, nil, ""},
		{"a directory", "declare Sample dir.interface.json",
			[]finding{{"wagons.description-missing", "s.py", 1, `there is no description at "dir.interface.json"`}}, nil, ""},
		{"a named pipe", "declare Sample pipe.interface.json",
			[]finding{{"wagons.description-missing", "s.py", 1, `there is no description at "pipe.interface.json"`}}, nil, ""},
		{"through a regular file", "declare Sample file/../sample.interface.json",
			[]finding{{"wagons.description-missing", "s.py", 1, `there is no description at "file/../sample.interface.json"`}}, nil, ""},
		{"a path that is a name fault first", "declare Sample ../x.json",
			[]finding{{"wagons.description-name", "s.py", 1, `the description path "../x.json" must be relative and end in ".interface.json"`}}, nil, ""},
		{"the reader refuses it", "declare Sample broken.interface.json",
			[]finding{{"wagons.description-invalid", "broken.interface.json", 1, "the description is not valid: "}}, nil, ""},
		{"the own name differs", "declare Billing sample.interface.json",
			[]finding{{"wagons.name-mismatch", "s.py", 1, `the marker declares "Billing" and its description names "Sample"`}}, nil, ""},
		{"a name fault comes before the description", "declare " + strings.Repeat("A", 129) + " gone.interface.json",
			[]finding{{"wagons.name-invalid", "s.py", 1, "the interface name is longer than 128 characters"}}, nil, ""},
		{"a name the language refuses, without a description", "declare 9lives",
			[]finding{{"wagons.name-invalid", "s.py", 1, `the name "9lives" is not a valid interface name`}}, nil, ""},
		{"no description: the own name", "declare lower_ok", nil, nil, "lower_ok"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fsys := fstest.MapFS{}
			for k, v := range tree {
				fsys[k] = v
			}
			fsys["app/s.py"] = &fstest.MapFile{Data: []byte(tc.text + "\n")}
			opts := wagons.Options{Dir: "app", Exclude: []string{"app/vendor"}}
			res := scanWith(t, newRecorder(t, fsys, opts), opts)
			got := res.List.Diagnostics
			if len(got) == 1 && got[0].Code == "wagons.description-invalid" {
				// The reader's message is its own; the test fixes the prefix and the place.
				if !strings.HasPrefix(got[0].Message, "the description is not valid: ") || got[0].Line < 1 || got[0].Column < 1 {
					t.Errorf("got %+v", got[0])
				}
				got[0].Message, got[0].Line = "the description is not valid: ", 1
			}
			checkFindings(t, got, tc.want...)
			if tc.rowName == "" {
				if len(res.List.Wagons) != 0 {
					t.Errorf("rows %v, want none", res.List.Wagons)
				}
				return
			}
			want := []wagons.Wagon{{Interface: tc.rowName, Language: "test", File: "s.py", Line: 1, Description: tc.row}}
			if !slices.EqualFunc(res.List.Wagons, want, sameWagon) {
				t.Errorf("rows %+v, want %+v", res.List.Wagons, want)
			}
		})
	}
}

func sameWagon(a, b wagons.Wagon) bool {
	if (a.Description == nil) != (b.Description == nil) {
		return false
	}
	if a.Description != nil && *a.Description != *b.Description {
		return false
	}
	a.Description, b.Description = nil, nil
	return a == b
}

func TestDeclarationsOfOneDescription(t *testing.T) {
	broken := `{"name": "A", "name": "B"}` + "\n"
	fsys := fstest.MapFS{
		"a.py":                   {Data: []byte("declare Sample sample.interface.json\ncall - sample.interface.json\ndeclare X broken.interface.json\n")},
		"b.py":                   {Data: []byte("declare Y broken.interface.json\ncall Other sample.interface.json\ncall Z gone.interface.json\n")},
		"sample.interface.json":  {Data: sample(t)},
		"broken.interface.json":  {Data: []byte(broken)},
		"unnamed.interface.json": {Data: sample(t)},
		"sub/c.py":               {Data: []byte("call Sample ../sample.interface.json\n")},
	}
	rec := newRecorder(t, fsys, wagons.Options{})
	res := scanWith(t, rec, wagons.Options{})
	for _, p := range []string{"sample.interface.json", "broken.interface.json"} {
		if rec.opened[p] != 1 {
			t.Errorf("%s opened %d times, want once", p, rec.opened[p])
		}
	}
	d := res.List.Diagnostics
	var invalid int
	for _, x := range d {
		if x.Code == "wagons.description-invalid" {
			invalid++
			if x.File != "broken.interface.json" {
				t.Errorf("an invalid description stands in %q", x.File)
			}
		}
	}
	if invalid != 2 {
		t.Errorf("the invalid description named by two declarations gave %d findings, want 2: %+v", invalid, findings(d))
	}
	codes := map[string]int{}
	for _, x := range d {
		codes[x.Code]++
	}
	if codes["wagons.name-mismatch"] != 1 || codes["wagons.description-missing"] != 1 || len(d) != 4 {
		t.Errorf("findings %+v: want two invalid, the caller's mismatch and the caller's missing description", findings(d))
	}
	if got := interfaces(res.List); !slices.Equal(got, []string{"a.py:1:Sample"}) {
		t.Errorf("rows %q: callers give none", got)
	}
	want := []Reference{
		{File: "a.py", Line: 2, Column: 1, Language: "test", Name: "Sample", Description: wagons.Description{Path: "sample.interface.json", Version: "1.0.0", Digest: sampleDigest}},
		{File: "sub/c.py", Line: 1, Column: 1, Language: "test", Name: "Sample", Description: wagons.Description{Path: "sample.interface.json", Version: "1.0.0", Digest: sampleDigest}},
	}
	if !slices.Equal(res.References, want) {
		t.Errorf("references\n got %+v\nwant %+v", res.References, want)
	}
}

func TestSizeLimit(t *testing.T) {
	declare := "declare Big\n"
	pad := func(text string, n int) []byte {
		return []byte(text + strings.Repeat(" ", n-len(text)))
	}
	fsys := fstest.MapFS{
		"exact.py":             {Data: pad(declare, MaxFileSize)},
		"over.py":              {Data: pad(declare, MaxFileSize+1)},
		"refs.py":              {Data: []byte("declare A exact.interface.json\ndeclare B over.interface.json\n")},
		"exact.interface.json": {Data: pad("{}", MaxFileSize)},
		"over.interface.json":  {Data: pad("{}", MaxFileSize+1)},
	}
	res := scanWith(t, newRecorder(t, fsys, wagons.Options{}), wagons.Options{})
	d := res.List.Diagnostics
	// A description of exactly the limit is read, and the reader refuses it;
	// the test fixes only that.
	for i := range d {
		if d[i].Code == "wagons.description-invalid" {
			d[i].Line, d[i].Message = 0, "read"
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

func TestPermissionFailures(t *testing.T) {
	// The tests run as root in the container, where file modes deny nothing,
	// so the refusals come from a file system that returns fs.ErrPermission.
	base := fstest.MapFS{
		"app/a.py":                  {Data: []byte("declare A\ndeclare Sample sample.interface.json\n")},
		"app/b.py":                  {Data: []byte("declare B\n")},
		"app/sub/c.py":              {Data: []byte("declare C\n")},
		"app/sample.interface.json": {Data: sample(t)},
	}
	for _, tc := range []struct {
		name string
		deny string // a path and the call refused on it
		want []finding
		rows []string
	}{
		{"a source file", "open app/b.py", []finding{{"wagons.path-unreadable", "b.py", 0, "the file cannot be read"}}, []string{"a.py:1:A", "a.py:2:Sample", "sub/c.py:1:C"}},
		{"a directory", "readdir app/sub", []finding{{"wagons.path-unreadable", "sub", 0, "the directory cannot be read"}}, []string{"a.py:1:A", "a.py:2:Sample", "b.py:1:B"}},
		{"a description", "open app/sample.interface.json", []finding{{"wagons.description-unreadable", "a.py", 2, `the description "sample.interface.json" cannot be read`}}, []string{"a.py:1:A", "b.py:1:B", "sub/c.py:1:C"}},
		{"the starting directory's listing", "readdir app", []finding{{"wagons.root-unreadable", "", 0, `the directory "app" cannot be read`}}, []string{}},
		{"the starting directory's Lstat", "lstat app", []finding{{"wagons.root-unreadable", "", 0, `the directory "app" cannot be read`}}, []string{}},
	} {
		res := scanWith(t, denied{base, map[string]bool{tc.deny: true}}, wagons.Options{Dir: "app"})
		checkFindings(t, res.List.Diagnostics, tc.want...)
		if got := interfaces(res.List); !slices.Equal(got, tc.rows) {
			t.Errorf("%s: rows %q, want %q", tc.name, got, tc.rows)
		}
	}
}

func TestCancellation(t *testing.T) {
	fsys := fstest.MapFS{"a/x.py": {Data: []byte("declare X\n")}, "b/y.py": {Data: []byte("declare Y sample.interface.json\n")}, "b/sample.interface.json": {Data: sample(t)}}
	t.Run("before the walk", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		res, d, err := scan(ctx, fsys, wagons.Options{}, []source.Language{lines()})
		if res != nil || d != nil || !errors.Is(err, context.Canceled) {
			t.Errorf("got %v, %v, %v", res, d, err)
		}
	})
	for _, at := range []string{".", "a", "a/x.py", "b/y.py"} {
		t.Run("during the walk, at "+at, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			res, d, err := scan(ctx, cancelAt{fsys, at, cancel}, wagons.Options{}, []source.Language{lines()})
			if res != nil || d != nil || !errors.Is(err, context.Canceled) {
				t.Errorf("got %v, %v, %v", res, d, err)
			}
		})
	}
	// The last operation of a scan, whatever it is, may be the one the context
	// ends in: nothing after it would notice.
	for _, tc := range []struct {
		name, at string
		fsys     fstest.MapFS
		opts     wagons.Options
	}{
		{"the last source file", "x.py", fstest.MapFS{"x.py": {Data: []byte("declare X\n")}}, wagons.Options{}},
		{"the last description", "sample.interface.json", fstest.MapFS{"x.py": {Data: []byte("declare - sample.interface.json\n")}, "sample.interface.json": {Data: sample(t)}}, wagons.Options{}},
		{"the last directory", "empty", fstest.MapFS{"empty": {Mode: fs.ModeDir}}, wagons.Options{}},
		{"the root's own listing", ".", fstest.MapFS{"note": {}}, wagons.Options{}},
		{"a starting path that is refused", ".", fstest.MapFS{"note": {}}, wagons.Options{Dir: "gone"}},
	} {
		t.Run("in the last operation, "+tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			res, d, err := scan(ctx, cancelAt{tc.fsys, tc.at, cancel}, tc.opts, []source.Language{lines()})
			if res != nil || d != nil || !errors.Is(err, context.Canceled) {
				t.Errorf("got %v, %v, %v", res, d, err)
			}
		})
	}
}

// cancelAt cancels the scan's context when the scan lists or opens one path.
type cancelAt struct {
	fs.FS
	at     string
	cancel context.CancelFunc
}

func (c cancelAt) Open(name string) (fs.File, error) {
	if name == c.at {
		c.cancel()
	}
	return c.FS.Open(name)
}

func (c cancelAt) ReadDir(name string) ([]fs.DirEntry, error) {
	if name == c.at {
		c.cancel()
	}
	return fs.ReadDir(c.FS, name)
}

func TestDigestIsSHA256OfTheBytes(t *testing.T) {
	tool, err := exec.LookPath("sha256sum")
	if err != nil {
		t.Skip("sha256sum is not installed, so the digest is not compared with it")
	}
	dir := filepath.Join(casesDir, "roots-nested", "tree", "app")
	out, err := exec.Command(tool, filepath.Join(dir, "sample.interface.json")).Output()
	if err != nil {
		t.Fatal(err)
	}
	fsys := fstest.MapFS{"s.py": {Data: []byte("declare Sample sample.interface.json\n")}, "sample.interface.json": {Data: sample(t)}}
	res := scanWith(t, fsys, wagons.Options{})
	if len(res.List.Wagons) != 1 || res.List.Wagons[0].Description == nil {
		t.Fatalf("rows %+v", res.List.Wagons)
	}
	want := "sha256:" + strings.Fields(string(out))[0]
	if got := res.List.Wagons[0].Description.Digest; got != want {
		t.Errorf("digest %s, sha256sum gives %s", got, want)
	}
}

func TestFileFindingsGetTheirPath(t *testing.T) {
	lang := lines()
	lang.Recognize = func([]byte) source.File {
		return source.File{Findings: []diag.Diagnostic{source.BadForm(source.Position{Line: 2, Column: 3})}}
	}
	res, _, err := scan(context.Background(), fstest.MapFS{"x/y.py": {Data: []byte("")}}, wagons.Options{}, []source.Language{lang})
	if err != nil {
		t.Fatal(err)
	}
	checkFindings(t, res.List.Diagnostics, finding{"wagons.marker-malformed", "x/y.py", 2, "the marker is not in a form the SDK documents"})
}

// TestDescriptionNameLength: a declaration or caller with no name of its own
// takes the description's name, which must also fit in 128 characters.
func TestDescriptionNameLength(t *testing.T) {
	named := func(n int) []byte {
		return []byte(strings.Replace(string(sample(t)), `"name": "Sample"`, `"name": "`+strings.Repeat("A", n)+`"`, 1))
	}
	long := "the interface name is longer than 128 characters"
	for _, tc := range []struct {
		name, text string
		want       []finding
		rows, refs int
	}{
		{"a declaration, 128 characters: listed", "declare - n128.interface.json", nil, 1, 0},
		{"a declaration, 129 characters: refused", "declare - n129.interface.json", []finding{{"wagons.name-invalid", "s.py", 1, long}}, 0, 0},
		{"a caller, 128 characters: a reference", "call - n128.interface.json", nil, 0, 1},
		{"a caller, 129 characters: refused", "call - n129.interface.json", []finding{{"wagons.name-invalid", "s.py", 1, long}}, 0, 0},
	} {
		fsys := fstest.MapFS{
			"s.py":                {Data: []byte(tc.text + "\n")},
			"n128.interface.json": {Data: named(128)},
			"n129.interface.json": {Data: named(129)},
		}
		res := scanWith(t, fsys, wagons.Options{})
		checkFindings(t, res.List.Diagnostics, tc.want...)
		if len(res.List.Wagons) != tc.rows || len(res.References) != tc.refs {
			t.Errorf("%s: rows %v, references %v", tc.name, res.List.Wagons, res.References)
		}
		if tc.rows == 1 && res.List.Wagons[0].Interface != strings.Repeat("A", 128) {
			t.Errorf("%s: interface %q", tc.name, res.List.Wagons[0].Interface)
		}
	}
}

// TestExceptedSuffix: a file that ends in a suffix its language excepts is
// not that language's: it is not opened and gives nothing.
func TestExceptedSuffix(t *testing.T) {
	fsys := fstest.MapFS{
		"a.py":       {Data: []byte("declare A\n")},
		"b.skip.py":  {Data: []byte("declare B\n")},
		"skip.py":    {Data: []byte("declare C\n")},
		"d/.skip.py": {Data: []byte("declare D\n")},
	}
	rec := newRecorder(t, fsys, wagons.Options{})
	res := scanWith(t, rec, wagons.Options{})
	checkFindings(t, res.List.Diagnostics)
	if got := interfaces(res.List); !slices.Equal(got, []string{"a.py:1:A", "skip.py:1:C"}) {
		t.Errorf("rows %q", got)
	}
	if rec.opened["b.skip.py"] != 0 || rec.opened["d/.skip.py"] != 0 {
		t.Errorf("opened %v", rec.opened)
	}
}

// TestGenerated: a declaration that states the version and digest its code
// was generated from is refused when the description is not that one, after
// the name is checked, and gives neither a row nor a reference.
func TestGenerated(t *testing.T) {
	other := strings.Replace(string(sample(t)), `"version": "1.0.0"`, `"version": "1.0.1"`, 1)
	changed := strings.Replace(string(sample(t)), `"ping"`, `"pong"`, 1)
	stale := func(file string, line int) finding {
		return finding{"wagons.generated-stale", file, line,
			`the module was generated from another version or other bytes of the description "sample.interface.json"`}
	}
	for _, tc := range []struct {
		name, text, desc string
		want             []finding
		rows, refs       int
	}{
		{"the version and digest it states", "declare Sample sample.interface.json 1.0.0 " + sampleDigest, string(sample(t)), nil, 1, 0},
		{"a caller that states them", "call Sample sample.interface.json 1.0.0 " + sampleDigest, string(sample(t)), nil, 0, 1},
		{"no version and digest stated", "declare Sample sample.interface.json", string(sample(t)), nil, 1, 0},
		{"another version", "declare Sample sample.interface.json 1.0.0 " + sampleDigest, other, []finding{stale("s.py", 1)}, 0, 0},
		{"the same version and other bytes", "declare Sample sample.interface.json 1.0.0 " + sampleDigest, changed, []finding{stale("s.py", 1)}, 0, 0},
		{"another version, a caller", "call Sample sample.interface.json 1.0.0 " + sampleDigest, other, []finding{stale("s.py", 1)}, 0, 0},
		{"the same version and other bytes, a caller", "call Sample sample.interface.json 1.0.0 " + sampleDigest, changed, []finding{stale("s.py", 1)}, 0, 0},
		{"a version that is the digest's", "declare Sample sample.interface.json " + sampleDigest + " 1.0.0", string(sample(t)), []finding{stale("s.py", 1)}, 0, 0},
		{"another name first", "declare Billing sample.interface.json 9.9.9 sha256:x", string(sample(t)),
			[]finding{{"wagons.name-mismatch", "s.py", 1, `the marker declares "Billing" and its description names "Sample"`}}, 0, 0},
		{"a description that is not valid first", "declare Sample sample.interface.json 9.9.9 sha256:x", `{"name": "A", "name": "B"}`,
			[]finding{{"wagons.description-invalid", "sample.interface.json", 0, ""}}, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fsys := fstest.MapFS{"s.py": {Data: []byte(tc.text + "\n")}, "sample.interface.json": {Data: []byte(tc.desc)}}
			res := scanWith(t, fsys, wagons.Options{})
			got := findings(res.List.Diagnostics)
			for i := range got {
				if got[i].code == "wagons.description-invalid" { // its message and line are the reader's
					got[i].message, got[i].line = "", 0
				}
			}
			if !slices.Equal(got, append([]finding{}, tc.want...)) {
				t.Errorf("findings\n got %+v\nwant %+v", got, tc.want)
			}
			if len(res.List.Wagons) != tc.rows || len(res.References) != tc.refs {
				t.Errorf("%d rows and %d references, want %d and %d", len(res.List.Wagons), len(res.References), tc.rows, tc.refs)
			}
		})
	}
}
