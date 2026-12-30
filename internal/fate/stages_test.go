package fate

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"slices"
	"strings"
	"testing"
)

// The package works in four stages: what the file says, what its findings ask to change, what
// is decided of that, and what a hint says. The words and the limits of what is shown belong
// to the last one. These tests hold the others to that by the names that their files use.

// parsed returns the files of the package without its tests, by their names.
func parsed(t *testing.T) map[string]*ast.File {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]*ast.File{}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		out[name] = file
	}
	return out
}

// wordingNames are the names that make words, or limit what is shown of them: those listed
// here, and all that the files for the hints declare for the package or for a file.
func wordingNames(files map[string]*ast.File) map[string]bool {
	out := map[string]bool{}
	for _, name := range []string{"quote", "quoted", "join", "the", "list", "listed", "listItems", "view", "mostTold", "maxListed", "longest", "nouns"} {
		out[name] = true
	}
	for name, file := range files {
		if !strings.HasPrefix(name, "say") && name != "phrase.go" {
			continue
		}
		for _, d := range file.Decls {
			switch d := d.(type) {
			case *ast.FuncDecl:
				if d.Recv == nil || takesFile(d.Recv) {
					out[d.Name.Name] = true
				}
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					switch spec := spec.(type) {
					case *ast.TypeSpec:
						out[spec.Name.Name] = true
					case *ast.ValueSpec:
						for _, n := range spec.Names {
							out[n.Name] = true
						}
					}
				}
			}
		}
	}
	return out
}

// takesFile says whether one of some parameters is a file.
func takesFile(fields *ast.FieldList) bool {
	return fields != nil && slices.ContainsFunc(fields.List, func(field *ast.Field) bool {
		star, ok := field.Type.(*ast.StarExpr)
		if !ok {
			return false
		}
		name, ok := star.X.(*ast.Ident)
		return ok && name.Name == "file"
	})
}

// saysNoWords says whether a file is of a stage that makes no words.
func saysNoWords(name string) bool {
	return name == "verdict.go" || slices.ContainsFunc([]string{"facts_", "change", "decide_", "meet"}, func(stage string) bool { return strings.HasPrefix(name, stage) })
}

func TestOnlyHintsHaveWords(t *testing.T) {
	files := parsed(t)
	names, held := wordingNames(files), 0
	for _, name := range sortedKeys(files) {
		if !saysNoWords(name) {
			continue
		}
		held++
		for _, used := range wordsIn(files[name], names) {
			// A copy of the file in another state shows the same names.
			if name != "meet_order.go" || used != "view" {
				t.Errorf("%s uses %s", name, used)
			}
		}
	}
	if held < 12 || len(names) < 40 {
		t.Errorf("%d files are held to %d names", held, len(names))
	}
}

func wordsIn(file *ast.File, names map[string]bool) []string {
	var out []string
	eachUse(file, names, func(name string, _ []ast.Node) { out = append(out, name) })
	return out
}

// eachUse visits each place that uses one of some names, with what is around it. A list in a
// variable of that name is none.
func eachUse(file *ast.File, names map[string]bool, visit func(name string, around []ast.Node)) {
	var around []ast.Node
	ast.Inspect(file, func(n ast.Node) bool {
		if n == nil {
			around = around[:len(around)-1]
			return true
		}
		if id, ok := n.(*ast.Ident); ok && names[id.Name] {
			of, isMember := around[len(around)-1].(*ast.SelectorExpr)
			if id.Name != "list" || isMember && of.Sel == id {
				visit(id.Name, around)
			}
		}
		around = append(around, n)
		return true
	})
}

// TestRowsMakeWordsInPhrases: what a row says of a finding is made when the hint is told. A
// row can only quote before that where no file is at hand, as its table is made, and for its
// message.
func TestRowsMakeWordsInPhrases(t *testing.T) {
	files, held := parsed(t), 0
	for _, name := range sortedKeys(files) {
		if strings.HasPrefix(name, "rows_") || name == "rename.go" {
			held++
			for _, used := range outsidePhrases(files[name]) {
				t.Errorf("%s uses %s outside a phrase", name, used)
			}
		}
	}
	if held < 8 {
		t.Errorf("%d files are held to it", held)
	}
}

func outsidePhrases(file *ast.File) []string {
	making := map[string]bool{"quote": true, "quoted": true, "join": true, "the": true, "list": true, "listed": true, "listItems": true, "view": true, "String": true}
	var out []string
	eachUse(file, making, func(name string, around []ast.Node) {
		withFile, inPhrase := false, false
		for i, node := range around {
			switch node := node.(type) {
			case *ast.FuncDecl:
				withFile = withFile || takesFile(node.Recv) || takesFile(node.Type.Params)
			case *ast.FuncLit:
				withFile = withFile || takesFile(node.Type.Params)
				if pair, ok := around[i-1].(*ast.KeyValueExpr); ok {
					key, _ := pair.Key.(*ast.Ident)
					inPhrase = inPhrase || key != nil && key.Name == "named"
				}
				inPhrase = inPhrase || isPhrase(node.Type)
			}
		}
		if withFile && !inPhrase {
			out = append(out, name)
		}
	})
	return out
}

// isPhrase says whether a function takes nothing and returns a text.
func isPhrase(f *ast.FuncType) bool {
	if len(f.Params.List) > 0 || f.Results == nil || len(f.Results.List) != 1 {
		return false
	}
	result, ok := f.Results.List[0].Type.(*ast.Ident)
	return ok && result.Name == "string"
}

// TestStagesCanFail: the two tests above see what they are there to find.
func TestStagesCanFail(t *testing.T) {
	parse := func(body string) *ast.File {
		file, err := parser.ParseFile(token.NewFileSet(), "x.go", "package fate\n"+body, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		return file
	}
	if got := wordsIn(parse("func (f *file) x() bool { return f.listed(\"entries\", nil) == \"\" && maxListed > 1 }"), wordingNames(parsed(t))); !slices.Equal(got, []string{"listed", "maxListed"}) {
		t.Errorf("a decision on words: %q", got)
	}
	for body, want := range map[string]int{
		"var r = row{advise: func(f *file, h hit) advice { return tell(\"x\" + f.the(\"entries\", h.key)) }}":                  1,
		"var r = row{advise: func(f *file, h hit) advice { return tell(func() string { return f.the(\"entries\", h.key) }) }}": 0,
		"var r = row{named: func(f *file, p place) string { return quote(p.key) }}":                                            0,
		"func (f *file) x(id string) bool { return f.view.Key(id).Shown() }":                                                   1,
		"func made(key string) row { return row{message: quote(key)} }":                                                        0,
		"func (f *file) x(p phrase) bool { return p.String() == \"\" }":                                                        1,
	} {
		if got := outsidePhrases(parse(body)); len(got) != want {
			t.Errorf("%s: %q", body, got)
		}
	}
}
