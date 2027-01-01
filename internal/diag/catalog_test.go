package diag

import (
	"errors"
	"fmt"
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// wagonsCodes are the codes of the wagon list, in the order of its contract's
// table.
var wagonsCodes = []string{
	"wagons.options-invalid", "wagons.root-unreadable", "wagons.path-unreadable",
	"wagons.source-malformed", "wagons.marker-malformed", "wagons.marker-not-literal",
	"wagons.marker-conflict", "wagons.name-invalid", "wagons.description-name",
	"wagons.description-outside-scan", "wagons.description-missing",
	"wagons.description-unreadable", "wagons.description-invalid",
	"wagons.name-mismatch", "wagons.generated-stale", "wagons.marker-not-listed",
}

func inArea(codes []Code, area string) []Code {
	var in []Code
	for _, c := range codes {
		if c.Area() == area {
			in = append(in, c)
		}
	}
	return in
}

func TestCatalog(t *testing.T) {
	var got []string
	for _, c := range inArea(Codes(), "wagons") {
		got = append(got, c.String())
	}
	if !slices.Equal(got, wagonsCodes) {
		t.Errorf("codes of the area wagons:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(wagonsCodes, "\n"))
	}
}

func TestWagonsSeverities(t *testing.T) {
	// Only wagons.marker-not-listed is a warning (contract table).
	for _, c := range inArea(Codes(), "wagons") {
		want := SeverityError
		if c.String() == "wagons.marker-not-listed" {
			want = SeverityWarning
		}
		if c.Severity() != want {
			t.Errorf("%s: severity %v, want %v", c, c.Severity(), want)
		}
	}
}

func TestCatalogEntries(t *testing.T) {
	for _, c := range Codes() {
		if c.Severity() != SeverityError && c.Severity() != SeverityWarning {
			t.Errorf("code %q has no severity", c)
		}
		if c.Meaning() == "" {
			t.Errorf("code %q has no meaning", c)
		}
		if got, ok := Lookup(c.String()); !ok || got != c {
			t.Errorf("Lookup(%q) = %v, %v", c, got, ok)
		}
	}
	for _, name := range []string{"wagons.nope", ""} {
		if _, ok := Lookup(name); ok {
			t.Errorf("Lookup(%q), a code outside the catalog, succeeded", name)
		}
	}
}

// The checks below run over every code, whatever its area. Each returns one
// finding for each fault, so that the tests can also run it on a small module
// with a known one.
//
// They read source and do not run it, and one limit remains: a code spelled by
// joining strings at run time or by constant expression is not seen. Neither is
// an entry taken by its position from the catalog list or from what Codes
// returns, nor one found by such a string with Lookup. New refuses a reserved
// code from any of them. What is left is Diagnostic.Code, a plain string that
// any source can set: a retired code written there as a joined string, or with
// the String method of its entry, is neither seen nor refused.

var codeShape = regexp.MustCompile(`^([a-z]+)\.[a-z]+(-[a-z]+)*$`)

// shapeFaults reports the codes that are not "<area>.<name>" of a listed area.
func shapeFaults(codes []Code, areas []string) []string {
	var faults []string
	for _, c := range codes {
		m := codeShape.FindStringSubmatch(c.String())
		switch {
		case m == nil:
			faults = append(faults, fmt.Sprintf("code %q is not <area>.<name> in lowercase words joined by \"-\", without a digit", c))
		case m[1] != c.Area() || !slices.Contains(areas, m[1]):
			faults = append(faults, fmt.Sprintf("code %q: its area %q is not in the list of areas", c, c.Area()))
		}
	}
	return faults
}

// duplicateFaults reports each code that repeats an earlier one, reserved or
// not.
func duplicateFaults(codes []Code) []string {
	var faults []string
	seen := map[string]bool{}
	for _, c := range codes {
		if seen[c.String()] {
			faults = append(faults, fmt.Sprintf("code %q is in the catalog twice", c))
		}
		seen[c.String()] = true
	}
	return faults
}

const diagDir = "internal/diag/"

// unusedFaults reports the codes that are not reserved and that no source
// outside this package uses, in a file Go builds.
func unusedFaults(codes []Code, uses map[string][]use) []string {
	var faults []string
	for _, c := range codes {
		used := slices.ContainsFunc(uses[c.String()], func(u use) bool { return u.built && !strings.HasPrefix(u.at, diagDir) })
		if !c.Reserved() && !used {
			faults = append(faults, fmt.Sprintf("code %q is used by no source: use it, or mark it reserved if it is retired", c))
		}
	}
	return faults
}

// reservedFaults reports the reserved codes that a source uses, this package's
// own included. A reserved code has no variable, so its use is a string. A file
// Go does not build counts here: it can be built one day, and to refuse it costs
// nothing.
func reservedFaults(codes []Code, uses map[string][]use) []string {
	var faults []string
	for _, c := range codes {
		var at []string
		for _, u := range uses[c.String()] {
			at = append(at, u.at)
		}
		if c.Reserved() && len(at) > 0 {
			faults = append(faults, fmt.Sprintf("code %q is reserved and is used at %s", c, strings.Join(at, ", ")))
		}
	}
	return faults
}

// A declaration is one call to entry in the source of this package.
type declaration struct {
	variable string // empty for a reserved code, which is declared in the list
	code     string
	reserved bool
	at       string
}

// catalogSource is what the source of this package says about the catalog.
type catalogSource struct {
	variables []declaration // the codes bound to a package variable
	list      []declaration // the catalog list, in order
	faults    []string      // places that make or bind a Code in another way
}

// duplicates reports the codes that two declarations share, in the list or not.
func (s catalogSource) duplicates() []string {
	all := slices.Clone(s.variables)
	for _, d := range s.list {
		if d.variable == "" {
			all = append(all, d)
		}
	}
	var faults []string
	first := map[string]string{}
	for _, d := range all {
		if at, again := first[d.code]; again {
			faults = append(faults, fmt.Sprintf("code %q is declared twice, at %s and %s", d.code, at, d.at))
			continue
		}
		first[d.code] = d.at
	}
	return faults
}

// unlisted reports the variables that hold a code and are not in the list.
func (s catalogSource) unlisted() []string {
	var faults []string
	for _, v := range s.variables {
		if !slices.ContainsFunc(s.list, func(d declaration) bool { return d.variable == v.variable }) {
			faults = append(faults, fmt.Sprintf("%s: %s holds code %q and is not in the catalog list", v.at, v.variable, v.code))
		}
	}
	return faults
}

// catalogReader reads the non-test source of this package that Go builds. The
// package is type checked, so that a Code is recognized however its type is
// written.
type catalogReader struct {
	fset            *token.FileSet
	info            types.Info
	entry, reserved types.Object
	code            *types.Struct
	allowed         map[*ast.Ident]bool // the uses of entry and reserved already judged
	source          catalogSource
}

// readCatalog reads this package in the module at root. A Code is made in two
// places only: entry(...) as the value of a package variable, for a live code,
// and reserved(entry(...)) as an element of the catalog list, for a retired
// one. Anything else that makes, binds or changes one is a fault.
func readCatalog(root string) (catalogSource, error) {
	names, err := filepath.Glob(filepath.Join(root, "internal", "diag", "*.go"))
	if err != nil {
		return catalogSource{}, err
	}
	r := catalogReader{
		fset: token.NewFileSet(),
		info: types.Info{
			Types:      map[ast.Expr]types.TypeAndValue{},
			Uses:       map[*ast.Ident]types.Object{},
			Selections: map[*ast.SelectorExpr]*types.Selection{},
		},
		allowed: map[*ast.Ident]bool{},
	}
	var files []*ast.File
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		if built, err := builtByGo(name); err != nil {
			return catalogSource{}, err
		} else if !built {
			continue
		}
		file, err := parser.ParseFile(r.fset, name, nil, parser.SkipObjectResolution)
		if err != nil {
			return catalogSource{}, err
		}
		files = append(files, file)
	}
	// Imports are not loaded, which the checker reports as errors. The types and
	// objects of this package do not depend on them.
	conf := types.Config{Error: func(error) {}}
	pkg, _ := conf.Check(diagImport, r.fset, files, &r.info)
	r.entry, r.reserved = pkg.Scope().Lookup("entry"), pkg.Scope().Lookup("reserved")
	code := pkg.Scope().Lookup("Code")
	if r.entry == nil || r.reserved == nil || code == nil || pkg.Scope().Lookup("catalog") == nil {
		return catalogSource{}, fmt.Errorf("%s does not declare Code, entry, reserved and catalog", diagDir)
	}
	var ok bool
	if r.code, ok = code.Type().Underlying().(*types.Struct); !ok {
		return catalogSource{}, errors.New("Code is not a struct")
	}
	var list ast.Expr
	for _, file := range files {
		for _, decl := range file.Decls {
			group, ok := decl.(*ast.GenDecl)
			if !ok || group.Tok != token.VAR {
				continue
			}
			for _, spec := range group.Specs {
				v := spec.(*ast.ValueSpec)
				for i, value := range v.Values {
					if len(v.Values) == len(v.Names) && v.Names[i].Name == "catalog" {
						list = value
					} else if len(v.Values) == len(v.Names) {
						r.variable(v.Names[i], value)
					}
				}
			}
		}
	}
	if err := r.list(list); err != nil {
		return catalogSource{}, err
	}
	for _, file := range files {
		for _, decl := range file.Decls {
			r.otherCodes(decl)
		}
	}
	return r.source, nil
}

func (r *catalogReader) at(n ast.Node) string {
	p := r.fset.PositionFor(n.Pos(), false)
	return fmt.Sprintf("%s%s:%d", diagDir, filepath.Base(p.Filename), p.Line)
}

func (r *catalogReader) fault(n ast.Node, format string, args ...any) {
	r.source.faults = append(r.source.faults, r.at(n)+": "+fmt.Sprintf(format, args...))
}

// call returns the arguments of x if it is a call to fn, and marks it judged.
func (r *catalogReader) call(x ast.Expr, fn types.Object) ([]ast.Expr, bool) {
	call, ok := x.(*ast.CallExpr)
	if !ok {
		return nil, false
	}
	name, ok := call.Fun.(*ast.Ident)
	if !ok || r.info.Uses[name] != fn {
		return nil, false
	}
	r.allowed[name] = true
	return call.Args, true
}

// declared reads the arguments of a call to entry.
func (r *catalogReader) declared(x ast.Expr, args []ast.Expr) (declaration, bool) {
	if len(args) >= 2 {
		area, isArea := stringLiteral(args[0])
		name, isName := stringLiteral(args[1])
		if isArea && isName {
			return declaration{code: area + "." + name, at: r.at(x)}, true
		}
	}
	r.fault(x, "the area and the name given to entry are not string literals")
	return declaration{}, false
}

// variable reads one package variable.
func (r *catalogReader) variable(name *ast.Ident, value ast.Expr) {
	args, retired := r.call(value, r.reserved)
	if retired && len(args) == 1 {
		value = args[0]
	}
	args, ok := r.call(value, r.entry)
	if !ok {
		return
	}
	d, ok := r.declared(value, args)
	if !ok {
		return
	}
	if retired {
		r.fault(name, "reserved code %q is bound to the variable %s: declare it in the catalog list", d.code, name.Name)
	}
	d.variable, d.reserved = name.Name, retired
	r.source.variables = append(r.source.variables, d)
}

// list reads the catalog list.
func (r *catalogReader) list(x ast.Expr) error {
	lit, ok := x.(*ast.CompositeLit)
	if !ok {
		return errors.New("catalog is not declared as a list of its elements")
	}
	for _, element := range lit.Elts {
		if name, ok := element.(*ast.Ident); ok {
			i := slices.IndexFunc(r.source.variables, func(d declaration) bool { return d.variable == name.Name })
			if i >= 0 {
				r.source.list = append(r.source.list, r.source.variables[i])
				continue
			}
		}
		if args, ok := r.call(element, r.reserved); ok && len(args) == 1 {
			if inner, ok := r.call(args[0], r.entry); ok {
				if d, ok := r.declared(element, inner); ok {
					d.reserved = true
					r.source.list = append(r.source.list, d)
				}
				continue
			}
		}
		r.fault(element, "an element of the catalog list is neither a variable holding a code nor reserved(entry(...))")
	}
	return nil
}

// otherCodes reports what else in a declaration makes or changes a Code.
func (r *catalogReader) otherCodes(decl ast.Decl) {
	var in types.Object
	if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil {
		switch fn.Name.Name {
		case "entry":
			in = r.entry
		case "reserved":
			in = r.reserved
		}
	}
	write := func(x ast.Expr) {
		sel, ok := x.(*ast.SelectorExpr)
		if !ok || in != nil {
			return
		}
		s := r.info.Selections[sel]
		for i := range r.code.NumFields() {
			if s != nil && s.Obj() == r.code.Field(i) {
				r.fault(sel, "a field of a Code is written outside entry and reserved")
			}
		}
	}
	ast.Inspect(decl, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.Ident:
			if fn := r.info.Uses[n]; fn != nil && (fn == r.entry || fn == r.reserved) && !r.allowed[n] {
				r.fault(n, "%s is used other than to declare a code", n.Name)
			}
		case *ast.CompositeLit:
			t := r.info.TypeOf(n)
			if t == nil {
				return true
			}
			if p, ok := t.Underlying().(*types.Pointer); ok {
				t = p.Elem()
			}
			if in != r.entry && types.Identical(t.Underlying(), r.code) {
				r.fault(n, "a Code is written as a literal outside entry")
			}
		case *ast.AssignStmt:
			for _, x := range n.Lhs {
				write(x)
			}
		case *ast.UnaryExpr:
			if n.Op == token.AND {
				write(n.X)
			}
		}
		return true
	})
}

func stringLiteral(n ast.Node) (string, bool) {
	lit, ok := n.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(lit.Value)
	return s, err == nil
}

const diagImport = "github.com/paulxiep/caravan/internal/diag"

// A goFile is one non-test Go file of a module.
type goFile struct {
	path  string
	rel   string // slash-separated, relative to the module root
	built bool   // Go builds it by default for a system the module builds for
}

// goFiles walks the module at root. It leaves aside nested modules, vendor and
// testdata directories, directories whose name begins with "." or "_", and
// tests.
func goFiles(root string) ([]goFile, error) {
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		return nil, fmt.Errorf("%s is not a module root: %w", root, err)
	}
	var files []goFile
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if rel == "." {
				return nil
			}
			if name == "vendor" || name == "testdata" || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") {
				return fs.SkipDir
			}
			if _, err := os.Stat(filepath.Join(p, "go.mod")); err == nil {
				return fs.SkipDir
			} else if !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			return nil
		}
		if !d.Type().IsRegular() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		built, err := builtByGo(p)
		if err != nil {
			return err
		}
		files = append(files, goFile{path: p, rel: filepath.ToSlash(rel), built: built})
		return nil
	})
	return files, err
}

// builtByGo reports whether Go builds the file by default for at least one of
// the systems the module builds for. The rule is Go's own: a name that begins
// with "_" or ".", a system in the name, and the build constraints.
func builtByGo(filename string) (bool, error) {
	contexts, err := targets()
	if err != nil {
		return false, err
	}
	for _, ctx := range contexts {
		match, err := ctx.MatchFile(filepath.Dir(filename), filepath.Base(filename))
		if match || err != nil {
			return match, err
		}
	}
	return false, nil
}

var targets = sync.OnceValues(readTargets)

// readTargets returns the build context of each system the module builds for,
// with cgo on and no tags of its own.
//
// Package build holds the tool tags of the machine it runs on: the processor
// features, such as amd64.v1 and arm64.v8.0, and the toolchain's experiments,
// some of which depend on the system. The go command works them out for each
// target, so they are asked of it, and the answer is the same on every machine.
// They are the toolchain's defaults: a file built only with a GOAMD64, GOARM64
// or GOEXPERIMENT someone sets is not built by default.
func readTargets() ([]build.Context, error) {
	var contexts []build.Context
	for _, goos := range []string{"linux", "windows", "darwin"} {
		for _, goarch := range []string{"amd64", "arm64"} {
			cmd := exec.Command("go", "list", "-f", `{{join context.ToolTags " "}}`, "unsafe")
			cmd.Env = append(os.Environ(), "GOOS="+goos, "GOARCH="+goarch, "GOENV=off", "GO111MODULE=off",
				"GOTOOLCHAIN=local", "GOFLAGS=", "GOAMD64=", "GOARM64=", "GOEXPERIMENT=")
			var stderr strings.Builder
			cmd.Stderr = &stderr
			out, err := cmd.Output()
			if err != nil {
				return nil, fmt.Errorf("the tool tags of %s/%s: %w\n%s", goos, goarch, err, stderr.String())
			}
			ctx := build.Default
			ctx.GOOS, ctx.GOARCH, ctx.CgoEnabled = goos, goarch, true
			ctx.BuildTags, ctx.ToolTags = nil, strings.Fields(string(out))
			contexts = append(contexts, ctx)
		}
	}
	return contexts, nil
}

// A use is one place that uses a code.
type use struct {
	at    string // path:line
	built bool   // the file is one Go builds
}

// codeUses returns, for each code, the places where the module at root uses it.
// A use is a reference to the code's variable through an import of this
// package, or a string literal that is exactly the code, which is how source
// that sees only the public package writes one. A comment is not a use.
func codeUses(root string, codes []Code, variables []declaration) (map[string][]use, error) {
	files, err := goFiles(root)
	if err != nil {
		return nil, err
	}
	uses := map[string][]use{}
	for _, file := range files {
		if err := fileUses(file, codes, variables, uses); err != nil {
			return nil, err
		}
	}
	return uses, nil
}

// fileUses adds the uses in one file to uses.
func fileUses(from goFile, codes []Code, variables []declaration, uses map[string][]use) error {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, from.path, nil, 0)
	if err != nil {
		return err
	}
	imported := map[string]bool{} // every name the file gives this package
	for _, spec := range file.Imports {
		if p, _ := stringLiteral(spec.Path); p != diagImport {
			continue
		}
		name := "diag"
		if spec.Name != nil {
			name = spec.Name.Name
		}
		if name == "." {
			return fmt.Errorf("%s imports %s with a dot, which hides the uses of its codes", from.rel, diagImport)
		}
		imported[name] = true
	}
	ast.Inspect(file, func(n ast.Node) bool {
		code := ""
		switch n := n.(type) {
		case *ast.SelectorExpr:
			// The parser gives an identifier that names a parameter or a variable
			// of the file an object, and one that names an import none.
			if pkg, ok := n.X.(*ast.Ident); ok && imported[pkg.Name] && pkg.Obj == nil {
				i := slices.IndexFunc(variables, func(d declaration) bool { return d.variable == n.Sel.Name })
				if i >= 0 {
					code = variables[i].code
				}
			}
		case *ast.BasicLit:
			s, ok := stringLiteral(n)
			if ok && slices.ContainsFunc(codes, func(c Code) bool { return c.String() == s }) {
				code = s
			}
		}
		if code != "" {
			uses[code] = append(uses[code], use{fmt.Sprintf("%s:%d", from.rel, fset.PositionFor(n.Pos(), false).Line), from.built})
		}
		return true
	})
	return nil
}

func readModule(t *testing.T, root string, codes []Code) (catalogSource, map[string][]use) {
	t.Helper()
	source, err := readCatalog(root)
	if err != nil {
		t.Fatal(err)
	}
	uses, err := codeUses(root, codes, source.variables)
	if err != nil {
		t.Fatal(err)
	}
	return source, uses
}

func wantFaults(t *testing.T, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("faults:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func noFaults(t *testing.T, faults []string) {
	t.Helper()
	for _, f := range faults {
		t.Error(f)
	}
}

var moduleRoot = filepath.Join("..", "..")

func TestCodeShape(t *testing.T) {
	t.Run("catalog", func(t *testing.T) { noFaults(t, shapeFaults(Codes(), Areas())) })
	t.Run("control: a code with a digit", func(t *testing.T) {
		wantFaults(t, shapeFaults([]Code{
			entry("definition", "syntax", SeverityError, "m"),
			entry("definition", "version-2", SeverityError, "m"),
		}, Areas()), `code "definition.version-2" is not <area>.<name> in lowercase words joined by "-", without a digit`)
	})
	t.Run("control: an area outside the list", func(t *testing.T) {
		wantFaults(t, shapeFaults([]Code{
			entry("definition", "syntax", SeverityError, "m"),
			entry("other", "syntax", SeverityError, "m"),
		}, Areas()), `code "other.syntax": its area "other" is not in the list of areas`)
	})
}

func TestCodeUniqueness(t *testing.T) {
	t.Run("catalog", func(t *testing.T) {
		source, _ := readModule(t, moduleRoot, Codes())
		noFaults(t, duplicateFaults(Codes()))
		noFaults(t, source.duplicates())
	})
	first := entry("definition", "syntax", SeverityError, "m")
	other := entry("definition", "empty", SeverityError, "m")
	again := entry("definition", "syntax", SeverityWarning, "another meaning")
	const want = `code "definition.syntax" is in the catalog twice`
	t.Run("control: a code entered twice", func(t *testing.T) {
		wantFaults(t, duplicateFaults([]Code{first, other, again}), want)
	})
	t.Run("control: a reserved code entered again", func(t *testing.T) {
		wantFaults(t, duplicateFaults([]Code{reserved(first), other, again}), want)
	})
	t.Run("control: a code declared twice and listed once", func(t *testing.T) {
		codes, root := smallModule(t, `var Again = entry("definition", "used", 2, "another meaning")`, "")
		source, _ := readModule(t, root, codes)
		wantFaults(t, source.duplicates(), `code "definition.used" is declared twice, at internal/diag/catalog.go:21 and internal/diag/catalog.go:32`)
	})
	t.Run("control: a reserved code declared again", func(t *testing.T) {
		codes, root := smallModule(t, `var Again = entry("definition", "retired", 1, "m")`, "")
		source, _ := readModule(t, root, codes)
		wantFaults(t, source.duplicates(), `code "definition.retired" is declared twice, at internal/diag/catalog.go:32 and internal/diag/catalog.go:30`)
	})
}

// TestCodeDeclarations checks that every Code comes from entry, that a live one
// is a listed variable, and that a reserved one has no variable.
func TestCodeDeclarations(t *testing.T) {
	t.Run("catalog", func(t *testing.T) {
		source, _ := readModule(t, moduleRoot, Codes())
		noFaults(t, source.faults)
		noFaults(t, source.unlisted())
		// What was read is what the package holds.
		var read, held []string
		for _, d := range source.list {
			read = append(read, fmt.Sprintf("%s %v", d.code, d.reserved))
		}
		for _, c := range Codes() {
			held = append(held, fmt.Sprintf("%s %v", c, c.Reserved()))
		}
		if !slices.Equal(read, held) {
			t.Errorf("the source lists:\n%s\nthe catalog holds:\n%s", strings.Join(read, "\n"), strings.Join(held, "\n"))
		}
	})
	const literal = "internal/diag/catalog.go:32: a Code is written as a literal outside entry"
	const other = "internal/diag/catalog.go:32: entry is used other than to declare a code"
	for _, tc := range []struct{ name, more, want string }{
		{"a sound catalog", "", ""},
		{"a literal", `var Z = Code{name: "definition.Z9", area: "nowhere"}`, literal},
		{"a literal without its type", `var Z = []*Code{{name: "definition.Z9"}}`, literal},
		{"a literal of a type made from Code", `type other Code; var Z = Code(other{name: "definition.Z9"})`, literal},
		{"a field written", `func z() Code { c := DefinitionUsed; c.name = "definition.Z9"; return c }`, "internal/diag/catalog.go:32: a field of a Code is written outside entry and reserved"},
		{"entry called in a function", `func z() Code { return entry("definition", "z", 1, "m") }`, other},
		{"entry under another name", `var z = entry`, other},
		{"a reserved code bound to a variable", `var Old = reserved(entry("definition", "old", 1, "m"))`, `internal/diag/catalog.go:32: reserved code "definition.old" is bound to the variable Old: declare it in the catalog list`},
	} {
		t.Run("control: "+tc.name, func(t *testing.T) {
			codes, root := smallModule(t, tc.more, "")
			source, _ := readModule(t, root, codes)
			var want []string
			if tc.want != "" {
				want = []string{tc.want}
			}
			wantFaults(t, source.faults, want...)
		})
	}
	t.Run("control: a code left out of the list", func(t *testing.T) {
		codes, root := smallModule(t, `var Left = entry("definition", "left", 1, "m")`, "")
		source, _ := readModule(t, root, codes)
		wantFaults(t, source.faults)
		wantFaults(t, source.unlisted(), `internal/diag/catalog.go:32: Left holds code "definition.left" and is not in the catalog list`)
	})
}

func TestCodeUse(t *testing.T) {
	t.Run("catalog", func(t *testing.T) {
		_, uses := readModule(t, moduleRoot, Codes())
		noFaults(t, unusedFaults(Codes(), uses))
	})
	const unused = `code "definition.unused" is used by no source: use it, or mark it reserved if it is retired`
	for _, tc := range []struct {
		name, more string
		want       []string
	}{
		{"control: a code no source uses", "", []string{unused}},
		{"control: a parameter that hides the import", "func f(found struct{ DefinitionUnused int }) int { return found.DefinitionUnused }", []string{unused}},
		{"control: a variable that hides the import", "func f() int { found := struct{ DefinitionUnused int }{}; return found.DefinitionUnused }", []string{unused}},
		{"the first of two import names", "var d = found.DefinitionUnused", nil},
		{"the second of two import names", "var d = again.DefinitionUnused", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			codes, root := smallModule(t, "", tc.more)
			_, uses := readModule(t, root, codes)
			wantFaults(t, unusedFaults(codes, uses), tc.want...)
		})
	}
}

func TestCodeReservation(t *testing.T) {
	t.Run("catalog", func(t *testing.T) {
		_, uses := readModule(t, moduleRoot, Codes())
		noFaults(t, reservedFaults(Codes(), uses))
	})
	const want = `code "definition.retired" is reserved and is used at `
	for _, tc := range []struct{ name, inDiag, outside, want string }{
		{"control: a reserved code used again", "", `var d = "definition.retired"`, want + "internal/load/load.go:15"},
		{"control: a reserved code used again in this package", `func z() (Code, bool) { return Lookup("definition.retired") }`, "", want + "internal/diag/catalog.go:32"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			codes, root := smallModule(t, tc.inDiag, tc.outside)
			_, uses := readModule(t, root, codes)
			wantFaults(t, reservedFaults(codes, uses), tc.want)
		})
	}
}

// TestTargetsIgnoreTheMachine reads the targets again as if on another machine,
// with other settings.
func TestTargetsIgnoreTheMachine(t *testing.T) {
	want, err := targets()
	if err != nil {
		t.Fatal(err)
	}
	host := build.Default
	t.Cleanup(func() { build.Default = host })
	for _, other := range []struct {
		goarch string
		tags   []string
	}{
		{"amd64", []string{"amd64.v1", "amd64.v2", "amd64.v3"}},
		{"arm64", []string{"arm64.v9.0", "arm64.v8.0", "arm64.v8.1"}},
	} {
		build.Default.GOOS, build.Default.GOARCH, build.Default.CgoEnabled = "plan9", other.goarch, false
		build.Default.BuildTags, build.Default.ToolTags = []string{"sometag"}, other.tags
		t.Setenv("GOAMD64", "v3")
		t.Setenv("GOARM64", "v9.0")
		t.Setenv("GOEXPERIMENT", "nogreenteagc")
		t.Setenv("GOFLAGS", "-tags=sometag")
		got, err := readTargets()
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("on %s the targets are\n%+v\nwant\n%+v", other.goarch, got, want)
		}
	}
	// The baseline of each architecture, and nothing of the other.
	for _, ctx := range want {
		var features []string
		for _, tag := range ctx.ToolTags {
			if !strings.HasPrefix(tag, "goexperiment.") {
				features = append(features, tag)
			}
		}
		if baseline := map[string]string{"amd64": "amd64.v1", "arm64": "arm64.v8.0"}[ctx.GOARCH]; !slices.Equal(features, []string{baseline}) {
			t.Errorf("%s/%s has the feature tags %q, want %q", ctx.GOOS, ctx.GOARCH, features, baseline)
		}
	}
}

// TestBuiltFiles runs the checks on a module where one more file, alone, holds
// the string "definition.unused", or makes a Code in this package.
func TestBuiltFiles(t *testing.T) {
	const unused = `code "definition.unused" is used by no source: use it, or mark it reserved if it is retired`
	for _, tc := range []struct {
		name, constraint string
		built            bool
	}{
		{"_scratch.go", "", false},
		{".scratch.go", "", false},
		{"ignored.go", "//go:build ignore\n\n", false},
		{"tagged.go", "//go:build sometag\n\n", false},
		{"uses_plan9.go", "", false},
		{"uses_windows.go", "", true},
		{"uses_darwin_arm64.go", "", true},
		{"constrained.go", "//go:build !linux && cgo\n\n", true},
		{"generated.go", "// Code generated by a tool. DO NOT EDIT.\n\n", true},
		{"with_windows_arm64.go", "//go:build arm64.v8.0\n\n", true},
		{"without_windows_arm64.go", "//go:build !arm64.v8.0\n\n", false},
		{"above_windows_arm64.go", "//go:build arm64.v8.1\n\n", false},
		{"other_windows_arm64.go", "//go:build amd64.v1\n\n", false},
		{"with_linux_amd64.go", "//go:build amd64.v1\n\n", true},
		{"without_linux_amd64.go", "//go:build !amd64.v1\n\n", false},
		{"above_linux_amd64.go", "//go:build amd64.v2\n\n", false},
		{"other_linux_amd64.go", "//go:build arm64.v8.0\n\n", false},
	} {
		var wantUnused, wantLiteral []string
		if tc.built {
			wantLiteral = []string{fmt.Sprintf("internal/diag/%s:%d: a Code is written as a literal outside entry", tc.name, 3+strings.Count(tc.constraint, "\n"))}
		} else {
			wantUnused = []string{unused}
		}
		t.Run("control: a use in "+tc.name, func(t *testing.T) {
			codes, root := smallModule(t, "", "", [2]string{"internal/load/" + tc.name, tc.constraint + "package load\n\nvar d = \"definition.unused\"\n"})
			_, uses := readModule(t, root, codes)
			wantFaults(t, unusedFaults(codes, uses), wantUnused...)
		})
		t.Run("control: a literal in this package in "+tc.name, func(t *testing.T) {
			codes, root := smallModule(t, "", "", [2]string{"internal/diag/" + tc.name, tc.constraint + "package diag\n\nvar Z = Code{name: \"definition.Z9\"}\n"})
			source, _ := readModule(t, root, codes)
			wantFaults(t, source.faults, wantLiteral...)
		})
		t.Run("control: a reserved code in "+tc.name, func(t *testing.T) {
			codes, root := smallModule(t, "", "", [2]string{"internal/load/" + tc.name, tc.constraint + "package load\n\nvar d = \"definition.retired\"\n"})
			_, uses := readModule(t, root, codes)
			wantFaults(t, reservedFaults(codes, uses),
				fmt.Sprintf(`code "definition.retired" is reserved and is used at internal/load/%s:%d`, tc.name, 3+strings.Count(tc.constraint, "\n")))
		})
	}
}

// smallModule writes a module with a catalog of four codes and returns the
// catalog and the module's root. One code is used through its variable, one as
// a string, one is reserved, and one appears only where a use does not count.
// inDiag is line 32 of the catalog's file, and outside is line 15 of the file
// that holds the uses. The files of extra are added, by name and content.
func smallModule(t *testing.T, inDiag, outside string, extra ...[2]string) ([]Code, string) {
	t.Helper()
	const noUse = "package x\n\nvar c = \"definition.unused\"\n"
	root := t.TempDir()
	files := map[string]string{
		"go.mod": "module example.test/small\n",
		"internal/diag/catalog.go": `package diag

type Code struct {
	name     string
	area     string
	severity int
	meaning  string
	reserved bool
}

func entry(area, name string, s int, meaning string) Code {
	return Code{name: area + "." + name, area: area, severity: s, meaning: meaning}
}

func reserved(c Code) Code {
	c.reserved = true
	return c
}

var (
	DefinitionUsed    = entry("definition", "used", 1, "m")
	DefinitionWritten = entry("definition", "written", 1, "m")
	DefinitionUnused  = entry("definition", "unused", 1, "m")
)

var catalog = []Code{
	DefinitionUsed,
	DefinitionWritten,
	DefinitionUnused,
	reserved(entry("definition", "retired", 1, "m")),
}
` + inDiag + "\n",
		"internal/load/load.go": `package load

import (
	found "` + diagImport + `"
	again "` + diagImport + `"
)

// found.DefinitionUnused and "definition.unused" in a comment are not uses.
var (
	a = found.DefinitionUsed
	b = "definition.written"
	c = "see definition.unused"
)

` + outside + "\n",
		"internal/load/load_test.go": noUse,
		"internal/diag/print.go":     strings.Replace(noUse, "package x", "package diag", 1),
		"testdata/x.go":              noUse,
		"vendor/x/x.go":              noUse,
		".hidden/x.go":               noUse,
		"_old/x.go":                  noUse,
		"nested/go.mod":              "module example.test/nested\n",
		"nested/x.go":                noUse,
	}
	for _, f := range extra {
		files[f[0]] = f[1]
	}
	for name, content := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return []Code{
		entry("definition", "used", SeverityError, "m"),
		entry("definition", "written", SeverityError, "m"),
		entry("definition", "unused", SeverityError, "m"),
		reserved(entry("definition", "retired", SeverityError, "m")),
	}, root
}
