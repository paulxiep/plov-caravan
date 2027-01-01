// Command panicscan reports every call to the built-in panic in the hand-written, non-test Go source of one
// module.
//
// It walks the module's directory, so what it reads does not depend on the platform it runs on: a file that only
// builds on another operating system, or in a directory that holds nothing else, is read like any other. It leaves
// aside what is not this module's own source: nested modules, vendor and testdata directories, directories whose
// name begins with "." or "_", and any directory named with -skip. Of the files that remain it leaves aside tests
// and generated files, as go/ast recognizes them.
//
// A file is parsed, and a call is a call expression whose function is the identifier panic. A comment that holds
// the text is not a call, and a comment between the name and its parenthesis does not hide one. Names are not
// resolved: a call to a local function or variable named panic is reported too, so the name is not to be shadowed.
// A place is the physical one in the file; a //line directive does not move it.
//
// Usage: panicscan [-skip dir]... <module root>
//
// It prints one line for each call, as path:line:column, and exits 1 if there is any. A file it cannot read or
// parse, a root that holds no go.mod, and a walk that reads no Go file are errors, and it exits 2.
package main

import (
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// A finding is one call to panic.
type finding struct {
	file   string // slash-separated, relative to the module root
	line   int
	column int
}

type skipList []string

func (s *skipList) String() string { return strings.Join(*s, ",") }

func (s *skipList) Set(v string) error {
	clean := path.Clean(filepath.ToSlash(v))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || path.IsAbs(clean) {
		return fmt.Errorf("-skip %q: a directory inside the module, relative to its root", v)
	}
	*s = append(*s, clean)
	return nil
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("panicscan", flag.ContinueOnError)
	flags.SetOutput(stderr)
	var skip skipList
	flags.Var(&skip, "skip", "a directory to leave aside, relative to the module root; may be repeated")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() != 1 {
		fmt.Fprintln(stderr, "usage: panicscan [-skip dir]... <module root>")
		return 2
	}
	findings, checked, err := scan(flags.Arg(0), skip)
	if err != nil {
		fmt.Fprintf(stderr, "panicscan: %v\n", err)
		return 2
	}
	for _, f := range findings {
		fmt.Fprintf(stdout, "%s:%d:%d: call to panic\n", f.file, f.line, f.column)
	}
	if len(findings) > 0 {
		fmt.Fprintf(stderr, "panicscan: %d call(s) to panic in %d non-test Go files\n", len(findings), checked)
		return 1
	}
	fmt.Fprintf(stdout, "panicscan: no call to panic in %d non-test Go files\n", checked)
	return 0
}

// scan walks the module at root and returns the calls to panic in its own hand-written, non-test Go files, with
// the number of files it parsed and kept.
func scan(root string, skip []string) ([]finding, int, error) {
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		return nil, 0, fmt.Errorf("%s is not a module root: %w", root, err)
	}
	skipped := make(map[string]bool, len(skip))
	for _, s := range skip {
		skipped[s] = true
	}
	var findings []finding
	checked := 0
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if rel == "." {
				return nil
			}
			name := d.Name()
			if name == "vendor" || name == "testdata" || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") || skipped[rel] {
				return fs.SkipDir
			}
			if _, err := os.Stat(filepath.Join(p, "go.mod")); err == nil {
				return fs.SkipDir
			} else if !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			return nil
		}
		if !d.Type().IsRegular() || !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}
		calls, generated, err := panicCalls(p, rel)
		if err != nil {
			return err
		}
		if generated {
			return nil
		}
		checked++
		findings = append(findings, calls...)
		return nil
	})
	if err != nil {
		return nil, 0, err
	}
	if checked == 0 {
		return nil, 0, fmt.Errorf("%s holds no hand-written, non-test Go file", root)
	}
	sort.Slice(findings, func(i, j int) bool {
		a, b := findings[i], findings[j]
		if a.file != b.file {
			return a.file < b.file
		}
		if a.line != b.line {
			return a.line < b.line
		}
		return a.column < b.column
	})
	return findings, checked, nil
}

// panicCalls parses one file. It reports whether the file is generated, and otherwise its calls to panic.
func panicCalls(filename, rel string) ([]finding, bool, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filename, nil, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return nil, false, fmt.Errorf("%s: %w", rel, err)
	}
	if ast.IsGenerated(file) {
		return nil, true, nil
	}
	var calls []finding
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if id, ok := ast.Unparen(call.Fun).(*ast.Ident); ok && id.Name == "panic" {
			pos := fset.PositionFor(id.Pos(), false)
			calls = append(calls, finding{file: rel, line: pos.Line, column: pos.Column})
		}
		return true
	})
	return calls, false, nil
}
