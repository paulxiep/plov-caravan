package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/paulxiep/caravan"
	"github.com/paulxiep/caravan/wagons"
)

// TestMain runs the command itself, as its own process, when the variable is
// set: the tests see what a shell sees.
func TestMain(m *testing.M) {
	if os.Getenv("CARAVAN_TEST_RUN_MAIN") != "" {
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

type result struct {
	stdout, stderr string
	code           int
}

func runIn(t *testing.T, dir string, args ...string) result {
	t.Helper()
	cmd := exec.Command(os.Args[0], args...)
	cmd.Dir = dir
	// The race detector otherwise waits a second before each process ends.
	cmd.Env = append(os.Environ(), "CARAVAN_TEST_RUN_MAIN=1", "GORACE=atexit_sleep_ms=0")
	var out, errs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errs
	err := cmd.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	return result{out.String(), errs.String(), cmd.ProcessState.ExitCode()}
}

func wagonsIn(t *testing.T, dir string, args ...string) result {
	t.Helper()
	return runIn(t, dir, append([]string{"wagons"}, args...)...)
}

const casesDir = "../../testdata/wagons/cases"

func expected(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(casesDir, name, "expected.json"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func write(t *testing.T, root, name, text string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// copyTree copies the files of from into to, over any of the same name.
func copyTree(t *testing.T, from, to string) {
	t.Helper()
	err := filepath.WalkDir(from, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(from, p)
		if err != nil {
			return err
		}
		b, err := os.ReadFile(p)
		write(t, to, filepath.ToSlash(rel), string(b))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func link(t *testing.T, target, at string) {
	t.Helper()
	if err := os.Symlink(target, at); err != nil {
		t.Fatal(err)
	}
}

// onLinux skips a test of links, or of names other systems do not have: the
// format claims them for Linux only.
func onLinux(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("links and these file names are claimed for Linux only")
	}
}

const declares = "from caravan_rpc import wagon\n@wagon\nclass Billing: pass\n"

// TestWagonsCases: from each case's tree, --json prints the expected records
// byte for byte, nothing goes to standard error, and the exit status says
// whether a record holds an error.
func TestWagonsCases(t *testing.T) {
	entries, err := os.ReadDir(casesDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		raw, err := os.ReadFile(filepath.Join(casesDir, e.Name(), "case.json"))
		if err != nil {
			t.Fatal(err)
		}
		var c struct{ Dir, Exclude []string }
		if err := json.Unmarshal(raw, &c); err != nil {
			t.Fatal(err)
		}
		args := []string{"--json"}
		for _, x := range c.Exclude {
			args = append(args, "--exclude", x)
		}
		want := result{stdout: expected(t, e.Name())}
		if strings.Contains(want.stdout, `"severity":"error"`) {
			want.code = 1
		}
		if got := wagonsIn(t, filepath.Join(casesDir, e.Name(), "tree"), append(args, c.Dir...)...); got != want {
			t.Errorf("%s: got %+v\nwant %+v", e.Name(), got, want)
		}
	}
}

// TestWagonsManyLanguages: one run over two roots, one inside the other, of a
// tree with Python, Rust, TypeScript and Go, an excluded directory, generated
// callers and links below the root. The records are the hand-written ones of
// the case the tree starts from: nothing that was added gives a row.
func TestWagonsManyLanguages(t *testing.T) {
	onLinux(t)
	tree, outside := t.TempDir(), t.TempDir()
	for _, c := range []string{"roles-by-content", "other-languages"} {
		copyTree(t, filepath.Join(casesDir, c, "tree"), tree)
	}
	write(t, outside, "elsewhere.py", declares)
	link(t, outside, filepath.Join(tree, "linked"))
	link(t, filepath.Join(outside, "elsewhere.py"), filepath.Join(tree, "linked.py"))
	write(t, tree, "vendor/billing.py", declares)

	records := strings.SplitAfter(expected(t, "roles-by-content"), "\n")
	outer := strings.Replace(records[0], `"excluded":[]`, `"excluded":["vendor"]`, 1)
	want := result{stdout: outer + records[2]}
	if got := wagonsIn(t, tree, "--json", "--exclude", "vendor", ".", "mixed"); got != want {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
}

// TestWagonsRoots: a root that cannot be opened stops no other root, and each
// root is named exactly as given.
func TestWagonsRoots(t *testing.T) {
	onLinux(t)
	top := t.TempDir()
	write(t, top, "work/app/billing.py", declares)
	write(t, top, "work/app/cache/old.py", declares)
	write(t, top, "work/file.txt", "")
	write(t, top, "other/odd:name/billing.py", declares)
	write(t, top, "other/app/billing.py", declares)
	work := filepath.Join(top, "work")
	link(t, "app", filepath.Join(work, "alias"))
	link(t, "../other/app", filepath.Join(work, "far"))

	const row = `{"description":null,"file":"billing.py","interface":"Billing","language":"python","line":2}`
	const cached = `,{"description":null,"file":"cache/old.py","interface":"Billing","language":"python","line":2}`
	record := func(root, excluded, finding, rows string) string {
		return `{"diagnostics":[` + finding + `],"excluded":[` + excluded + `],"format":"build.caravanserai.wagons","root":"` + root + `","schemaVersion":"0.1.0","wagons":[` + rows + "]}\n"
	}
	unreadable := func(message, hint string) string {
		if hint != "" {
			hint = `"hint":"` + hint + `",`
		}
		return `{"code":"wagons.root-unreadable",` + hint + `"message":"` + message + `","severity":"error"}`
	}
	linked := func(at string) string {
		return unreadable(`the directory \"`+at+`\" is a symbolic link`, "name the real directory")
	}
	app := record("app", "", "", row+cached)
	for _, c := range []struct {
		name   string
		args   []string
		stdout string
		code   int
	}{
		{"as given", []string{"./app/", "app//", work + "/app"},
			record("./app/", "", "", row+cached) + record("app//", "", "", row+cached) + record(work+"/app", "", "", row+cached), 0},
		{"given twice", []string{"app", "app"}, app + app, 0},
		{"above the working directory", []string{"../other/app"}, record("../other/app", "", "", row), 0},
		{"a name no record path may hold", []string{"../other/odd:name"}, record("../other/odd:name", "", "", row), 0},
		{"missing between two good ones", []string{"app", "nowhere/app", "../other/app"},
			app + record("nowhere/app", "", unreadable(`there is no directory \"nowhere\"`, ""), "") + record("../other/app", "", "", row), 1},
		{"a file", []string{"file.txt"}, record("file.txt", "", unreadable(`\"file.txt\" is not a directory`, ""), ""), 1},
		{"a link", []string{"alias"}, record("alias", "", linked("alias"), ""), 1},
		{"a link with a slash after it", []string{"./alias/"}, record("./alias/", "", linked("./alias"), ""), 1},
		{"a link collapsed by ..", []string{"far/../app"}, record("far/../app", "", linked("far"), ""), 1},
		{"a link in an absolute path", []string{work + "/alias"}, record(work+"/alias", "", linked(work+"/alias"), ""), 1},
		{"exclusions in the frame of the directories", []string{"--exclude", "app/cache/.", "--exclude", work + "/app/cache", "--exclude", "x/../y", "app", "."},
			record("app", `"cache"`, "", row) + record(".", `"app/cache","y"`, "",
				`{"description":null,"file":"app/billing.py","interface":"Billing","language":"python","line":2}`), 0},
		{"an excluded root is not opened", []string{"--exclude", "nowhere", "nowhere/deep"}, record("nowhere/deep", `"."`, "", ""), 0},
		{"an odd exclusion outside the root", []string{"--exclude", "a:b", "app"}, app, 0},
	} {
		want := result{stdout: c.stdout, code: c.code}
		if got := wagonsIn(t, work, append([]string{"--json"}, c.args...)...); got != want {
			t.Errorf("%s: got %+v\nwant %+v", c.name, got, want)
		}
	}
}

// TestWagonsWorkingDirectory: the current directory is reached through a
// link, so it has two names, and ".." from it is the parent of the real one.
// An exclusion leaves out the same directory of every root, by whichever name
// it is written; no other link is resolved.
func TestWagonsWorkingDirectory(t *testing.T) {
	onLinux(t)
	top, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"real/vendor/a.py", "sub/b.py", "app/sub/c.py"} {
		write(t, top, f, declares)
	}
	link(t, "../real", filepath.Join(top, "app", "inlink"))
	link(t, "../real", filepath.Join(top, "app", "other"))
	link(t, ".", filepath.Join(top, "real", "same"))
	beside, inside := top+"/app/inlink", top+"/real/same"

	// run starts the command in shell as a shell does, which says in PWD how
	// the directory was reached, and returns "excluded: files" per record.
	run := func(shell string, args ...string) (records []string, stdout string, code int) {
		t.Helper()
		cmd := exec.Command(os.Args[0], append([]string{"wagons", "--json"}, args...)...)
		cmd.Dir = shell
		cmd.Env = append(os.Environ(), "CARAVAN_TEST_RUN_MAIN=1", "GORACE=atexit_sleep_ms=0", "PWD="+shell)
		out, err := cmd.Output()
		var exit *exec.ExitError
		if err != nil && !errors.As(err, &exit) {
			t.Fatal(err)
		}
		for dec := json.NewDecoder(bytes.NewReader(out)); dec.More(); {
			var r struct {
				Excluded []string
				Wagons   []struct{ File string }
			}
			if err := dec.Decode(&r); err != nil {
				t.Fatal(err)
			}
			var files []string
			for _, w := range r.Wagons {
				files = append(files, w.File)
			}
			records = append(records, strings.Join(r.Excluded, " ")+": "+strings.Join(files, " "))
		}
		return records, string(out), cmd.ProcessState.ExitCode()
	}

	const all = "app/sub/c.py real/vendor/a.py sub/b.py"
	roots := []string{".", top + "/real", "..", "vendor"}
	for _, c := range []struct {
		shell, exclude string
		want           [4]string // for each of roots
	}{
		{beside, beside + "/vendor", [4]string{"vendor: ", "vendor: ", "real/vendor: app/sub/c.py sub/b.py", ".: "}},
		{beside, beside + "/../inlink/vendor/", [4]string{"vendor: ", "vendor: ", "real/vendor: app/sub/c.py sub/b.py", ".: "}},
		{beside, top + "/real/vendor", [4]string{"vendor: ", "vendor: ", "real/vendor: app/sub/c.py sub/b.py", ".: "}},
		{beside, "vendor", [4]string{"vendor: ", "vendor: ", "real/vendor: app/sub/c.py sub/b.py", ".: "}},
		{inside, inside + "/vendor", [4]string{"vendor: ", "vendor: ", "real/vendor: app/sub/c.py sub/b.py", ".: "}},
		{beside, beside, [4]string{".: ", ".: ", "real: app/sub/c.py sub/b.py", ".: "}},
		{beside, beside + "/gone", [4]string{"gone: vendor/a.py", "gone: vendor/a.py", "real/gone: " + all, ": a.py"}},
		{beside, top + "/app/sub", [4]string{": vendor/a.py", ": vendor/a.py", "app/sub: real/vendor/a.py sub/b.py", ": a.py"}},
		{beside, beside + "/../sub", [4]string{": vendor/a.py", ": vendor/a.py", "app/sub: real/vendor/a.py sub/b.py", ": a.py"}},
		{beside, "../sub", [4]string{": vendor/a.py", ": vendor/a.py", "sub: app/sub/c.py real/vendor/a.py", ": a.py"}},
		// Another link to the same place, and a name that only begins alike.
		{beside, top + "/app/other/vendor", [4]string{": vendor/a.py", ": vendor/a.py", "app/other/vendor: " + all, ": a.py"}},
		{beside, beside + "2/vendor", [4]string{": vendor/a.py", ": vendor/a.py", "app/inlink2/vendor: " + all, ": a.py"}},
	} {
		got, _, code := run(c.shell, append([]string{"--exclude", c.exclude}, roots...)...)
		if code != 0 || strings.Join(got, "\n") != strings.Join(c.want[:], "\n") {
			t.Errorf("in %s, --exclude %s: exit %d, got %q, want %q", c.shell, c.exclude, code, got, c.want)
		}
	}

	// A root that is a link, or is named through the link, is still refused.
	if got, out, code := run(beside, "--exclude", beside+"/vendor", beside, "same"); code != 1 ||
		strings.Join(got, "\n") != "vendor: \n: " || strings.Count(out, "is a symbolic link") != 2 {
		t.Errorf("linked roots: exit %d, %s", code, out)
	}
	if _, out, code := run(beside, "--exclude", beside+"/a:b", "."); code != 2 || out != "" {
		t.Errorf("an exclusion no record can hold: exit %d, %s", code, out)
	}
}

// TestWagonsNoWorkingDirectory: a current directory that is gone is not an
// invalid command line.
func TestWagonsNoWorkingDirectory(t *testing.T) {
	onLinux(t)
	gone := filepath.Join(t.TempDir(), "gone")
	if err := os.Mkdir(gone, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/bin/sh", "-c", `rmdir "$PWD" && exec "$0" wagons --json --exclude x .`, os.Args[0])
	cmd.Dir = gone
	cmd.Env = append(os.Environ(), "CARAVAN_TEST_RUN_MAIN=1")
	out, _ := cmd.CombinedOutput()
	if code := cmd.ProcessState.ExitCode(); code != 1 || !strings.HasPrefix(string(out), "caravan wagons: the current directory cannot be found") {
		t.Errorf("exit %d: %s", code, out)
	}
}

// TestWagonsBytes: names that need care in JSON come out of the process as
// the library's own encoding.
func TestWagonsBytes(t *testing.T) {
	onLinux(t)
	root := t.TempDir()
	for _, name := range []string{"<a>&b", "quote\"d", "tab\there", "line\u2028sep\u2029", "café", "del\x7f", "𝒳"} {
		write(t, root, name+".py", declares)
	}
	list, _, err := caravan.ListWagons(context.Background(), os.DirFS(root), wagons.Options{})
	if err != nil {
		t.Fatal(err)
	}
	record, err := wagons.Encode(list)
	if err != nil || len(list.Wagons) != 7 {
		t.Fatalf("%d rows, %v", len(list.Wagons), err)
	}
	if got := wagonsIn(t, root, "--json"); got != (result{stdout: string(record)}) {
		t.Errorf("got %+v\nwant %s", got, record)
	}
}

// TestWagonsInvalid: an invalid command line exits 2 with the usage on
// standard error, and prints and scans nothing.
func TestWagonsInvalid(t *testing.T) {
	root := t.TempDir()
	write(t, root, "billing.py", declares)
	cases := []struct {
		says string
		args []string
	}{
		{"flag provided but not defined: -jsn", []string{"--jsn"}},
		{"flag needs an argument: -exclude", []string{"--exclude"}},
		{"it names no directory", []string{"--exclude", "", "."}},
		{"a directory argument is empty", []string{".", ""}},
		{"the argument --json starts with a dash; options go before the directories", []string{".", "--json"}},
		{"it starts with a dash; write ./--json", []string{"--exclude", "--json", "."}},
		{"it starts with a dash; write ./--", []string{"--exclude", "--", ".", "-x"}},
	}
	if runtime.GOOS == "linux" {
		cases = append(cases, []struct {
			says string
			args []string
		}{
			{`--exclude "a:b" cannot be written in the record`, []string{"--exclude", "a:b", "."}},
			{`--exclude "a\\b" cannot be written in the record`, []string{"--exclude", `a\b`, "."}},
			{`--exclude "\xff" cannot be written in the record`, []string{"--exclude", "\xff", "."}},
			{`the directory "\xff" is not UTF-8`, []string{".", "\xff"}},
		}...)
	}
	for _, c := range cases {
		got := wagonsIn(t, root, c.args...)
		if got.code != 2 || got.stdout != "" || !strings.HasPrefix(got.stderr, "caravan wagons: ") ||
			!strings.Contains(got.stderr, c.says) || !strings.HasSuffix(got.stderr, "\n\n"+wagonsUsage) {
			t.Errorf("%q: got %+v", c.args, got)
		}
	}
}

func TestWagonsHelp(t *testing.T) {
	for _, arg := range []string{"--help", "-h"} {
		if got := wagonsIn(t, t.TempDir(), arg); got != (result{stdout: wagonsUsage}) {
			t.Errorf("%s: got %+v", arg, got)
		}
	}
	if !strings.Contains(wagonsUsage, "caravan wagons --exclude .venv .") {
		t.Error("the help does not show how to exclude a virtual environment")
	}
	for _, want := range []string{"caravan wagons --exclude node_modules --exclude dist .", "caravan wagons --exclude vendor .", "over 4194304 bytes", "makes the list incomplete"} {
		if !strings.Contains(wagonsUsage, want) {
			t.Errorf("the help does not say %q", want)
		}
	}
	if got := runIn(t, t.TempDir(), "--help"); got.code != 0 || !strings.Contains(got.stdout, "\n  wagons ") {
		t.Errorf("caravan --help: got %+v", got)
	}
}

// TestWagonsListing: without --json the rows go to standard output and the
// findings to standard error, each file named from the working directory.
func TestWagonsListing(t *testing.T) {
	root := t.TempDir()
	write(t, root, "app/billing.py", declares)
	write(t, root, "app/inner.py", "from caravan_rpc import wagon\ndef f():\n    @wagon\n    class Inner: pass\n")
	write(t, root, "lib/README", "")
	got := wagonsIn(t, root, "app", "lib", "nowhere")
	file := func(name string) string { return filepath.Join("app", name) }
	want := "app: 1 wagon\n  Billing  python  " + file("billing.py") + ":2  no description\nlib: no wagons\nnowhere: no wagons, incomplete\n"
	if got.code != 1 || got.stdout != want || !strings.HasPrefix(got.stderr, file("inner.py")+":3:5: warning: ") {
		t.Errorf("got %+v\nwant %s", got, want)
	}
}

func TestPrefixes(t *testing.T) {
	for dir, want := range map[string]string{
		".": ".", "a": "a", "./a//b/": ". ./a ./a//b", "a/../b": "a a/.. a/../b", "/": "", "/a/b": "/a /a/b", "../x": ".. ../x",
	} {
		if got := strings.Join(prefixes(dir), " "); got != want {
			t.Errorf("prefixes(%q) = %q, want %q", dir, got, want)
		}
	}
}
