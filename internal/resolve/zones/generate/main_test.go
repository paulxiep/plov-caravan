package main

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The committed list is what the toolchain running this test gives, byte for
// byte. A toolchain of another version may carry another release, so there the
// test has nothing to compare; tools/verify/zone-list.sh, which runs with the
// pinned one, fails instead.
func TestListIsGenerated(t *testing.T) {
	committed, err := os.ReadFile(filepath.Join("..", "generated.txt"))
	if err != nil {
		t.Fatal(err)
	}
	header, _, _ := bytes.Cut(committed, []byte("\n"))
	if !bytes.HasSuffix(header, []byte(" as "+runtime.Version()+" carries it.")) {
		t.Skipf("the list was written with another toolchain than %s: %s", runtime.Version(), header)
	}
	list, err := generate(runtime.GOROOT())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(list, committed) {
		t.Error("the committed list is not the generated one; write it again with tools/verify/zone-list.sh")
	}
	for _, change := range []struct{ name, old, new string }{
		{"a name taken out", "\nUS/Eastern\n", "\n"},
		{"a name added", "\nUS/Eastern\n", "\nUS/Eastern\nUS/Easton\n"},
	} {
		edited := bytes.Replace(committed, []byte(change.old), []byte(change.new), 1)
		if bytes.Equal(edited, committed) || bytes.Equal(edited, list) {
			t.Errorf("%s would not be seen", change.name)
		}
	}
}

// toolchain writes the three files that generate reads.
func toolchain(t *testing.T, script string, names ...string) string {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "lib", "time"), 0o755); err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	w := zip.NewWriter(&archive)
	for _, name := range names {
		if _, err := w.Create(name); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{
		"VERSION":               []byte("go9.9.9\ntime 2030-01-01T00:00:00Z\n"),
		"lib/time/update.bash":  []byte(script),
		"lib/time/zoneinfo.zip": archive.Bytes(),
	} {
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(name)), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestGenerate(t *testing.T) {
	const script = "# Versions to use.\nCODE=2030b\nDATA=2030a\n"
	list, err := generate(toolchain(t, script, "Zulu", "Factory", "Asia/", "Asia/Dili", "Africa/Lome"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.SplitAfter(string(list), "\n")
	if want := "# The time zones of the IANA database, release 2030a, as go9.9.9 carries it.\n"; lines[0] != want {
		t.Errorf("header %q, want %q", lines[0], want)
	}
	if got, want := strings.Join(lines[2:], ""), "Africa/Lome\nAsia/Dili\nZulu\n"; got != want {
		t.Errorf("names %q, want %q", got, want)
	}
	if _, err := generate(toolchain(t, "CODE=2030b\n", "Zulu")); err == nil {
		t.Error("a toolchain that names no release gave a list")
	}
	if _, err := generate(toolchain(t, script, "Factory")); err == nil {
		t.Error("an archive with no zone gave a list")
	}
	if _, err := generate(t.TempDir()); err == nil {
		t.Error("an empty directory gave a list")
	}
}
