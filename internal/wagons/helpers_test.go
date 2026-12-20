package wagons

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/wagons/source"
	"github.com/paulxiep/caravan/wagons"
)

// lines is a recognizer for the scan's own tests, so that they do not depend
// on a language's marker rules. Files end in ".py". Each line
//
//	declare NAME [PATH [VERSION DIGEST]]
//	call NAME PATH [VERSION DIGEST]
//
// is a declaration at column 1 of that line. NAME "-" states no name, and
// NAME '""' an empty one. Files named *.skip.py are not its files.
// Every other line is ignored.
func lines() source.Language {
	valid := regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	return source.Language{
		Name:       "test",
		Extensions: []string{".py"},
		Except:     []string{".skip.py"},
		ValidName:  valid.MatchString,
		Recognize: func(data []byte) source.File {
			var f source.File
			for i, line := range strings.Split(string(data), "\n") {
				w := strings.Fields(line)
				if len(w) < 2 || (w[0] != "declare" && w[0] != "call") {
					continue
				}
				d := source.Declaration{Name: w[1], Markers: []source.Position{{Line: i + 1, Column: 1}}}
				if d.Name == "-" {
					d.Name, d.Unnamed = "", true
				} else if d.Name == `""` {
					d.Name = ""
				}
				if w[0] == "call" {
					d.Role = source.Calls
				}
				if len(w) > 2 {
					p := w[2]
					d.Description = &p
				}
				if len(w) > 4 {
					d.Generated = &source.Generated{Version: w[3], Digest: w[4]}
				}
				f.Declarations = append(f.Declarations, d)
			}
			return f
		},
	}
}

// sample returns the bytes of the kit's minimal description, Sample 1.0.0.
func sample(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile("../../testdata/wagons/cases/roots-nested/tree/app/sample.interface.json")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

const sampleDigest = "sha256:5e3d9db7912eaecd3ab152b407430aea24ee04bb44da49a94f0d34c9467ee0cc"

// scanWith scans with the test recognizer and fails on an error.
func scanWith(t *testing.T, fsys fs.FS, opts wagons.Options) *Result {
	t.Helper()
	res, diags, err := scan(context.Background(), fsys, opts, []source.Language{lines()})
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if !slices.Equal(diags, res.List.Diagnostics) {
		t.Errorf("the returned diagnostics are not the record's")
	}
	return res
}

// finding is the part of a diagnostic a test states.
type finding struct {
	code, file string
	line       int
	message    string
}

func findings(d diag.Diagnostics) []finding {
	out := []finding{}
	for _, x := range d {
		out = append(out, finding{x.Code, x.File, x.Line, x.Message})
	}
	return out
}

func checkFindings(t *testing.T, got diag.Diagnostics, want ...finding) {
	t.Helper()
	if want == nil {
		want = []finding{}
	}
	if g := findings(got); !slices.Equal(g, want) {
		t.Errorf("findings\n got %+v\nwant %+v", g, want)
	}
}

// interfaces lists the rows as "file:line:interface".
func interfaces(l *wagons.List) []string {
	out := []string{}
	for _, w := range l.Wagons {
		out = append(out, w.File+":"+strconv.Itoa(w.Line)+":"+w.Interface)
	}
	return out
}

// recorder wraps a file system and fails the test on any listing, open or
// Lstat the published rules forbid; a forbidden call is refused, not passed
// on. What it allows is derived from the underlying file system and the
// options, by the rules stated here, never from the scan:
//
//   - Lstat: only the starting directory and its leading components.
//   - Listing: a directory at or below the root, reached from the root
//     through directories only (no link, a writable name, not excluded),
//     the root's own components being directories and not links. When parents
//     is set (a file system without Lstat), the root's leading components may
//     be listed too.
//   - Opening: a regular file with a writable name in a directory that may be
//     listed, not excluded, named *.py, *.rs, *.ts, *.js, *.mjs (not *.d.ts),
//     *.go (not *_test.go and base name not starting with "_" or "."), or *.java, or
//     named *.interface.json and mentioned by name in the text of some such
//     source file that may be opened.
//   - Each directory is listed at most once and each file opened at most once.
type recorder struct {
	t       *testing.T
	fsys    fs.ReadLinkFS
	root    string
	exclude map[string]bool // in the file system's frame
	parents bool
	listed  map[string]int
	opened  map[string]int
	named   []string // the text of the source files that may be opened
}

func newRecorder(t *testing.T, fsys fs.FS, opts wagons.Options) *recorder {
	t.Helper()
	rl, ok := fsys.(fs.ReadLinkFS)
	if !ok {
		t.Fatal("the recorder needs a file system with Lstat")
	}
	root := opts.Dir
	if root == "" {
		root = "."
	}
	r := &recorder{t: t, fsys: rl, root: root, exclude: map[string]bool{}, listed: map[string]int{}, opened: map[string]int{}}
	for _, e := range opts.Exclude {
		r.exclude[e] = true
	}
	r.collect()
	return r
}

// collect reads, from the underlying file system, every source file the scan
// may open, for the rule on descriptions.
func (r *recorder) collect() {
	if !r.mayList(r.root) {
		return
	}
	pending := []string{r.root}
	for len(pending) > 0 {
		dir := pending[0]
		pending = pending[1:]
		entries, err := fs.ReadDir(r.fsys, dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			p := e.Name()
			if dir != "." {
				p = dir + "/" + p
			}
			switch {
			case r.mayList(p):
				pending = append(pending, p)
			case isSource(p) && r.mayRead(p):
				if b, err := fs.ReadFile(r.fsys, p); err == nil {
					r.named = append(r.named, string(b))
				}
			}
		}
	}
}

func (r *recorder) lstat(p string) (fs.FileMode, bool) {
	info, err := r.fsys.Lstat(p)
	if err != nil {
		return 0, false
	}
	return info.Mode().Type(), true
}

// prefixes returns "a", "a/b", "a/b/c" for "a/b/c"; nothing for ".".
func prefixes(p string) []string {
	if p == "." {
		return nil
	}
	var out []string
	parts := strings.Split(p, "/")
	for i := range parts {
		out = append(out, strings.Join(parts[:i+1], "/"))
	}
	return out
}

func (r *recorder) excluded(p string) bool {
	if r.exclude["."] {
		return true
	}
	for _, q := range prefixes(p) {
		if r.exclude[q] {
			return true
		}
	}
	return false
}

// mayList is the listing rule.
func (r *recorder) mayList(p string) bool {
	if r.excluded(r.root) || r.excluded(p) {
		return false
	}
	if p != r.root && r.root != "." && !strings.HasPrefix(p, r.root+"/") {
		return false
	}
	for _, q := range prefixes(p) {
		mode, ok := r.lstat(q)
		if !ok || mode&fs.ModeSymlink != 0 || !mode.IsDir() || !writableName(q[strings.LastIndexByte(q, '/')+1:]) {
			return false
		}
	}
	return true
}

// mayRead is the rule every opened file follows: a regular file with a
// writable name, not excluded, in a directory that may be listed.
func (r *recorder) mayRead(p string) bool {
	dir, name := ".", p
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		dir, name = p[:i], p[i+1:]
	}
	mode, ok := r.lstat(p)
	return ok && mode.IsRegular() && writableName(name) && !r.excluded(p) && r.mayList(dir)
}

// isSource is the rule on which files a scan may open as source: the
// languages' extensions, respecting suffix and prefix exclusions.
func isSource(p string) bool {
	base := p[strings.LastIndexByte(p, '/')+1:]
	if strings.HasSuffix(base, ".go") {
		return !strings.HasSuffix(base, "_test.go") && !strings.HasPrefix(base, "_") && !strings.HasPrefix(base, ".")
	}
	for _, ext := range []string{".py", ".rs", ".ts", ".js", ".mjs", ".java"} {
		if strings.HasSuffix(base, ext) {
			return !strings.HasSuffix(base, ".d.ts")
		}
	}
	return false
}

// mayOpen is the rule on opening: a source file, or a description some source
// file's text names.
func (r *recorder) mayOpen(p string) bool {
	if !r.mayRead(p) {
		return false
	}
	if isSource(p) {
		return true
	}
	if !strings.HasSuffix(p, ".interface.json") {
		return false
	}
	name := p[strings.LastIndexByte(p, '/')+1:]
	for _, text := range r.named {
		if strings.Contains(text, name) {
			return true
		}
	}
	return false
}

func (r *recorder) Open(name string) (fs.File, error) {
	if mode, ok := r.lstat(name); ok && mode.IsDir() {
		return r.list(name, func() (fs.File, error) { return r.fsys.Open(name) })
	}
	r.opened[name]++
	if !r.mayOpen(name) {
		r.t.Errorf("the scan opened %q, which the rules forbid", name)
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrPermission}
	}
	if r.opened[name] > 1 {
		r.t.Errorf("the scan opened %q %d times", name, r.opened[name])
	}
	return r.fsys.Open(name)
}

func (r *recorder) ReadDir(name string) ([]fs.DirEntry, error) {
	var entries []fs.DirEntry
	_, err := r.list(name, func() (fs.File, error) {
		var err error
		entries, err = fs.ReadDir(r.fsys, name)
		return nil, err
	})
	return entries, err
}

func (r *recorder) list(name string, do func() (fs.File, error)) (fs.File, error) {
	r.listed[name]++
	allowed := r.mayList(name)
	if !allowed && r.parents {
		allowed = name == "." || slices.Contains(prefixes(r.root), name)
	}
	if !allowed {
		r.t.Errorf("the scan listed %q, which the rules forbid", name)
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrPermission}
	}
	if r.listed[name] > 1 && !r.parents {
		r.t.Errorf("the scan listed %q %d times", name, r.listed[name])
	}
	return do()
}

func (r *recorder) Lstat(name string) (fs.FileInfo, error) {
	if name != r.root && !slices.Contains(prefixes(r.root), name) {
		r.t.Errorf("the scan examined %q, which is not a component of the starting directory", name)
	}
	return r.fsys.Lstat(name)
}

func (r *recorder) ReadLink(name string) (string, error) {
	r.t.Errorf("the scan read the link %q", name)
	return "", &fs.PathError{Op: "readlink", Path: name, Err: fs.ErrPermission}
}

// withoutLstat hides Lstat and ReadLink, so the scan checks the starting
// directory by listings.
type withoutLstat struct{ r *recorder }

func (w withoutLstat) Open(name string) (fs.File, error)          { return w.r.Open(name) }
func (w withoutLstat) ReadDir(name string) ([]fs.DirEntry, error) { return w.r.ReadDir(name) }

// reversed lists every directory in reverse order, through a recorder.
type reversed struct{ *recorder }

func (r reversed) ReadDir(name string) ([]fs.DirEntry, error) {
	e, err := r.recorder.ReadDir(name)
	slices.Reverse(e)
	return e, err
}

// denied refuses with fs.ErrPermission each call it names, "op path", with op
// open, readdir or lstat.
type denied struct {
	fs.FS
	paths map[string]bool
}

func (d denied) refuse(op, name string) error {
	if d.paths[op+" "+name] {
		return &fs.PathError{Op: op, Path: name, Err: fs.ErrPermission}
	}
	return nil
}

func (d denied) Open(name string) (fs.File, error) {
	if err := d.refuse("open", name); err != nil {
		return nil, err
	}
	return d.FS.Open(name)
}

func (d denied) ReadDir(name string) ([]fs.DirEntry, error) {
	if err := d.refuse("readdir", name); err != nil {
		return nil, err
	}
	return fs.ReadDir(d.FS, name)
}

func (d denied) Lstat(name string) (fs.FileInfo, error) {
	if err := d.refuse("lstat", name); err != nil {
		return nil, err
	}
	return fs.Lstat(d.FS, name)
}

func (d denied) ReadLink(name string) (string, error) { return fs.ReadLink(d.FS, name) }

// mapOf copies a directory of the host into a MapFS, links as links.
func mapOf(t *testing.T, dir string) fstest.MapFS {
	t.Helper()
	m := fstest.MapFS{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil || rel == "." {
			return err
		}
		info, err := os.Lstat(p)
		if err != nil {
			return err
		}
		f := &fstest.MapFile{Mode: info.Mode()}
		switch {
		case info.Mode()&fs.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			f.Data = []byte(target)
		case info.Mode().IsRegular():
			if f.Data, err = os.ReadFile(p); err != nil {
				return err
			}
		}
		m[filepath.ToSlash(rel)] = f
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// equalBytes reports a difference between two records with both in full.
func equalBytes(t *testing.T, what string, got, want []byte) {
	t.Helper()
	if !bytes.Equal(got, want) {
		t.Errorf("%s\n got %s\nwant %s", what, got, want)
	}
}
