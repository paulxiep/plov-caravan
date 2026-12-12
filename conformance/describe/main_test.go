package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const vectors = "../wire/testdata/canonical"

func call(args ...string) (int, string, string) {
	var out, errOut bytes.Buffer
	code := run(args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestCheck(t *testing.T) {
	code, out, errOut := call("check", vectors+"/accept/comments.interface.json")
	want := "Comments@1.4.0 sha256:55a4d3069cb7e06ce7ffed829d381e24424c040b3a1c80e86ba607c6b9385440\n"
	if code != 0 || out != want || errOut != "" {
		t.Fatalf("check: %d %q %q", code, out, errOut)
	}
	path := vectors + "/reject/crlf.json"
	code, out, errOut = call("check", path)
	if code != 1 || out != "" || !strings.HasPrefix(errOut, path+":1:2: line-ending: ") || !strings.Contains(errOut, `(expected "\n")`) {
		t.Fatalf("check reject: %d %q %q", code, out, errOut)
	}
}

func TestDigest(t *testing.T) {
	code, out, _ := call("digest", vectors+"/accept/minimal.interface.json")
	if code != 0 || !strings.HasPrefix(out, "sha256:") || len(out) != len("sha256:")+64+1 {
		t.Fatalf("digest: %d %q", code, out)
	}
	if code, _, _ := call("digest", vectors+"/reject/bom.json"); code != 1 {
		t.Fatalf("digest of a refused file: exit %d, want 1", code)
	}
}

func TestFormat(t *testing.T) {
	golden, err := os.ReadFile(vectors + "/accept/comments.interface.json")
	if err != nil {
		t.Fatal(err)
	}
	code, out, _ := call("format", vectors+"/reject/unsorted-methods.json")
	if code != 0 || out != string(golden) {
		t.Fatalf("format to stdout: exit %d", code)
	}
	if code, _, errOut := call("format", vectors+"/reject/duplicate-key.json"); code != 1 || !strings.Contains(errOut, "duplicate-key") {
		t.Fatalf("format of a file with no accepted form: exit %d %q", code, errOut)
	}

	src, err := os.ReadFile(vectors + "/reject/indent-tabs.json")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "tabs.interface.json")
	if err := os.WriteFile(path, src, 0o644); err != nil {
		t.Fatal(err)
	}
	if code, out, errOut := call("format", "--write", path); code != 0 || out != "" || errOut != "" {
		t.Fatalf("format --write: %d %q %q", code, out, errOut)
	}
	written, _ := os.ReadFile(path)
	if !bytes.Equal(written, golden) {
		t.Fatalf("format --write did not write the accepted bytes")
	}
	if code, _, _ := call("check", path); code != 0 {
		t.Fatalf("the written file is refused")
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

// TestOutputFailure: a command whose output cannot be written exits 2 and
// says so on stderr.
func TestOutputFailure(t *testing.T) {
	file := vectors + "/accept/comments.interface.json"
	for _, args := range [][]string{{"check", file}, {"format", file}, {"digest", file}} {
		var errOut bytes.Buffer
		code := run(args, failingWriter{}, &errOut)
		if code != 2 || !strings.Contains(errOut.String(), "disk full") {
			t.Errorf("%v: exit %d, stderr %q; want 2 naming the write error", args, code, errOut.String())
		}
	}
}

func TestUsage(t *testing.T) {
	for _, args := range [][]string{nil, {"check"}, {"lint", "x"}, {"format", "--write"}, {"check", "a", "b"}, {"check", "missing.interface.json"}} {
		if code, _, _ := call(args...); code != 2 {
			t.Errorf("%v: exit %d, want 2", args, code)
		}
	}
}
