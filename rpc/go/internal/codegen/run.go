package codegen

import (
	"bytes"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/paulxiep/caravan/conformance/wire/description"
)

// RunOptions configures a batch run of caravan-gen-go.
type RunOptions struct {
	Caller  bool
	Package string
	Check   bool
	Inputs  []string
}

type plannedOutput struct {
	inPath  string
	outPath string
	content []byte
}

// Run pre-flights all inputs and, unless Check is set, writes all generated
// Go files. Any validation, collision, symlink, size, or ownership failure
// aborts before writing any file.
func Run(opts RunOptions) error {
	if len(opts.Inputs) == 0 {
		return errors.New("at least one .interface.json input file is required")
	}
	if opts.Package != "" && !IsValidPackageName(opts.Package) {
		return fmt.Errorf("invalid --package %q", opts.Package)
	}

	seenOut := make(map[string]string, len(opts.Inputs))
	pkgDecls := make(map[string]map[string]string)
	pkgNames := make(map[string]string)
	plan := make([]plannedOutput, 0, len(opts.Inputs))

	for _, inPath := range opts.Inputs {
		if inPath == "" {
			return errors.New("input path must not be empty")
		}
		origBase := filepath.Base(inPath)
		outBase, err := OutputFileName(origBase)
		if err != nil {
			return fmt.Errorf("%s: %w", inPath, err)
		}

		// Refuse symlinks, non-regular files, and files > 4 MiB.
		info, err := os.Lstat(inPath)
		if err != nil {
			return fmt.Errorf("stat %s: %w", inPath, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing symlink input %s", inPath)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("input %s is not a regular file", inPath)
		}
		if info.Size() > MaxFileBytes {
			return fmt.Errorf("input %s exceeds %d bytes", inPath, MaxFileBytes)
		}

		data, err := readBounded(inPath, MaxFileBytes)
		if err != nil {
			return fmt.Errorf("read %s: %w", inPath, err)
		}
		desc, err := description.Read(data)
		if err != nil {
			return fmt.Errorf("parse %s: %w", inPath, err)
		}

		// Resolve the raw parent before cleaning it. A symlink followed by
		// ".." can refer to a different directory than filepath.Dir reports.
		parent, _ := filepath.Split(inPath)
		dir, err := canonicalDir(parent)
		if err != nil {
			return fmt.Errorf("resolve directory for %s: %w", inPath, err)
		}
		pkg := opts.Package
		if pkg == "" {
			derived := filepath.Base(dir)
			if !IsValidPackageName(derived) {
				return fmt.Errorf("cannot derive valid Go package name from directory %q; pass --package", derived)
			}
			pkg = derived
		}

		outPath := filepath.Join(dir, outBase)
		folded := strings.ToLower(outPath)
		if prev, dup := seenOut[folded]; dup {
			return fmt.Errorf("output collision: %s and %s both map to %s", prev, inPath, outPath)
		}
		seenOut[folded] = inPath

		dirKey := strings.ToLower(dir)
		if prevPkg, ok := pkgNames[dirKey]; ok && prevPkg != pkg {
			return fmt.Errorf("package mismatch in %s: %q vs %q", dir, prevPkg, pkg)
		}
		pkgNames[dirKey] = pkg

		generated, err := Generate(desc, Options{
			Package:  pkg,
			OrigBase: origBase,
			Caller:   opts.Caller,
		})
		if err != nil {
			return fmt.Errorf("generate %s: %w", inPath, err)
		}
		if int64(len(generated)) > MaxFileBytes {
			return fmt.Errorf("generated output %s for %s is %d bytes, exceeding the %d-byte limit", outPath, inPath, len(generated), MaxFileBytes)
		}
		decls, err := topLevelDecls(outBase, generated)
		if err != nil {
			return fmt.Errorf("inspect generated symbols for %s: %w", inPath, err)
		}
		dirDecls := pkgDecls[dirKey]
		if dirDecls == nil {
			dirDecls = make(map[string]string, len(decls))
			pkgDecls[dirKey] = dirDecls
		}
		for _, sym := range decls {
			if prevIn, dup := dirDecls[sym]; dup {
				return fmt.Errorf("package-level symbol %q is declared by both %s and %s in package %q (%s); generate conflicting descriptions into separate Go packages",
					sym, prevIn, inPath, pkg, dir)
			}
			dirDecls[sym] = inPath
		}

		// Pre-flight existing target file.
		outInfo, statErr := os.Lstat(outPath)
		if statErr == nil {
			if outInfo.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("refusing to overwrite symlink %s", outPath)
			}
			if !outInfo.Mode().IsRegular() {
				return fmt.Errorf("refusing to overwrite non-regular file %s", outPath)
			}
			if outInfo.Size() > MaxFileBytes {
				return fmt.Errorf("existing file %s exceeds %d bytes", outPath, MaxFileBytes)
			}
			existing, err := readBounded(outPath, MaxFileBytes)
			if err != nil {
				return fmt.Errorf("read existing %s: %w", outPath, err)
			}
			if opts.Check {
				if !bytes.Equal(existing, generated) {
					return fmt.Errorf("%s is out of date (regenerate with caravan-gen-go)", outPath)
				}
			} else {
				if err := verifyOwnership(outPath, existing, origBase, opts.Caller); err != nil {
					return err
				}
			}
		} else if os.IsNotExist(statErr) {
			if opts.Check {
				return fmt.Errorf("missing generated file %s", outPath)
			}
		} else {
			return fmt.Errorf("stat %s: %w", outPath, statErr)
		}

		plan = append(plan, plannedOutput{
			inPath:  inPath,
			outPath: outPath,
			content: generated,
		})
	}

	if opts.Check {
		return nil
	}

	for _, item := range plan {
		if err := os.WriteFile(item.outPath, item.content, 0o644); err != nil {
			return fmt.Errorf("write %s: %w", item.outPath, err)
		}
	}
	return nil
}

func canonicalDir(dir string) (string, error) {
	if dir == "" {
		dir = "."
	}
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", err
	}
	return filepath.Abs(realDir)
}

func topLevelDecls(filename string, src []byte) ([]string, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filename, src, 0)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Recv == nil && d.Name != nil && d.Name.Name != "_" {
				names = append(names, d.Name.Name)
			}
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				switch s := spec.(type) {
				case *ast.TypeSpec:
					if s.Name != nil && s.Name.Name != "_" {
						names = append(names, s.Name.Name)
					}
				case *ast.ValueSpec:
					for _, id := range s.Names {
						if id != nil && id.Name != "_" {
							names = append(names, id.Name)
						}
					}
				}
			}
		}
	}
	return names, nil
}

func readBounded(path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("file exceeds %d bytes", maxBytes)
	}
	return data, nil
}

func verifyOwnership(outPath string, existing []byte, origBase string, caller bool) error {
	lines := strings.SplitN(string(existing), "\n", 3)
	if len(lines) < 2 {
		return fmt.Errorf("refusing to overwrite %s: missing caravan-gen-go provenance header", outPath)
	}
	line1 := strings.TrimSuffix(lines[0], "\r")
	line2 := strings.TrimSuffix(lines[1], "\r")
	wantLine2 := ProvenanceLine2(origBase, caller)
	if line1 != ProvenanceLine1 || line2 != wantLine2 {
		return fmt.Errorf("refusing to overwrite %s: provenance header does not match %q", outPath, wantLine2)
	}

	head := ParseGoHead(existing)
	wantKind := HeadWagon
	if caller {
		wantKind = HeadCaller
	}
	if head.Kind != wantKind || head.Form != "go" || head.File != origBase {
		return fmt.Errorf("refusing to overwrite %s: file head marker (%s, form=%q, file=%q) does not match (%s, form=%q, file=%q)",
			outPath, head.Kind, head.Form, head.File, wantKind, "go", origBase)
	}
	return nil
}
