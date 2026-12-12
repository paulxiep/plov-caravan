//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/paulxiep/caravan/conformance/wire/description"
)

// bound is how long a test waits for a step before it fails. It is a bound on
// failure, never a means of ordering: every overlap below is ordered by
// channels and pipes.
const bound = 2 * time.Minute

// helperEnv makes the test binary act as a helper process instead of running
// the tests: "flock", "publish", "format" or "crowd" (see TestMain).
const helperEnv = "CARAVAN_DESCRIBE_TEST_HELPER"

func TestMain(m *testing.M) {
	switch os.Getenv(helperEnv) {
	case "":
		// The temporary directories live in one directory of the tests' own,
		// so that a test that lets another user reach its files changes
		// permissions only inside it.
		dir, err := os.MkdirTemp("", "describe-test-")
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(3)
		}
		os.Setenv("TMPDIR", dir)
		code := m.Run()
		os.RemoveAll(dir)
		os.Exit(code)
	case "flock":
		os.Exit(helperFlock(os.Args[1]))
	case "publish":
		os.Exit(helperPublish(os.Args[1], os.Args[2]))
	case "format":
		os.Exit(helperFormat(os.Args[1], os.Args[2]))
	case "crowd":
		n, _ := strconv.Atoi(os.Args[2])
		os.Exit(helperCrowd(os.Args[1], n, os.Args[3]))
	default:
		fmt.Fprintf(os.Stderr, "unknown helper %q\n", os.Getenv(helperEnv))
		os.Exit(3)
	}
}

// helperFlock takes a plain flock on the file at lockFile, prints "locked",
// and holds it until a line arrives on stdin. It leaves the file in place.
func helperFlock(lockFile string) int {
	f, err := os.OpenFile(lockFile, os.O_RDWR|os.O_CREATE, 0o666)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 3
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 3
	}
	fmt.Println("locked")
	bufio.NewReader(os.Stdin).ReadString('\n')
	return 0
}

// helperPublish publishes a description at version under the description
// lock, as an export given a version does: it prints "waiting" if the lock is
// held, replaces the file by a rename, gives the lock up and prints
// "done <version>".
func helperPublish(path, version string) int {
	hookLockWait = func() { fmt.Println("waiting") }
	name := lockPath(path)
	f, err := takeLock(name, os.Stderr)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 3
	}
	defer releaseLock(name, f)
	tmp := path + ".publish"
	if err := os.WriteFile(tmp, sample(version), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 3
	}
	if err := os.Rename(tmp, path); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 3
	}
	fmt.Println("done " + version)
	return 0
}

// helperFormat runs format --write on path with the protocol every overlap
// helper follows: "waiting" once if the lock is held; at point ("after-read",
// "before-replace" or "none") "paused", then one line read from stdin; at the
// end "done <version>" or "refused <message>", and the command's status.
func helperFormat(path, point string) int {
	in := bufio.NewReader(os.Stdin)
	var once, waited sync.Once
	pause := func() {
		once.Do(func() {
			fmt.Println("paused")
			in.ReadString('\n')
		})
	}
	hookLockWait = func() { waited.Do(func() { fmt.Println("waiting") }) }
	hookAfterRead = func() {
		if point == "after-read" {
			pause()
		}
	}
	hookBeforeRename = func() {
		if point == "before-replace" {
			pause()
		}
	}
	var errOut bytes.Buffer
	code := run([]string{"format", "--write", path}, io.Discard, &errOut)
	os.Stderr.Write(errOut.Bytes())
	if code != 0 {
		msg, _, _ := strings.Cut(errOut.String(), "\n")
		fmt.Println("refused " + msg)
		return code
	}
	data, err := os.ReadFile(path)
	if err != nil {
		fmt.Println("refused " + err.Error())
		return 2
	}
	d, err := description.Read(data)
	if err != nil {
		fmt.Println("refused " + err.Error())
		return 1
	}
	fmt.Println("done " + d.Version.String())
	return 0
}

// helperCrowd takes and gives up the lock of the description at path n
// times. Inside, it creates marker exclusively and removes it again: if the
// marker is already there, another process is inside too, and it prints
// "overlap" and fails.
func helperCrowd(path string, n int, marker string) int {
	name := lockPath(path)
	for range n {
		f, err := takeLock(name, io.Discard)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 3
		}
		m, err := os.OpenFile(marker, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			fmt.Println("overlap")
			return 1
		}
		m.Write([]byte("inside"))
		m.Close()
		os.ReadFile(path)
		if err := os.Remove(marker); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 3
		}
		releaseLock(name, f)
	}
	fmt.Println("done")
	return 0
}

// sample is an accepted description of the interface Sample at version.
func sample(version string) []byte {
	return []byte("{\n  \"format\": \"build.caravanserai.interface\",\n  \"methods\": [\n    {\n      \"name\": \"ping\",\n      \"params\": []\n    }\n  ],\n  \"name\": \"Sample\",\n  \"schemaVersion\": \"0.1.0\",\n  \"version\": \"" + version + "\"\n}\n")
}

func withBOM(b []byte) []byte { return append([]byte("\xef\xbb\xbf"), b...) }

func withCRLF(b []byte) []byte { return bytes.ReplaceAll(b, []byte("\n"), []byte("\r\n")) }

// fixture is a description directory inside a temporary directory with no
// symbolic link in its path.
type fixture struct {
	root, dir, file string
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	fx := fixture{root: root, dir: root + "/d", file: root + "/d/s.interface.json"}
	if err := os.Mkdir(fx.dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return fx
}

// lockPath is the lock file beside the description, as the rule names it,
// written out here rather than computed by the code under test.
func (f fixture) lockPath() string { return f.dir + "/.caravan-description.lock" }

func (f fixture) write(t *testing.T, b []byte) {
	t.Helper()
	if err := os.WriteFile(f.file, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func (f fixture) read(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile(f.file)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// entries lists the description's directory.
func (f fixture) entries(t *testing.T) []string {
	t.Helper()
	list, err := os.ReadDir(f.dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range list {
		names = append(names, e.Name())
	}
	return names
}

// onlyTheDescription fails unless the directory holds the description and
// the entries the test made there itself: no lock file, no temporary file.
func (f fixture) onlyTheDescription(t *testing.T, made ...string) {
	t.Helper()
	want := append([]string{filepath.Base(f.file)}, made...)
	slices.Sort(want)
	if names := f.entries(t); !slices.Equal(names, want) {
		t.Fatalf("the directory holds %q; want %q", names, want)
	}
}

// setHooks installs the test seam for one test.
func setHooks(t *testing.T, wait, afterRead, beforeRename func()) {
	hookLockWait, hookAfterRead, hookBeforeRename = wait, afterRead, beforeRename
	t.Cleanup(func() {
		hookLockWait, hookLocked, hookAfterRead, hookTempWritten, hookBeforeRename = nil, nil, nil, nil, nil
	})
}

type result struct {
	code           int
	stdout, stderr string
}

// formatAsync runs format --write in a goroutine.
func formatAsync(path string) <-chan result {
	ch := make(chan result, 1)
	go func() {
		var out, errOut bytes.Buffer
		code := run([]string{"format", "--write", path}, &out, &errOut)
		ch <- result{code, out.String(), errOut.String()}
	}()
	return ch
}

func await[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(bound):
		t.Fatalf("%s: not within %v", what, bound)
		panic("unreachable")
	}
}

// proc is a helper process driven through its standard input and output.
type proc struct {
	name   string
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	lines  chan string
	exited chan struct{}
	code   int
	stderr bytes.Buffer
}

func startProc(t *testing.T, name string, env []string, argv ...string) *proc {
	t.Helper()
	return startCmd(t, name, exec.Command(argv[0], argv[1:]...), env)
}

// startProcAs starts the process under the user and group id uid.
func startProcAs(t *testing.T, name string, uid uint32, env []string, argv ...string) *proc {
	t.Helper()
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uid, Gid: uid}}
	return startCmd(t, name, cmd, env)
}

func startCmd(t *testing.T, name string, cmd *exec.Cmd, env []string) *proc {
	t.Helper()
	cmd.Env = append(os.Environ(), env...)
	p := &proc{name: name, cmd: cmd, lines: make(chan string, 1024), exited: make(chan struct{})}
	cmd.Stderr = &p.stderr
	var err error
	if p.stdin, err = cmd.StdinPipe(); err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	go func() {
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			p.lines <- sc.Text()
		}
		close(p.lines)
		cmd.Wait()
		p.code = cmd.ProcessState.ExitCode()
		close(p.exited)
	}()
	t.Cleanup(p.reap)
	return p
}

// reap kills the process if it is still running and waits for it.
func (p *proc) reap() {
	select {
	case <-p.exited:
	default:
		p.cmd.Process.Kill()
		<-p.exited
	}
}

// fail ends the test, with the process's standard error once it has ended.
func (p *proc) fail(t *testing.T, format string, args ...any) {
	t.Helper()
	p.reap()
	t.Fatalf("%s: %s; its stderr:\n%s", p.name, fmt.Sprintf(format, args...), p.stderr.String())
}

// next returns the process's next line ("" and false once it has ended).
func (p *proc) next(t *testing.T) (string, bool) {
	t.Helper()
	select {
	case line, ok := <-p.lines:
		return line, ok
	case <-time.After(bound):
		p.fail(t, "printed nothing within %v", bound)
		return "", false
	}
}

// expect reads the process's next line and fails unless it is want.
func (p *proc) expect(t *testing.T, want string) {
	t.Helper()
	line, ok := p.next(t)
	if !ok {
		p.fail(t, "ended before printing %q", want)
	}
	if line != want {
		p.fail(t, "printed %q, want %q", line, want)
	}
}

func (p *proc) release(t *testing.T) {
	t.Helper()
	if _, err := io.WriteString(p.stdin, "\n"); err != nil {
		p.fail(t, "release: %v", err)
	}
}

func (p *proc) running() bool {
	select {
	case <-p.exited:
		return false
	default:
		return true
	}
}

// finish waits for the process to end and returns its status.
func (p *proc) finish(t *testing.T) int {
	t.Helper()
	select {
	case <-p.exited:
		return p.code
	case <-time.After(bound):
		p.fail(t, "did not end within %v", bound)
		return -1
	}
}

func testBinary(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return exe
}

// TestLockFileBesideTheDescription: the lock file is
// <directory>/.caravan-description.lock for every spelling of the path. With
// a plain flock held on it by another process, format --write says so once,
// waits without reading or changing the description, and completes once the
// lock is released; nothing is left behind.
func TestLockFileBesideTheDescription(t *testing.T) {
	fx := newFixture(t)
	for _, d := range []string{fx.dir + "/sub", fx.root + "/e"} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(fx.dir, fx.root+"/dirlink"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(fx.dir+"/sub", fx.root+"/e/inner"); err != nil {
		t.Fatal(err)
	}
	t.Chdir(fx.dir)
	spellings := []struct{ name, path, lock string }{
		{"absolute", fx.file, fx.dir + "/.caravan-description.lock"},
		{"relative", "s.interface.json", "./.caravan-description.lock"},
		{"through sub/..", fx.dir + "/sub/../s.interface.json", fx.dir + "/sub/../.caravan-description.lock"},
		{"through a link to the directory", fx.root + "/dirlink/s.interface.json", fx.root + "/dirlink/.caravan-description.lock"},
		{"through inner/.., inner a link to a subdirectory", fx.root + "/e/inner/../s.interface.json", fx.root + "/e/inner/../.caravan-description.lock"},
	}
	for _, s := range spellings {
		t.Run(s.name, func(t *testing.T) {
			before := withCRLF(sample("2.0.0"))
			fx.write(t, before)
			holder := startProc(t, "flock holder", []string{helperEnv + "=flock"}, testBinary(t), fx.lockPath())
			holder.expect(t, "locked")

			waiting := make(chan struct{})
			var reads atomic.Int32
			setHooks(t, func() { close(waiting) }, func() { reads.Add(1) }, nil)
			done := formatAsync(s.path)
			select {
			case <-waiting:
			case r := <-done:
				t.Fatalf("format --write did not wait for the lock: %+v", r)
			case <-time.After(bound):
				t.Fatalf("format --write did not report the lock held within %v", bound)
			}
			if n := reads.Load(); n != 0 {
				t.Fatalf("format --write read the file %d times while the lock was held", n)
			}
			if !bytes.Equal(fx.read(t), before) {
				t.Fatal("the file changed while the lock was held")
			}

			holder.release(t)
			if code := holder.finish(t); code != 0 {
				holder.fail(t, "exit %d", code)
			}
			r := await(t, done, "format --write after the lock was released")
			said := "describe: waiting for the lock file " + s.lock + ": another process holds it\n"
			if r.code != 0 || r.stdout != "" || r.stderr != said {
				t.Fatalf("format --write: %+v; want exit 0 and stderr %q", r, said)
			}
			if !bytes.Equal(fx.read(t), sample("2.0.0")) {
				t.Fatal("the file is not formatted")
			}
			fx.onlyTheDescription(t, "sub")
		})
	}
}

// TestPublisherWaitsForFormatter: a formatter paused after its first read
// and, separately, immediately before its rename holds the lock; a process
// publishing a new version under the lock waits, and in the end the new
// version stands. The two have different TMPDIR values, one of them missing:
// nothing in the environment matters.
func TestPublisherWaitsForFormatter(t *testing.T) {
	for _, point := range []string{"after-read", "before-replace"} {
		t.Run(point, func(t *testing.T) {
			fx := newFixture(t)
			if err := os.Mkdir(fx.root+"/other", 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("TMPDIR", fx.root+"/nothere")
			fx.write(t, withBOM(sample("2.0.0")))
			paused, resume := make(chan struct{}), make(chan struct{})
			var once sync.Once
			pause := func() {
				once.Do(func() {
					close(paused)
					<-resume
				})
			}
			if point == "after-read" {
				setHooks(t, nil, pause, nil)
			} else {
				setHooks(t, nil, nil, pause)
			}
			done := formatAsync(fx.file)
			await(t, paused, "the formatter pausing")

			pub := startProc(t, "publisher", []string{helperEnv + "=publish", "TMPDIR=" + fx.root + "/other"}, testBinary(t), fx.file, "3.0.0")
			pub.expect(t, "waiting")
			if !pub.running() {
				pub.fail(t, "ended while the formatter held the lock")
			}
			close(resume)
			if r := await(t, done, "the formatter"); r.code != 0 || r.stderr != "" {
				t.Fatalf("format --write: %+v", r)
			}
			pub.expect(t, "done 3.0.0")
			if code := pub.finish(t); code != 0 {
				pub.fail(t, "exit %d", code)
			}
			if !bytes.Equal(fx.read(t), sample("3.0.0")) {
				t.Fatalf("the file ends as %q; want the published 3.0.0", fx.read(t))
			}
			fx.onlyTheDescription(t)
		})
	}
}

// TestNothingLeftBehind: whatever way format --write ends, neither the lock
// file nor a temporary file remains.
func TestNothingLeftBehind(t *testing.T) {
	cases := []struct {
		name string
		file []byte // nil: no description
		code int
	}{
		{"written", withBOM(sample("2.0.0")), 0},
		{"already in exact form", sample("2.0.0"), 0},
		{"refused with a diagnostic", []byte("{"), 1},
		{"no file to read", nil, 2},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fx := newFixture(t)
			if c.file != nil {
				fx.write(t, c.file)
			}
			if code, _, errOut := call("format", "--write", fx.file); code != c.code {
				t.Fatalf("format --write: exit %d %q, want %d", code, errOut, c.code)
			}
			if c.file == nil {
				if names := fx.entries(t); len(names) != 0 {
					t.Fatalf("the directory holds %q; want nothing", names)
				}
				return
			}
			fx.onlyTheDescription(t)
		})
	}
}

// TestKilledHolderLeavesTheLockFile: a formatter killed while it holds the
// lock leaves the lock file behind, unlocked; the next command takes it at
// once, without waiting, and removes it.
func TestKilledHolderLeavesTheLockFile(t *testing.T) {
	fx := newFixture(t)
	fx.write(t, withBOM(sample("2.0.0")))
	p := startProc(t, "go formatter", []string{helperEnv + "=format"}, testBinary(t), fx.file, "after-read")
	p.expect(t, "paused")
	named, err := os.OpenFile(fx.lockPath(), os.O_RDWR, 0)
	if err != nil {
		t.Fatalf("the lock file beside the description: %v", err)
	}
	err = syscall.Flock(int(named.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	named.Close()
	if !errors.Is(err, syscall.EWOULDBLOCK) {
		t.Fatalf("the paused formatter does not hold the lock: flock gave %v", err)
	}
	p.cmd.Process.Kill()
	p.finish(t)
	if _, err := os.Stat(fx.lockPath()); err != nil {
		t.Fatalf("the killed formatter's lock file is gone: %v", err)
	}

	waited := false
	setHooks(t, func() { waited = true }, nil, nil)
	if r := await(t, formatAsync(fx.file), "the next formatter"); r.code != 0 || r.stderr != "" {
		t.Fatalf("format --write: %+v", r)
	}
	if waited {
		t.Fatal("the next formatter found the lock held")
	}
	if !bytes.Equal(fx.read(t), sample("2.0.0")) {
		t.Fatal("the file is not formatted")
	}
	fx.onlyTheDescription(t)
}

// TestWaiterChecksTheLockFileAgain: A holds the lock and B waits on the same
// lock file. A replaces the description, removes the lock file and ends; B's
// lock is granted on the removed file. Before B checks it, C creates a new
// lock file and goes in. B must find that the file it locked is no longer
// the lock file, start again and wait for C: never two inside.
func TestWaiterChecksTheLockFileAgain(t *testing.T) {
	fx := newFixture(t)
	fx.write(t, withBOM(sample("2.0.0")))
	a := startProc(t, "A", []string{helperEnv + "=format"}, testBinary(t), fx.file, "before-replace")
	a.expect(t, "paused")

	waits := make(chan struct{}, 8)
	locked, resumeB := make(chan struct{}), make(chan struct{})
	inside := make(chan struct{}, 8)
	var lockedOnce sync.Once
	setHooks(t, func() { waits <- struct{}{} }, func() { inside <- struct{}{} }, nil)
	hookLocked = func() {
		lockedOnce.Do(func() {
			close(locked)
			<-resumeB
		})
	}
	b := formatAsync(fx.file)
	await(t, waits, "B waiting for A")

	a.release(t)
	a.expect(t, "done 2.0.0")
	if code := a.finish(t); code != 0 {
		a.fail(t, "exit %d", code)
	}
	await(t, locked, "B granted the lock A gave up")

	c := startProc(t, "C", []string{helperEnv + "=format"}, testBinary(t), fx.file, "after-read")
	c.expect(t, "paused")
	close(resumeB)
	select {
	case <-waits:
	case <-inside:
		t.Fatal("B read the description while C held the lock")
	case r := <-b:
		t.Fatalf("B ended while C held the lock: %+v", r)
	case <-time.After(bound):
		t.Fatalf("B did not wait for C within %v", bound)
	}
	select {
	case <-inside:
		t.Fatal("B read the description while C held the lock")
	default:
	}
	c.release(t)
	c.expect(t, "done 2.0.0")
	if code := c.finish(t); code != 0 {
		c.fail(t, "exit %d", code)
	}
	if r := await(t, b, "B"); r.code != 0 {
		t.Fatalf("B: %+v", r)
	}
	fx.onlyTheDescription(t)
}

// TestCrowdNeverTwoInside: processes taking and giving up the lock of one
// description many times are never inside together.
func TestCrowdNeverTwoInside(t *testing.T) {
	fx := newFixture(t)
	fx.write(t, sample("1.0.0"))
	marker := fx.root + "/inside"
	var crowd []*proc
	for i := range 8 {
		crowd = append(crowd, startProc(t, fmt.Sprintf("crowd %d", i), []string{helperEnv + "=crowd"}, testBinary(t), fx.file, "40", marker))
	}
	for _, p := range crowd {
		p.expect(t, "done")
		if code := p.finish(t); code != 0 {
			p.fail(t, "exit %d", code)
		}
	}
	fx.onlyTheDescription(t)
}

// asOtherUser runs format --write on path as a user who is not the owner of
// the test's files (uid and gid 65534 when the tests run as root; the test's
// own user otherwise) and returns its status and its last line in the
// helpers' protocol ("done <version>" or "refused <message>"). As root it
// opens the way to the files for that user.
func asOtherUser(t *testing.T, fx fixture, path string) (int, string) {
	t.Helper()
	if os.Geteuid() != 0 {
		code, _, errOut := call("format", "--write", path)
		if code != 0 {
			msg, _, _ := strings.Cut(errOut, "\n")
			return code, "refused " + msg
		}
		d, err := description.Read(fx.read(t))
		if err != nil {
			t.Fatal(err)
		}
		return 0, "done " + d.Version.String()
	}
	for _, d := range []string{filepath.Dir(filepath.Dir(fx.root)), filepath.Dir(fx.root), fx.root} {
		if err := os.Chmod(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	exe := fx.root + "/describe.test"
	if _, err := os.Stat(exe); err != nil {
		bin, err := os.ReadFile(testBinary(t))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(exe, bin, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	p := startProcAs(t, "go formatter as uid 65534", 65534, []string{helperEnv + "=format"}, exe, path, "none")
	line, ok := p.next(t)
	if !ok {
		p.fail(t, "printed nothing")
	}
	return p.finish(t), line
}

// TestLockUnavailable: when the lock cannot be taken, format --write with
// something to write fails, naming the lock file and the system's reason,
// and changes nothing; with nothing to write it succeeds.
func TestLockUnavailable(t *testing.T) {
	cases := []struct {
		name      string
		otherUser bool
		reason    string
		set       func(t *testing.T, fx fixture)
	}{
		{"a directory at the lock file's name", false, "not a regular file", func(t *testing.T, fx fixture) {
			if err := os.Mkdir(fx.lockPath(), 0o777); err != nil {
				t.Fatal(err)
			}
		}},
		{"a FIFO at the lock file's name", false, "not a regular file", func(t *testing.T, fx fixture) {
			if err := syscall.Mkfifo(fx.lockPath(), 0o666); err != nil {
				t.Fatal(err)
			}
		}},
		{"a lock file the user cannot open", true, "permission denied", func(t *testing.T, fx fixture) {
			if err := os.Chmod(fx.dir, 0o777); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(fx.lockPath(), nil, 0o000); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(fx.lockPath(), 0o000); err != nil {
				t.Fatal(err)
			}
		}},
		{"a directory the user cannot write", true, "permission denied", func(t *testing.T, fx fixture) {
			if err := os.Chmod(fx.dir, 0o555); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, c := range cases {
		for _, something := range []bool{true, false} {
			name := c.name + ", nothing to write"
			if something {
				name = c.name + ", something to write"
			}
			t.Run(name, func(t *testing.T) {
				fx := newFixture(t)
				before := sample("2.0.0")
				if something {
					before = withBOM(before)
				}
				fx.write(t, before)
				if err := os.Chmod(fx.file, 0o666); err != nil {
					t.Fatal(err)
				}
				entries := fx.entries(t)
				c.set(t, fx)
				entries = append(entries, filepath.Base(fx.lockPath()))
				var code int
				var line string
				if c.otherUser {
					code, line = asOtherUser(t, fx, fx.file)
				} else {
					r := await(t, formatAsync(fx.file), "format --write")
					code, line = r.code, "done 2.0.0"
					if r.code != 0 {
						msg, _, _ := strings.Cut(r.stderr, "\n")
						line = "refused " + msg
					}
				}
				if something {
					want := "refused describe: cannot write " + fx.file + ": the description lock " + fx.lockPath() + " could not be taken (" + c.reason + "); nothing was written"
					if code != 2 || line != want {
						t.Fatalf("format --write: exit %d %q; want 2 and %q", code, line, want)
					}
				} else if code != 0 || line != "done 2.0.0" {
					t.Fatalf("format --write: exit %d %q; want 0 and done 2.0.0", code, line)
				}
				if !bytes.Equal(fx.read(t), before) {
					t.Fatal("the description changed")
				}
				got := fx.entries(t)
				slices.Sort(entries)
				if _, err := os.Lstat(fx.lockPath()); err != nil {
					entries = slices.DeleteFunc(entries, func(s string) bool { return s == filepath.Base(fx.lockPath()) })
				}
				if !slices.Equal(got, entries) {
					t.Fatalf("the directory holds %q; want %q", got, entries)
				}
			})
		}
	}
}

// TestTempFileModeBeforeBytes: the temporary file has the description's nine
// permission bits at the moment it first holds bytes, under umask 022.
func TestTempFileModeBeforeBytes(t *testing.T) {
	old := syscall.Umask(0o022)
	t.Cleanup(func() { syscall.Umask(old) })
	for _, perm := range []os.FileMode{0o600, 0o640} {
		fx := newFixture(t)
		fx.write(t, withBOM(sample("2.0.0")))
		if err := os.Chmod(fx.file, perm); err != nil {
			t.Fatal(err)
		}
		var seen os.FileMode
		setHooks(t, nil, nil, nil)
		hookTempWritten = func(name string) {
			info, err := os.Stat(name)
			if err != nil {
				t.Error(err)
				return
			}
			seen = info.Mode().Perm()
		}
		if code, _, errOut := call("format", "--write", fx.file); code != 0 {
			t.Fatalf("format --write: %d %q", code, errOut)
		}
		if seen != perm {
			t.Errorf("the temporary file held the bytes with mode %o; the description's is %o", seen, perm)
		}
		fx.onlyTheDescription(t)
	}
}

// TestLockNameIsNotADescription: format --write refuses a path whose file
// name is the description lock's, before doing anything; the commands that
// only read may still read such a file.
func TestLockNameIsNotADescription(t *testing.T) {
	fx := newFixture(t)
	before := withBOM(sample("2.0.0"))
	if err := os.WriteFile(fx.lockPath(), before, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(fx.dir)
	for _, path := range []string{fx.lockPath(), ".caravan-description.lock"} {
		code, out, errOut := call("format", "--write", path)
		want := "describe: cannot write " + path + ": .caravan-description.lock is the name of the description lock, not of a description; nothing was written\n"
		if code != 2 || out != "" || errOut != want {
			t.Fatalf("format --write %s: %d %q %q; want 2 and %q", path, code, out, errOut, want)
		}
		got, err := os.ReadFile(fx.lockPath())
		if err != nil || !bytes.Equal(got, before) {
			t.Fatalf("the file named as the lock changed: %v", err)
		}
		if names := fx.entries(t); !slices.Equal(names, []string{".caravan-description.lock"}) {
			t.Fatalf("the directory holds %q", names)
		}
	}
	if code, out, _ := call("format", fx.lockPath()); code != 0 || out != string(sample("2.0.0")) {
		t.Fatalf("format without --write: exit %d", code)
	}
	if code, _, errOut := call("check", fx.lockPath()); code != 1 || !strings.HasPrefix(errOut, fx.lockPath()+":") {
		t.Fatalf("check of a file with a byte-order mark: exit %d %q; want 1 and its diagnostic", code, errOut)
	}
}

// TestLockFileWithBytesIsNotALock: a description that is a symbolic link to a
// file named as the lock in its directory is not taken for the lock: a file
// with bytes in it is not a lock file, and it is never removed.
func TestLockFileWithBytesIsNotALock(t *testing.T) {
	for _, faulty := range []bool{false, true} {
		name := "already in exact form"
		if faulty {
			name = "with a byte-order mark"
		}
		t.Run(name, func(t *testing.T) {
			fx := newFixture(t)
			content := sample("2.0.0")
			if faulty {
				content = withBOM(content)
			}
			if err := os.WriteFile(fx.lockPath(), content, 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(".caravan-description.lock", fx.file); err != nil {
				t.Fatal(err)
			}
			code, out, errOut := call("format", "--write", fx.file)
			if faulty {
				want := "describe: cannot write " + fx.file + ": the description lock " + fx.lockPath() + " could not be taken (not an empty file); nothing was written\n"
				if code != 2 || out != "" || errOut != want {
					t.Fatalf("format --write: %d %q %q; want 2 and %q", code, out, errOut, want)
				}
			} else if code != 0 || out != "" || errOut != "" {
				t.Fatalf("format --write: %d %q %q; want 0", code, out, errOut)
			}
			got, err := os.ReadFile(fx.lockPath())
			if err != nil || !bytes.Equal(got, content) {
				t.Fatalf("the file named as the lock changed or is gone: %v", err)
			}
			if target, err := os.Readlink(fx.file); err != nil || target != ".caravan-description.lock" {
				t.Fatalf("the description link changed: %q %v", target, err)
			}
			if names := fx.entries(t); !slices.Equal(names, []string{".caravan-description.lock", "s.interface.json"}) {
				t.Fatalf("the directory holds %q", names)
			}
		})
	}
}

// TestWritingCommandReadsOnlyARegularFile: format --write refuses a
// description path that leads to a FIFO, without opening it (it would block
// forever while holding the lock), and changes nothing.
func TestWritingCommandReadsOnlyARegularFile(t *testing.T) {
	fx := newFixture(t)
	if err := syscall.Mkfifo(fx.file, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// Should a reader be blocked in the FIFO, a writer that opens and
		// closes it lets it go.
		if f, err := os.OpenFile(fx.file, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
			f.Close()
		}
	})
	r := await(t, formatAsync(fx.file), "format --write on a FIFO")
	want := "describe: cannot read " + fx.file + ": not a regular file\n"
	if r.code != 2 || r.stdout != "" || r.stderr != want {
		t.Fatalf("format --write: %+v; want 2 and %q", r, want)
	}
	if info, err := os.Lstat(fx.file); err != nil || info.Mode()&os.ModeNamedPipe == 0 {
		t.Fatalf("the FIFO changed: %v %v", info, err)
	}
	fx.onlyTheDescription(t)
}

// TestModificationTimeAfterReplacement: the replaced description's
// modification time is not earlier than a moment taken just before the
// rename, after the temporary file was written: a build that started in
// between finds the description newer than itself.
func TestModificationTimeAfterReplacement(t *testing.T) {
	fx := newFixture(t)
	fx.write(t, withBOM(sample("2.0.0")))
	var t0 time.Time
	setHooks(t, nil, nil, func() {
		t0 = time.Now()
		// A visible clock advance after the temporary file was written.
		for time.Since(t0) < 50*time.Millisecond {
		}
	})
	if code, _, errOut := call("format", "--write", fx.file); code != 0 {
		t.Fatalf("format --write: %d %q", code, errOut)
	}
	info, err := os.Stat(fx.file)
	if err != nil {
		t.Fatal(err)
	}
	if info.ModTime().Before(t0) {
		t.Fatalf("modification time %v is earlier than %v, taken before the rename", info.ModTime(), t0)
	}
	fx.onlyTheDescription(t)
}

// TestFormatStartsOverWhenTheFileChanges: a formatter paused after its first
// read while another program, outside the lock, writes a 3.0.0 description
// in place: the second read sees it, the formatter starts over, and 3.0.0
// stands, formatted.
func TestFormatStartsOverWhenTheFileChanges(t *testing.T) {
	fx := newFixture(t)
	fx.write(t, withBOM(sample("2.0.0")))
	paused, resume := make(chan struct{}), make(chan struct{})
	var reads atomic.Int32
	setHooks(t, nil, func() {
		if reads.Add(1) == 1 {
			close(paused)
			<-resume
		}
	}, nil)
	done := formatAsync(fx.file)
	await(t, paused, "the formatter pausing")
	fx.write(t, withBOM(sample("3.0.0")))
	close(resume)
	if r := await(t, done, "the formatter"); r.code != 0 || r.stdout != "" || r.stderr != "" {
		t.Fatalf("format --write: %+v", r)
	}
	if got := fx.read(t); !bytes.Equal(got, sample("3.0.0")) {
		t.Fatalf("the file ends as %q; want 3.0.0 formatted", got)
	}
	if n := reads.Load(); n != 2 {
		t.Fatalf("%d reads, want 2", n)
	}
	fx.onlyTheDescription(t)
}

// TestFormatGivesUpWhenTheFileKeepsChanging: a file that changes at every
// attempt is left as it is, with exit status 2 and no temporary file.
func TestFormatGivesUpWhenTheFileKeepsChanging(t *testing.T) {
	fx := newFixture(t)
	fx.write(t, withBOM(sample("2.0.0")))
	var last []byte
	n := 0
	setHooks(t, nil, func() {
		n++
		last = withBOM(sample(fmt.Sprintf("2.0.%d", n)))
		fx.write(t, last)
	}, nil)
	code, out, errOut := call("format", "--write", fx.file)
	want := "describe: cannot write " + fx.file + ": the file kept changing while it was read; nothing was written\n"
	if code != 2 || out != "" || errOut != want {
		t.Fatalf("format --write: %d %q %q; want 2 and %q", code, out, errOut, want)
	}
	if n != formatAttempts || formatAttempts != 8 {
		t.Fatalf("%d attempts, want 8", n)
	}
	if !bytes.Equal(fx.read(t), last) {
		t.Fatal("the file was written")
	}
	fx.onlyTheDescription(t)
}

// TestFailedRenameLeavesNoTemporaryFile: a failure after the temporary file
// is written removes it, and the lock file.
func TestFailedRenameLeavesNoTemporaryFile(t *testing.T) {
	fx := newFixture(t)
	fx.write(t, withBOM(sample("2.0.0")))
	setHooks(t, nil, nil, func() {
		// A directory with an entry cannot be replaced by a rename.
		if err := os.Remove(fx.file); err != nil {
			t.Error(err)
		}
		if err := os.Mkdir(fx.file, 0o755); err != nil {
			t.Error(err)
		}
		if err := os.WriteFile(fx.file+"/x", nil, 0o644); err != nil {
			t.Error(err)
		}
	})
	code, out, errOut := call("format", "--write", fx.file)
	if code != 2 || out != "" || !strings.HasPrefix(errOut, "describe: rename ") {
		t.Fatalf("format --write: %d %q %q; want 2 naming the failed rename", code, out, errOut)
	}
	fx.onlyTheDescription(t)
}

// TestFormatKeepsPermissionBits: the replaced file has the original's
// permission bits, whatever the umask.
func TestFormatKeepsPermissionBits(t *testing.T) {
	fx := newFixture(t)
	for _, perm := range []os.FileMode{0o640, 0o664, 0o604, 0o755, 0o600} {
		fx.write(t, withBOM(sample("2.0.0")))
		if err := os.Chmod(fx.file, perm); err != nil {
			t.Fatal(err)
		}
		if code, _, errOut := call("format", "--write", fx.file); code != 0 {
			t.Fatalf("%o: format --write: %d %q", perm, code, errOut)
		}
		info, err := os.Stat(fx.file)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != perm {
			t.Errorf("permission bits %o, want %o", info.Mode().Perm(), perm)
		}
		if !bytes.Equal(fx.read(t), sample("2.0.0")) {
			t.Fatal("the file is not formatted")
		}
		fx.onlyTheDescription(t)
	}
}

// TestReadOnlyDescriptionNotReplaced: a description the process may not
// write is not replaced, although its directory is writable; the message is
// the system's error, as before the lock.
func TestReadOnlyDescriptionNotReplaced(t *testing.T) {
	fx := newFixture(t)
	before := withBOM(sample("2.0.0"))
	fx.write(t, before)
	if err := os.Chmod(fx.file, 0o444); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(fx.dir, 0o777); err != nil {
		t.Fatal(err)
	}
	code, line := asOtherUser(t, fx, fx.file)
	want := "refused describe: open " + fx.file + ": permission denied"
	if code != 2 || line != want {
		t.Fatalf("format --write: exit %d %q; want 2 and %q", code, line, want)
	}
	if !bytes.Equal(fx.read(t), before) {
		t.Fatal("the read-only description was replaced")
	}
	if info, err := os.Stat(fx.file); err != nil || info.Mode().Perm() != 0o444 {
		t.Fatalf("the read-only description changed: %v %v", info, err)
	}
	fx.onlyTheDescription(t)
}

// largeSample is an accepted description large enough that writing it takes
// more than one step.
func largeSample(t *testing.T) []byte {
	t.Helper()
	var b strings.Builder
	b.WriteString(`{"format":"build.caravanserai.interface","methods":[`)
	for i := range 3000 {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `{"name":"m%04d","params":[]}`, i)
	}
	b.WriteString(`],"name":"Large","schemaVersion":"0.1.0","version":"1.0.0"}`)
	out, err := description.Format([]byte(b.String()))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// TestReaderSeesOldOrNewBytes: a reader polling the file during many format
// runs sees the old bytes or the new bytes, never anything else.
func TestReaderSeesOldOrNewBytes(t *testing.T) {
	fx := newFixture(t)
	formatted := largeSample(t)
	faulty := withBOM(formatted)
	put := func() {
		tmp := fx.root + "/put"
		if err := os.WriteFile(tmp, faulty, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(tmp, fx.file); err != nil {
			t.Fatal(err)
		}
	}
	put()
	stop := make(chan struct{})
	type seen struct {
		reads int
		bad   []int // lengths of reads that were neither
	}
	report := make(chan seen, 1)
	go func() {
		var s seen
		for {
			select {
			case <-stop:
				report <- s
				return
			default:
			}
			b, err := os.ReadFile(fx.file)
			s.reads++
			if err != nil || !(bytes.Equal(b, faulty) || bytes.Equal(b, formatted)) {
				s.bad = append(s.bad, len(b))
			}
		}
	}()
	const runs = 300
	for range runs {
		put()
		if code, _, errOut := call("format", "--write", fx.file); code != 0 {
			close(stop)
			t.Fatalf("format --write: %d %q", code, errOut)
		}
	}
	close(stop)
	s := await(t, report, "the reader")
	if len(s.bad) > 0 {
		t.Fatalf("%d of %d reads were neither the old nor the new bytes (lengths %v, want %d or %d)", len(s.bad), s.reads, s.bad[:min(len(s.bad), 10)], len(faulty), len(formatted))
	}
	t.Logf("%d reads over %d runs", s.reads, runs)
	fx.onlyTheDescription(t)
}
