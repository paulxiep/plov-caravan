//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/paulxiep/caravan/conformance/wire/description"
)

// The mixed-tool overlap test drives real processes of the three commands
// that take the description lock (the Rust SDK's export, the Python SDK's
// export and formatter, this formatter) on one description file. The Rust
// and Python helpers are found through the environment:
//
//	CARAVAN_OVERLAP_RUST    a binary: <path> <version|-> <point>, point none, chosen or replacing
//	CARAVAN_OVERLAP_PYTHON  a command prefix: export <path> <version|-> <point> and format <path> <point>,
//	                        point none, after-read or before-replace
//
// Every helper prints "paused" at its point and waits for one line on stdin,
// prints "waiting" once if it finds the lock held, and ends with
// "done <version>" or "refused <message>" and the command's status. Without
// both helpers the test is skipped, unless CARAVAN_OVERLAP_REQUIRED=1.

// point is where a helper pauses: right after its first read of the file, or
// immediately before it replaces the file.
type point int

const (
	noPause point = iota
	afterRead
	beforeReplace
)

// actor is one command of one tool.
type actor struct {
	name    string
	version string // the version it is given, "-" to keep the file's
	argv    func(path string, at point) []string
	env     []string
	// blankDone: the helper may print "done " with no version (the Rust
	// helper keeping the version of a file it could not read as JSON); the
	// file itself is checked at the end of every case.
	blankDone bool
}

// expectDone reads the actor's last line, "done <version>".
func (a actor) expectDone(t *testing.T, p *proc, version string) {
	t.Helper()
	select {
	case line, ok := <-p.lines:
		if ok && (line == "done "+version || a.blankDone && line == "done ") {
			return
		}
		p.fail(t, "printed %q (open %v), want %q", line, ok, "done "+version)
	case <-time.After(bound):
		p.fail(t, "did not print %q within %v", "done "+version, bound)
	}
}

type overlapTools struct {
	rust   string
	python []string
	test   string
}

func (o overlapTools) rustExport(version string) actor {
	points := map[point]string{noPause: "none", afterRead: "chosen", beforeReplace: "replacing"}
	return actor{
		name:      "rust export " + version,
		version:   version,
		blankDone: version == "-",
		argv: func(path string, at point) []string {
			return []string{o.rust, path, version, points[at]}
		},
	}
}

var helperPoints = map[point]string{noPause: "none", afterRead: "after-read", beforeReplace: "before-replace"}

func (o overlapTools) pythonExport(version string) actor {
	return actor{
		name:    "python export " + version,
		version: version,
		argv: func(path string, at point) []string {
			return append(slices.Clone(o.python), "export", path, version, helperPoints[at])
		},
	}
}

func (o overlapTools) pythonFormat() actor {
	return actor{
		name:    "python format",
		version: "-",
		argv: func(path string, at point) []string {
			return append(slices.Clone(o.python), "format", path, helperPoints[at])
		},
	}
}

func (o overlapTools) goFormat() actor {
	return actor{
		name:    "go format",
		version: "-",
		env:     []string{helperEnv + "=format"},
		argv: func(path string, at point) []string {
			return []string{o.test, path, helperPoints[at]}
		},
	}
}

// overlapCase: first is started and paused at its point; second is started
// meanwhile and must report the lock held; first is released, both finish,
// and the file must end at want.
type overlapCase struct {
	name          string
	fault         func([]byte) []byte // applied to the starting 2.0.0 file
	first         actor
	at            point
	second        actor
	firstVersion  string // what first reports
	secondVersion string // what second reports
	spelled       bool   // second reaches the file through inner/.., a link
	// drift: the starting file states one method more than the code, so an
	// export keeping the version has something to write and reaches its
	// replacement.
	drift bool
	// apart: the two processes have different TMPDIR values, the first's a
	// directory that does not exist.
	apart bool
}

// withExtraMethod returns an accepted description that is data with one more
// method, at the same version.
func withExtraMethod(t *testing.T, data []byte) []byte {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil {
		t.Fatal(err)
	}
	methods, _ := doc["methods"].([]any)
	doc["methods"] = append(methods, map[string]any{"name": "zz_not_in_the_code", "params": []any{}})
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	out, err := description.Format(raw)
	if err != nil {
		t.Fatalf("the starting file with an extra method: %v", err)
	}
	return out
}

func TestMixedOverlap(t *testing.T) {
	tools := overlapTools{
		rust:   os.Getenv("CARAVAN_OVERLAP_RUST"),
		python: strings.Fields(os.Getenv("CARAVAN_OVERLAP_PYTHON")),
		test:   testBinary(t),
	}
	var missing []string
	if tools.rust == "" {
		missing = append(missing, "CARAVAN_OVERLAP_RUST (the Rust export helper)")
	}
	if len(tools.python) == 0 {
		missing = append(missing, "CARAVAN_OVERLAP_PYTHON (the Python describe helper)")
	}
	if len(missing) > 0 {
		if os.Getenv("CARAVAN_OVERLAP_REQUIRED") == "1" {
			t.Fatalf("CARAVAN_OVERLAP_REQUIRED=1 and a helper is missing: %s", strings.Join(missing, "; "))
		}
		t.Skipf("helper not given: %s", strings.Join(missing, "; "))
	}

	keepRust, keepPython := tools.rustExport("-"), tools.pythonExport("-")
	bumpRust, bumpPython := tools.rustExport("3.0.0"), tools.pythonExport("3.0.0")
	pyFormat, goFormat := tools.pythonFormat(), tools.goFormat()
	faults := []struct {
		name  string
		apply func([]byte) []byte
	}{{"bom", withBOM}, {"crlf", withCRLF}}

	var cases []overlapCase
	for _, at := range []point{beforeReplace, afterRead} {
		var holders []overlapCase
		holders = append(holders,
			overlapCase{name: keepRust.name, first: keepRust, drift: true},
			overlapCase{name: keepPython.name, first: keepPython, drift: true})
		for _, f := range faults {
			holders = append(holders,
				overlapCase{name: pyFormat.name + " " + f.name, first: pyFormat, fault: f.apply},
				overlapCase{name: goFormat.name + " " + f.name, first: goFormat, fault: f.apply})
		}
		for _, h := range holders {
			for _, b := range []actor{bumpRust, bumpPython} {
				c := h
				c.name = "holder " + h.name + " at " + helperPoints[at] + ", bumper " + b.name
				c.at, c.second = at, b
				c.firstVersion, c.secondVersion = "2.0.0", "3.0.0"
				cases = append(cases, c)
			}
		}
	}
	for _, b := range []actor{bumpRust, bumpPython} {
		for _, k := range []actor{keepRust, keepPython, pyFormat, goFormat} {
			cases = append(cases, overlapCase{
				name:  "bumper " + b.name + " at before-replace, then " + k.name,
				first: b, at: beforeReplace, second: k,
				firstVersion: "3.0.0", secondVersion: "3.0.0",
			})
		}
	}
	cases = append(cases,
		overlapCase{
			name:  "holder rust export - by its path, bumper python export 3.0.0 through inner/..",
			first: keepRust, at: beforeReplace, second: bumpPython, spelled: true, drift: true,
			firstVersion: "2.0.0", secondVersion: "3.0.0",
		},
		overlapCase{
			name:  "bumper rust export 3.0.0 by its path, python format through inner/..",
			first: bumpRust, at: beforeReplace, second: pyFormat, spelled: true,
			firstVersion: "3.0.0", secondVersion: "3.0.0",
		},
		overlapCase{
			name:  "holder go format bom by its path, bumper rust export 3.0.0 through inner/..",
			first: goFormat, at: beforeReplace, second: bumpRust, spelled: true, fault: withBOM,
			firstVersion: "2.0.0", secondVersion: "3.0.0",
		},
	)
	// Nothing in the environment matters: each pair again with a TMPDIR of
	// its own for each process, the first one missing.
	for _, p := range []struct{ first, second actor }{
		{keepRust, bumpRust}, {keepPython, bumpPython}, {keepRust, bumpPython}, {keepPython, bumpRust},
	} {
		cases = append(cases, overlapCase{
			name:  "holder " + p.first.name + " at before-replace, bumper " + p.second.name + ", TMPDIR apart",
			first: p.first, at: beforeReplace, second: p.second, drift: true, apart: true,
			firstVersion: "2.0.0", secondVersion: "3.0.0",
		})
	}
	for _, b := range []actor{bumpRust, bumpPython} {
		cases = append(cases, overlapCase{
			name:  "holder go format bom at before-replace, bumper " + b.name + ", TMPDIR apart",
			first: goFormat, at: beforeReplace, second: b, fault: withBOM, apart: true,
			firstVersion: "2.0.0", secondVersion: "3.0.0",
		}, overlapCase{
			name:  "holder python format crlf at before-replace, bumper " + b.name + ", TMPDIR apart",
			first: pyFormat, at: beforeReplace, second: b, fault: withCRLF, apart: true,
			firstVersion: "2.0.0", secondVersion: "3.0.0",
		})
	}

	// The Python SDK's generate, writing its caller beside the description
	// (where it does not copy the description onto itself), holds the lock
	// of that directory: an export publishing 3.0.0 waits, and so does a
	// formatter on another description in the same directory.
	for _, b := range []actor{bumpRust, bumpPython} {
		t.Run("generate beside the description at before-copy, bumper "+b.name, func(t *testing.T) {
			runGenerateOverlap(t, tools, b, false)
		})
	}
	t.Run("generate beside the description at before-copy, go format bom on another description there", func(t *testing.T) {
		runGenerateOverlap(t, tools, goFormat, true)
	})

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) { runOverlap(t, tools, c) })
	}
}

// runGenerateOverlap pauses the Python SDK's generate, with its output in the
// description's own directory, before its copy; second is started meanwhile,
// on the description itself or (other) on another description with a
// byte-order mark in the same directory, and must wait. In the end the
// directory holds the description(s) and the one caller module, nothing else.
func runGenerateOverlap(t *testing.T, tools overlapTools, second actor, other bool) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := root + "/d"
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	file := dir + "/conformance.interface.json"
	start := func(name string, env []string, argv ...string) *proc {
		return startProc(t, name, append([]string{"TMPDIR=" + root + "/nothere"}, env...), argv...)
	}
	seed := start("rust export 2.0.0", nil, tools.rustExport("2.0.0").argv(file, noPause)...)
	seed.expect(t, "done 2.0.0")
	if code := seed.finish(t); code != 0 {
		seed.fail(t, "exit %d", code)
	}
	target, version := file, "3.0.0"
	if other {
		target, version = dir+"/other.interface.json", "1.0.0"
		if err := os.WriteFile(target, withBOM(sample(version)), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	gen := start("python generate", nil, append(slices.Clone(tools.python), "generate", file, dir, "before-copy")...)
	gen.expect(t, "paused")
	waiter := start(second.name, second.env, second.argv(target, noPause)...)
	waiter.expect(t, "waiting")
	if !waiter.running() {
		waiter.fail(t, "ended while generate held the lock")
	}
	gen.release(t)
	gen.expect(t, "done 2.0.0")
	if code := gen.finish(t); code != 0 {
		gen.fail(t, "exit %d", code)
	}
	second.expectDone(t, waiter, version)
	if code := waiter.finish(t); code != 0 {
		waiter.fail(t, "exit %d", code)
	}

	want := "Conformance@3.0.0 "
	if other {
		want = "Conformance@2.0.0 "
		if code, out, errOut := call("check", target); code != 0 || !strings.HasPrefix(out, "Sample@1.0.0 ") {
			t.Fatalf("the other description ends as %q (check: exit %d, %q)", out, code, errOut)
		}
	}
	if code, out, errOut := call("check", file); code != 0 || !strings.HasPrefix(out, want) {
		t.Fatalf("the file ends as %q (check: exit %d, %q); want %s", out, code, errOut, want)
	}
	names := fixture{dir: dir, file: file}.entries(t)
	var modules, rest []string
	for _, n := range names {
		switch {
		case strings.HasSuffix(n, ".py"):
			modules = append(modules, n)
		case n != filepath.Base(file) && n != filepath.Base(target):
			rest = append(rest, n)
		}
	}
	if len(modules) != 1 || len(rest) != 0 {
		t.Fatalf("the directory holds %q; want the description(s) and one caller module", names)
	}
}

func runOverlap(t *testing.T, tools overlapTools, c overlapCase) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir, locks := root+"/d", root+"/locks"
	for _, d := range []string{dir, locks} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	env := []string{"TMPDIR=" + locks}
	file := dir + "/conformance.interface.json"
	secondPath := file
	var made []string
	if c.spelled {
		// e/inner is a link to d/sub, so e/inner/.. is d (not e, as the
		// spelling alone would say).
		if err := os.Mkdir(dir+"/sub", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(root+"/e", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(dir+"/sub", root+"/e/inner"); err != nil {
			t.Fatal(err)
		}
		secondPath = root + "/e/inner/../conformance.interface.json"
		made = append(made, "sub")
	}
	start := func(a actor, path string, at point, tmpdir ...string) *proc {
		e := slices.Clone(env)
		if len(tmpdir) > 0 {
			e = []string{"TMPDIR=" + tmpdir[0]}
		}
		return startProc(t, a.name, append(e, a.env...), a.argv(path, at)...)
	}
	var firstTmp, secondTmp []string
	if c.apart {
		firstTmp, secondTmp = []string{root + "/nothere"}, []string{locks}
	}

	seed := start(tools.rustExport("2.0.0"), file, noPause)
	seed.expect(t, "done 2.0.0")
	if code := seed.finish(t); code != 0 {
		seed.fail(t, "exit %d", code)
	}
	if c.fault != nil || c.drift {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if c.drift {
			data = withExtraMethod(t, data)
		}
		if c.fault != nil {
			data = c.fault(data)
		}
		if err := os.WriteFile(file, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	before, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}

	first := start(c.first, file, c.at, firstTmp...)
	first.expect(t, "paused")
	second := start(c.second, secondPath, noPause, secondTmp...)
	second.expect(t, "waiting")
	if !second.running() {
		second.fail(t, "ended while %s held the lock", c.first.name)
	}
	if now, err := os.ReadFile(file); err != nil || !bytes.Equal(now, before) {
		t.Fatalf("the file changed while %s was paused (%v)", c.first.name, err)
	}

	first.release(t)
	c.first.expectDone(t, first, c.firstVersion)
	if code := first.finish(t); code != 0 {
		first.fail(t, "exit %d", code)
	}
	c.second.expectDone(t, second, c.secondVersion)
	if code := second.finish(t); code != 0 {
		second.fail(t, "exit %d", code)
	}

	code, out, errOut := call("check", file)
	if code != 0 || !strings.HasPrefix(out, "Conformance@3.0.0 ") {
		t.Fatalf("the file ends as %q (check: exit %d, %q); want Conformance@3.0.0", out, code, errOut)
	}
	fx := fixture{dir: dir, file: file}
	fx.onlyTheDescription(t, made...)
}
