package resolve

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"testing/fstest"

	"github.com/paulxiep/caravan/internal/tree"
)

func sourceTree() fs.FS { return os.DirFS(filepath.Join("..", "..", "testdata", "source")) }

// shown is what a directory that was listed and holds these manifests gives.
func shown(path string, manifests, languages []string) sourceFacts {
	return sourceFacts{Asked: true, At: tree.Result{State: tree.Directory, At: path}, Manifests: manifests, Languages: languages}
}

// stopped is what a walk that ended in another state gives.
func stopped(state tree.State, path string) sourceFacts {
	return sourceFacts{Asked: true, At: tree.Result{State: state, At: path}}
}

func TestReadSource(t *testing.T) {
	for _, want := range []sourceFacts{
		shown("python", []string{"pyproject.toml"}, []string{"python"}),
		shown("python-requirements", []string{"requirements.txt"}, []string{"python"}),
		shown("python-both", []string{"pyproject.toml", "requirements.txt"}, []string{"python"}),
		shown("rust", []string{"Cargo.toml"}, []string{"rust"}),
		shown("javascript", []string{"package.json"}, []string{"javascript"}),
		shown("typescript", []string{"package.json", "tsconfig.json"}, []string{"typescript"}),
		shown("go", []string{"go.mod"}, []string{"go"}),
		shown("two-manifests", []string{"Cargo.toml", "package.json"}, []string{"rust", "javascript"}),
		shown("nested/services/api", []string{"go.mod"}, []string{"go"}),
		shown("none", nil, nil),
		shown("tsconfig-alone", nil, nil),
		shown("manifest-is-a-directory", nil, nil),
		shown("nested", nil, nil),
		shown(".", nil, nil),
		stopped(tree.Missing, "absent"),
		stopped(tree.Missing, "Python"),
		stopped(tree.NotDirectory, "none/notes.txt"),
	} {
		for name, fsys := range map[string]fs.FS{"with Lstat": sourceTree(), "with Open alone": openAlone{sourceTree()}} {
			if got := readSource(fsys, want.At.At); !reflect.DeepEqual(got, want) {
				t.Errorf("%s, %s: %+v, want %+v", want.At.At, name, got, want)
			}
		}
	}
	if _, ok := sourceTree().(fs.ReadLinkFS); !ok {
		t.Error("the tree on disk has no Lstat, so only one of the two shapes was tested")
	}
}

// openAlone hides everything of a file system but Open.
type openAlone struct{ fsys fs.FS }

func (o openAlone) Open(name string) (fs.File, error) { return o.fsys.Open(name) }

// noting has Lstat and writes down each operation. Those in fails are refused,
// and with all set every one is.
type noting struct {
	files fstest.MapFS
	fails []string
	all   bool
	made  []string
}

func (n *noting) note(operation string) error {
	n.made = append(n.made, operation)
	if n.all || slices.Contains(n.fails, operation) {
		return errors.New("refused")
	}
	return nil
}

func (n *noting) Open(name string) (fs.File, error) {
	if err := n.note("open " + name); err != nil {
		return nil, err
	}
	return n.files.Open(name)
}

func (n *noting) Lstat(name string) (fs.FileInfo, error) {
	if err := n.note("lstat " + name); err != nil {
		return nil, err
	}
	return n.files.Lstat(name)
}

func (n *noting) ReadLink(name string) (string, error) {
	if err := n.note("readlink " + name); err != nil {
		return "", err
	}
	return n.files.ReadLink(name)
}

func TestReadSourceOperations(t *testing.T) {
	text := &fstest.MapFile{Data: []byte("text\n")}
	link := func(to string) *fstest.MapFile {
		return &fstest.MapFile{Data: []byte(to), Mode: fs.ModeSymlink}
	}
	files := fstest.MapFS{
		"apps/api/go.mod":        text,
		"apps/api/main.go":       text,
		"apps/linked/go.mod":     link("../api/go.mod"),
		"apps/linked/Cargo.toml": text,
		"apps/web/package.json":  text,
		"apps/web/tsconfig.json": link("../api/go.mod"),
		"apps/pipe/Cargo.toml":   {Mode: fs.ModeNamedPipe},
		"leaf":                   link("apps/api"),
		"up":                     link("apps"),
		"file":                   text,
	}
	for _, tc := range []struct {
		name  string
		path  string
		fails []string
		want  sourceFacts
		opens []string // the same for both shapes
	}{
		{
			name: "a manifest is seen and not opened", path: "apps/api",
			want:  shown("apps/api", []string{"go.mod"}, []string{"go"}),
			opens: []string{"open .", "open apps", "open apps/api"},
		},
		{
			name: "a manifest that is a link is none", path: "apps/linked",
			want:  shown("apps/linked", []string{"Cargo.toml"}, []string{"rust"}),
			opens: []string{"open .", "open apps", "open apps/linked"},
		},
		{
			name: "nor is a linked tsconfig.json", path: "apps/web",
			want:  shown("apps/web", []string{"package.json"}, []string{"javascript"}),
			opens: []string{"open .", "open apps", "open apps/web"},
		},
		{
			name: "nor is a pipe", path: "apps/pipe", want: shown("apps/pipe", nil, nil),
			opens: []string{"open .", "open apps", "open apps/pipe"},
		},
		{
			name: "the root", path: ".", want: shown(".", nil, nil),
			opens: []string{"open ."},
		},
		{
			name: "missing", path: "apps/none", want: stopped(tree.Missing, "apps/none"),
			opens: []string{"open .", "open apps"},
		},
		{
			name: "a link as the leaf", path: "leaf", want: stopped(tree.Link, "leaf"),
			opens: []string{"open ."},
		},
		{
			name: "a link as a parent", path: "up/api", want: stopped(tree.Link, "up"),
			opens: []string{"open ."},
		},
		{
			name: "a file", path: "file", want: stopped(tree.NotDirectory, "file"),
			opens: []string{"open ."},
		},
		{
			name: "a listing that fails", path: "apps/api", fails: []string{"open apps/api"},
			want:  stopped(tree.Unreadable, "apps/api"),
			opens: []string{"open .", "open apps", "open apps/api"},
		},
		{name: "a sibling", path: "../billing"},
		{name: "the parent", path: ".."},
	} {
		for _, shape := range []string{"with Lstat", "with Open alone"} {
			rec := &noting{files: files, fails: tc.fails}
			var fsys fs.FS = rec
			if shape == "with Open alone" {
				fsys = openAlone{rec}
			}
			if got := readSource(fsys, tc.path); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("%s, %s: %+v, want %+v", tc.name, shape, got, tc.want)
			}
			if !slices.Equal(rec.made, tc.opens) {
				t.Errorf("%s, %s: operations %q, want %q", tc.name, shape, rec.made, tc.opens)
			}
		}
	}
}

// With no file system nothing is known, and a path that leaves the root gives
// the same from one that fails every operation, as nothing is asked of it. A
// path inside shows that such a file system does refuse.
func TestReadSourceAsksNothing(t *testing.T) {
	for _, path := range []string{"python", ".", "../billing", ".."} {
		if got := readSource(nil, path); !reflect.DeepEqual(got, sourceFacts{}) {
			t.Errorf("no file system, %s: %+v", path, got)
		}
	}
	refusing := &noting{all: true}
	for _, path := range []string{"../billing", "..", "../../a/b"} {
		if got := readSource(refusing, path); !reflect.DeepEqual(got, sourceFacts{}) || refusing.made != nil {
			t.Errorf("%s: %+v after %q", path, got, refusing.made)
		}
	}
	if got, want := readSource(refusing, "app"), stopped(tree.Unreadable, "."); !reflect.DeepEqual(got, want) {
		t.Errorf("app: %+v, want %+v", got, want)
	}
}

func TestDetectable(t *testing.T) {
	for language, want := range map[string]bool{
		"python": true, "rust": true, "javascript": true, "typescript": true, "go": true,
		"java": false, "scala": false, "kotlin": false, "c++": false, "": false,
	} {
		if got := detectable(language); got != want {
			t.Errorf("%q: %v", language, got)
		}
	}
}
