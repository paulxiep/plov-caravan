package tree

import (
	"errors"
	"io/fs"
	"path"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

// recorder has Lstat. It writes down each operation, and fails those named in
// fails.
type recorder struct {
	files fstest.MapFS
	fails map[string]error
	made  []string
}

func (r *recorder) note(operation string) error {
	r.made = append(r.made, operation)
	return r.fails[operation]
}

func (r *recorder) Open(name string) (fs.File, error) {
	if err := r.note("open " + name); err != nil {
		return nil, err
	}
	return r.files.Open(name)
}

func (r *recorder) Lstat(name string) (fs.FileInfo, error) {
	if err := r.note("lstat " + name); err != nil {
		return nil, err
	}
	return r.files.Lstat(name)
}

func (r *recorder) ReadLink(name string) (string, error) {
	if err := r.note("readlink " + name); err != nil {
		return "", err
	}
	return r.files.ReadLink(name)
}

// openOnly hides everything but Open.
type openOnly struct{ r *recorder }

func (o openOnly) Open(name string) (fs.File, error) { return o.r.Open(name) }

// resolving has an Lstat that follows links.
type resolving struct{ *recorder }

func (r resolving) Lstat(name string) (fs.FileInfo, error) { return fs.Stat(r.files, name) }

// folding finds a name in any letter case, as some disks do. Its files have
// names in lower case.
type folding struct{ *recorder }

func (f folding) Open(name string) (fs.File, error) { return f.recorder.Open(strings.ToLower(name)) }

func (f folding) Lstat(name string) (fs.FileInfo, error) {
	return f.recorder.Lstat(strings.ToLower(name))
}

func files() fstest.MapFS {
	return fstest.MapFS{
		"app/inner/main.py": {Data: []byte("pass\n")},
		"file":              {Data: []byte("text\n")},
		"leaf":              {Data: []byte("app/inner"), Mode: fs.ModeSymlink},
		"up":                {Data: []byte("app"), Mode: fs.ModeSymlink},
		"dangling":          {Data: []byte("nowhere"), Mode: fs.ModeSymlink},
		"pipe":              {Mode: fs.ModeNamedPipe},
	}
}

// below puts every file under a directory.
func below(dir string, files fstest.MapFS) fstest.MapFS {
	out := fstest.MapFS{}
	for name, file := range files {
		out[dir+"/"+name] = file
	}
	return out
}

func sub(t *testing.T, fsys fs.FS, dir string) fs.FS {
	t.Helper()
	out, err := fs.Sub(fsys, dir)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// shapes are the file systems a walk may be given. Each holds the same files;
// one made by fs.Sub reaches them below the directory p of another.
var shapes = []struct {
	name  string
	below string // where the recorder has the files
	make  func(*testing.T, *recorder) fs.FS
}{
	{"with Lstat", "", func(_ *testing.T, r *recorder) fs.FS { return r }},
	{"with Open alone", "", func(_ *testing.T, r *recorder) fs.FS { return openOnly{r} }},
	{"with an Lstat that follows links", "", func(_ *testing.T, r *recorder) fs.FS { return resolving{r} }},
	{"below one with Lstat", "p", func(t *testing.T, r *recorder) fs.FS { return sub(t, r, "p") }},
	{"below one with Open alone", "p", func(t *testing.T, r *recorder) fs.FS { return sub(t, openOnly{r}, "p") }},
}

// The result and the operations are the same for every shape, and no operation
// is another than opening a directory to list it.
func TestList(t *testing.T) {
	for _, tc := range []struct {
		name, path string
		fails      string // the directory whose listing fails
		want       Result
		lists      []string // the directories listed, in order
	}{
		{name: "the root", path: ".", want: Result{Directory, "."}, lists: []string{"."}},
		{name: "a directory", path: "app/inner", want: Result{Directory, "app/inner"}, lists: []string{".", "app", "app/inner"}},
		{name: "missing", path: "none/inner", want: Result{Missing, "none"}, lists: []string{"."}},
		{name: "missing further in", path: "app/none", want: Result{Missing, "app/none"}, lists: []string{".", "app"}},
		{name: "another letter case", path: "App", want: Result{Missing, "App"}, lists: []string{"."}},
		{name: "a link as the leaf", path: "leaf", want: Result{Link, "leaf"}, lists: []string{"."}},
		{name: "a link as a parent", path: "up/inner", want: Result{Link, "up"}, lists: []string{"."}},
		{name: "a link to nothing", path: "dangling", want: Result{Link, "dangling"}, lists: []string{"."}},
		{name: "a file", path: "file", want: Result{NotDirectory, "file"}, lists: []string{"."}},
		{name: "a file as a parent", path: "file/inner", want: Result{NotDirectory, "file"}, lists: []string{"."}},
		{name: "a pipe", path: "pipe", want: Result{NotDirectory, "pipe"}, lists: []string{"."}},
		{name: "a listing that fails", path: "app/inner", fails: "app/inner", want: Result{Unreadable, "app/inner"}, lists: []string{".", "app", "app/inner"}},
		{name: "a parent's listing fails", path: "app/inner", fails: "app", want: Result{Unreadable, "app"}, lists: []string{".", "app"}},
		{name: "the root's listing fails", path: "app", fails: ".", want: Result{Unreadable, "."}, lists: []string{"."}},
		{name: "a sibling", path: "../billing", want: Result{Outside, "../billing"}},
		{name: "the parent", path: "..", want: Result{Outside, ".."}},
		{name: "from the top", path: "/app", want: Result{Outside, "/app"}},
		{name: "not in its shortest form", path: "app/../file", want: Result{Outside, "app/../file"}},
		{name: "empty", path: "", want: Result{Outside, ""}},
	} {
		for _, shape := range shapes {
			rec := &recorder{files: files(), fails: map[string]error{}}
			if shape.below != "" {
				rec.files = below(shape.below, rec.files)
			}
			opening := func(dir string) string { return "open " + path.Join(shape.below, dir) }
			if tc.fails != "" {
				rec.fails[opening(tc.fails)] = errors.New("refused")
			}
			var made []string
			for _, dir := range tc.lists {
				made = append(made, opening(dir))
			}
			entries, got := List(shape.make(t, rec), tc.path)
			if got != tc.want {
				t.Errorf("%s, %s: %v, want %v", tc.name, shape.name, got, tc.want)
			}
			if (len(entries) > 0) != (tc.want.State == Directory) {
				t.Errorf("%s, %s: entries %v", tc.name, shape.name, entries)
			}
			if !slices.Equal(rec.made, made) {
				t.Errorf("%s, %s: operations %q, want %q", tc.name, shape.name, rec.made, made)
			}
		}
	}
}

// Check leaves the directory itself unlisted, for a caller that lists it later.
func TestCheckDoesNotList(t *testing.T) {
	rec := &recorder{files: files()}
	if got := Check(rec, "app/inner"); got != (Result{Directory, "app/inner"}) {
		t.Errorf("got %v", got)
	}
	if want := []string{"open .", "open app"}; !slices.Equal(rec.made, want) {
		t.Errorf("operations %q, want %q", rec.made, want)
	}
	rec.made = nil
	if got := Check(rec, "."); got != (Result{Directory, "."}) || rec.made != nil {
		t.Errorf("the root: %v after %q", got, rec.made)
	}
}

// The control of the two shapes above whose Lstat follows links: a walk that
// takes the word of Lstat does pass through a link there, as the leaf and as a
// parent, and Check does not.
func TestLstatCanFollowLinks(t *testing.T) {
	for name, fsys := range map[string]fs.FS{
		"an Lstat that follows links":     resolving{&recorder{files: files()}},
		"fs.Sub of one with Open alone":   sub(t, openOnly{&recorder{files: below("p", files())}}, "p"),
		"fs.Sub of fs.Sub of such a tree": sub(t, sub(t, openOnly{&recorder{files: below("p/q", files())}}, "p"), "q"),
	} {
		for path, link := range map[string]string{"leaf": "leaf", "up/inner": "up"} {
			if got := CheckByLstat(fsys, path); got != (Result{Directory, path}) {
				t.Errorf("%s, %s: by Lstat %v, so this shows nothing", name, path, got)
			}
			if got := Check(fsys, path); got != (Result{Link, link}) {
				t.Errorf("%s, %s: %v, want the link at %s", name, path, got, link)
			}
		}
	}
}

// Where the disk finds a name in any letter case, Check still goes by the name
// as it is written, and CheckByLstat by the disk.
func TestLetterCase(t *testing.T) {
	fsys := folding{&recorder{files: files()}}
	for path, want := range map[string]Result{
		"app/inner": {Directory, "app/inner"},
		"App/inner": {Missing, "App"},
		"app/Inner": {Missing, "app/Inner"},
	} {
		if got := Check(fsys, path); got != want {
			t.Errorf("%s: %v, want %v", path, got, want)
		}
		if got := CheckByLstat(fsys, path); got != (Result{Directory, path}) {
			t.Errorf("%s: by Lstat %v", path, got)
		}
	}
}

func TestCheckByLstat(t *testing.T) {
	for _, tc := range []struct {
		name, path string
		fails      string
		want       Result
		made       []string
	}{
		{name: "the root", path: ".", want: Result{Directory, "."}},
		{name: "a directory", path: "app/inner", want: Result{Directory, "app/inner"}, made: []string{"lstat app", "lstat app/inner"}},
		{name: "missing", path: "none/inner", want: Result{Missing, "none"}, made: []string{"lstat none"}},
		{name: "a link as the leaf", path: "leaf", want: Result{Link, "leaf"}, made: []string{"lstat leaf"}},
		{name: "a link as a parent", path: "up/inner", want: Result{Link, "up"}, made: []string{"lstat up"}},
		{name: "a file as a parent", path: "file/inner", want: Result{NotDirectory, "file"}, made: []string{"lstat file"}},
		{name: "Lstat fails", path: "app/inner", fails: "lstat app", want: Result{Unreadable, "app"}, made: []string{"lstat app"}},
		{name: "a sibling", path: "../billing", want: Result{Outside, "../billing"}},
	} {
		rec := &recorder{files: files(), fails: map[string]error{tc.fails: errors.New("refused")}}
		if got := CheckByLstat(rec, tc.path); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
		if !slices.Equal(rec.made, tc.made) {
			t.Errorf("%s: operations %q, want %q", tc.name, rec.made, tc.made)
		}
	}
	rec := &recorder{files: files()}
	if got := CheckByLstat(openOnly{rec}, "app/inner"); got != (Result{Directory, "app/inner"}) || !slices.Equal(rec.made, []string{"open .", "open app"}) {
		t.Errorf("with Open alone: %v after %q", got, rec.made)
	}
}
