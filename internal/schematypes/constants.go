package schematypes

import (
	"errors"
	"fmt"
	"go/ast"
	"go/constant"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Constants reads the Go files of a directory, tests aside, and returns the
// values of the package's constants whose type is a string type of the same
// package. The key is the type as reflect names it, such as
// "definition.Runtime".
//
// Reading the source leaves no list to keep: a constant that is declared is a
// constant that is compared.
func Constants(dir string) (map[string][]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	fset := token.NewFileSet()
	var files []*ast.File
	for _, e := range entries {
		if name := e.Name(); !e.IsDir() && strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go") {
			f, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, parser.SkipObjectResolution)
			if err != nil {
				return nil, err
			}
			files = append(files, f)
		}
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("%s holds no Go file", dir)
	}
	// The imports are not read, so the check meets names it does not know. It
	// goes on after each, and a constant that needed one has no value below.
	conf := types.Config{Importer: noImports{}, Error: func(error) {}}
	pkg, _ := conf.Check(files[0].Name.Name, fset, files, nil)

	out := map[string][]string{}
	for _, name := range pkg.Scope().Names() {
		c, ok := pkg.Scope().Lookup(name).(*types.Const)
		if !ok {
			continue
		}
		named, ok := types.Unalias(c.Type()).(*types.Named)
		if !ok {
			continue
		}
		if basic, ok := named.Underlying().(*types.Basic); !ok || basic.Info()&types.IsString == 0 {
			continue
		}
		if c.Val().Kind() != constant.String {
			return nil, fmt.Errorf("the value of the constant %s cannot be read from the package alone", name)
		}
		key := pkg.Name() + "." + named.Obj().Name()
		out[key] = append(out[key], constant.StringVal(c.Val()))
	}
	for _, values := range out {
		slices.Sort(values)
	}
	return out, nil
}

type noImports struct{}

func (noImports) Import(string) (*types.Package, error) {
	return nil, errors.New("imports are not read")
}
