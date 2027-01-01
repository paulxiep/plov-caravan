package load

import (
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/display"
	"github.com/paulxiep/caravan/internal/structure"
)

// TestSyntaxPlaces holds the place of each error the YAML library's parser raises,
// and of those of its scanner an author is likely to meet. Each is read three
// times: with its block starting on the first line, where the line in the
// library's message is that of the fault, and further down, where it is not; and
// after a line of characters of several bytes.
func TestSyntaxPlaces(t *testing.T) {
	for _, tc := range []struct {
		text    string
		at      Position
		message string
		block   int // the line the message names, if it names one
	}{
		// The parser's errors.
		{"- a\nb: 1\n", Position{2, 1}, "did not find expected '-' indicator, in the list that begins on line %", 1},
		{"a: 1\nb: 2\n- c\n", Position{3, 1}, "did not find expected key, in the map that begins on line %", 1},
		{"a: \"x\" y\n", Position{1, 8}, "did not find expected key", 0},
		{"a: [1, 2\nb: 3\n", Position{2, 2}, "did not find expected ',' or ']', in the list that begins on line %", 1},
		{"a: {b: 1,\n  c: 2 d: 3}\n", Position{2, 9}, "did not find expected ',' or '}', in the map that begins on line %", 1},
		{"a: ]\n", Position{1, 4}, "did not find expected node content", 0},
		{"a: 1\nb: 2\nc: !x!y 3\n", Position{3, 4}, "found undefined tag handle", 0},
		// The scanner's.
		{"a: 1\nb: c: d\n", Position{2, 5}, "mapping values are not allowed in this context", 0},
		{"a:\n\tb: 1\n", Position{2, 1}, "found character that cannot start any token", 0},
		{"a: @b\n", Position{1, 4}, "found character that cannot start any token", 0},
		{"a: 1\nb: \"c\nd: 1\n", Position{2, 4}, "found unexpected end of stream in what begins here", 0},
		{"a: 1\nb\nc: 1\n", Position{2, 1}, "could not find expected ':' in what begins here", 0},
		{"a: 1\nb: \"c\\qd\"\n", Position{2, 6}, "found unknown escape character", 0},
		// No error to either.
		{"a: 1\nb: [*c]\n", Position{2, 5}, "an alias stands here for an anchor that the file does not have before it", 0},
	} {
		for prefix, lines := range map[string]int{"": 0, "# é\n\n# ü\n": 3, "\r\n\r\n": 2} {
			_, found := Read("", []byte(prefix+tc.text))
			want := strings.Replace(tc.message, "%", string(rune('0'+tc.block+lines)), 1)
			if len(found) != 1 || found[0].Code != diag.DefinitionSyntax.String() || found[0].Message != "the file is not valid YAML: "+want || (Position{found[0].Line, found[0].Column}) != (Position{tc.at.Line + lines, tc.at.Column}) {
				t.Errorf("%q:\n%+v\nwant %v %s", prefix+tc.text, found, Position{tc.at.Line + lines, tc.at.Column}, want)
			}
		}
	}
	_, found := Read("", []byte("%TAG !a! b\n{a: 1}\n"))
	if len(found) != 1 || found[0].Line != 2 || !strings.HasSuffix(found[0].Message, "did not find expected <document start>") {
		t.Errorf("%+v", found)
	}
	// Directives stand before anything else, so there is no block around them.
	_, found = Read("", []byte("# é\n%TAG !a! b\n%TAG !a! c\n---\na: 1\n"))
	if len(found) != 1 || found[0].Line != 3 || !strings.HasSuffix(found[0].Message, "found duplicate %TAG directive") {
		t.Errorf("%+v", found)
	}
	_, found = Read("", []byte("%YAML 1.1\n%YAML 1.1\n---\na: 1\n"))
	if len(found) != 1 || found[0].Line != 2 || !strings.HasSuffix(found[0].Message, "found duplicate %YAML directive") {
		t.Errorf("%+v", found)
	}
}

// TestColumnsOfSyntaxErrors: the library counts code points, and a finding bytes.
func TestColumnsOfSyntaxErrors(t *testing.T) {
	_, found := Read("", []byte("a: 1\n\"é\": \"ü\" x\n"))
	if len(found) != 1 || (Position{found[0].Line, found[0].Column}) != (Position{2, 12}) {
		t.Errorf("%+v", found)
	}
}

// TestTags writes a tag in every place one can stand, and requires one finding, at
// the value or the key it stands before.
func TestTags(t *testing.T) {
	for _, tag := range []string{"!", "!<!>", "!!str", "!x", "!<tag:yaml.org,2002:str>"} {
		for text, want := range map[string]struct {
			pointer string
			at      Position
		}{
			"a: TAG 80\nb: 1\n":              {"/a", Position{1, 1}},
			"a: TAG\nb: 1\n":                 {"/a", Position{1, 1}},
			"a: &x TAG 80\n":                 {"/a", Position{1, 1}},
			"a: TAG &x 80\n":                 {"/a", Position{1, 1}},
			"a: &x\n  TAG 80\nb: 1\n":        {"/a", Position{1, 1}},
			"a: &x # !\n\n  # c\n  TAG 80\n": {"/a", Position{1, 1}},
			"a: TAG |\n  text\n":             {"/a", Position{1, 1}},
			"a: TAG \"80\"\n":                {"/a", Position{1, 1}},
			"a: [1, TAG 80, 2]\n":            {"/a/1", Position{1, 8}},
			"a: [1, &x TAG 80, 2]\n":         {"/a/1", Position{1, 8}},
			"a:\n  - 1\n  - TAG 80\n":        {"/a/1", Position{3, 5}},
			"a: { b: 1, c: TAG 80 }\n":       {"/a/c", Position{1, 12}},
			"a: { TAG b: 1, c: 80 }\n":       {"/a/b", Position{1, 6}},
			"TAG a: 1\nb: 1\n":               {"/a", Position{1, 1}},
			"b: 1\nTAG a: 1\n":               {"/a", Position{2, 1}},
			"b:\nTAG a: 1\n":                 {"/a", Position{2, 1}},
			"b: &x\nTAG a: 1\n":              {"/a", Position{2, 1}},
			"? b\nTAG a: 1\n":                {"/a", Position{2, 1}},
			"c:\n  ? b\nTAG a: 1\n":          {"/a", Position{3, 1}},
			"b: &x\n  TAG a: 1\n":            {"/b", Position{2, 3}},
			"b: &x\n  c: 1\n  TAG a: 1\n":    {"/b", Position{3, 3}},
			"b: TAG\n  a: 1\n":               {"/b", Position{1, 1}},
			"b: TAG {a: 1}\n":                {"/b", Position{1, 1}},
			"b: &x TAG\n  - 1\n":             {"/b", Position{1, 1}},
			"TAG\na: 1\n":                    {"", Position{1, 1}},
		} {
			text = strings.ReplaceAll(text, "TAG", tag)
			_, found := Read("", []byte(text))
			if len(found) != 1 || found[0].Code != diag.DefinitionUnsupportedValue.String() || found[0].Pointer != want.pointer || (Position{found[0].Line, found[0].Column}) != want.at {
				t.Errorf("%q: %+v, want %+v", text, found, want)
			}
		}
	}
	for _, text := range []string{"a: \"! b\"\n", "a: b ! c\n", "a: &x\nb: |\n  ! c\n", "a: &x # !\n  80\n", "a: 1 # ! b\n", "? a\n# !\n"} {
		if _, found := Read("", []byte(text)); len(found) > 0 {
			t.Errorf("%q: %+v", text, found)
		}
	}
}

// TestLibraryMessages holds what this package knows of the YAML library's errors
// to the library's source: each error of its parser, by name, and each phrase and
// message in the tables that decide how an error is worded.
func TestLibraryMessages(t *testing.T) {
	file, _ := runtime.FuncForPC(reflect.ValueOf(yaml.Unmarshal).Pointer()).FileLine(0)
	source := func(name string) string {
		data, err := os.ReadFile(filepath.Join(filepath.Dir(file), name))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	parser, scanner := source("parserc.go"), source("scannerc.go")

	known := map[string]bool{
		"did not find expected <stream-start>":   true, // no text gives it
		"found incompatible YAML document":       true, // reported before the library reads, see otherYAML
		"did not find expected <document start>": true,
		"found duplicate %YAML directive":        true,
		"found duplicate %TAG directive":         true,
		"found undefined tag handle":             true,
		"did not find expected node content":     true,
		"did not find expected '-' indicator":    true,
		"did not find expected key":              true,
		"did not find expected ',' or ']'":       true,
		"did not find expected ',' or '}'":       true,
	}
	messages := regexp.MustCompile(`"((?:did not find|found) [^"]*)"`).FindAllStringSubmatch(parser, -1)
	seen := map[string]bool{}
	for _, m := range messages {
		seen[m[1]] = true
	}
	if !reflect.DeepEqual(seen, known) {
		t.Errorf("the library's parser has the errors %v", seen)
	}
	blocks := map[string]bool{}
	for _, m := range regexp.MustCompile(`"(while parsing a (?:block|flow) (?:mapping|sequence|collection))"`).FindAllStringSubmatch(parser, -1) {
		blocks[m[1]] = true
		if around[m[1]] == "" {
			t.Errorf("no word for %q", m[1])
		}
	}
	if len(blocks) != len(around) {
		t.Errorf("the library has %v", blocks)
	}
	for message := range unfinished {
		if !strings.Contains(scanner, `"`+message+`"`) {
			t.Errorf("the library has no error %q", message)
		}
	}
}

// TestLibraryMessagesListed: every error that is passed on is a whole constant in the
// library's source, so none can hold a part of a text, and a text gives it.
func TestLibraryMessagesListed(t *testing.T) {
	file, _ := runtime.FuncForPC(reflect.ValueOf(yaml.Unmarshal).Pointer()).FileLine(0)
	constants := map[string]bool{}
	for _, name := range []string{"parserc.go", "scannerc.go"} {
		tokens := token.NewFileSet()
		parsed, err := parser.ParseFile(tokens, filepath.Join(filepath.Dir(file), name), nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(parsed, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			// Each function that sets an error takes its text as a string by itself.
			if f, ok := call.Fun.(*ast.Ident); !ok || !strings.HasPrefix(f.Name, "yaml_parser_set_") {
				return true
			}
			for _, x := range call.Args {
				if s, ok := x.(*ast.BasicLit); ok && s.Kind == token.STRING {
					text, err := strconv.Unquote(s.Value)
					if err != nil {
						t.Fatal(err)
					}
					constants[text] = true
				}
			}
			return true
		})
	}
	given := map[string]bool{}
	for _, text := range []string{
		"%TAG !a! b\n{a: 1}\n", "- a\nb: 1\n", "a: 1\nb: 2\n- c\n", "a: [1, 2\nb: 3\n", "a: {b: 1 d: 3}\n", "a: ]\n", "a: !x!y 3\n",
		"%YAML 1.1\n%YAML 1.1\n---\na: 1\n", "%TAG !a! b\n%TAG !a! c\n---\na: 1\n",
		"b: c: d\n", "a: ? b\n", "a: - b\n", "a: @b\n", "a: 1\nb\nc: 1\n", "a: \"b\n", "a: \"b\n--- c\"\n", "a: \"\\q\"\n", "a: \"\\xzz\"\n", "a: \"\\ud800\"\n",
		"a:\n  b\n\tc\n", "a: |\n\tb\n", "a: |0\n  b\n", "a: |x\n", "a: &\n", "%FOO x\n---\na: 1\n", "% x\n---\na: 1\n", "%FO! x\n---\na: 1\n",
		"%YAML\n---\na: 1\n", "%TAG !a!b c\n---\na: 1\n", "a: !<x>y 1\n", "%TAG a b\n---\na: 1\n", "a: !<x 1\n", "a: !<> 1\n",
		"a: !<%zz> 1\n", "a: !<%ff> 1\n", "a: !<%c3%41> 1\n",
	} {
		_, err := decode(newDecoder([]byte(text)))
		if err == nil {
			t.Errorf("%q: no error", text)
			continue
		}
		message := errorLine.ReplaceAllString(strings.TrimPrefix(err.Error(), "yaml: "), "")
		if given[message] = true; !libraryMessages[message] {
			t.Errorf("%q: %q is not listed", text, message)
		}
	}
	for message := range libraryMessages {
		if !constants[message] || !given[message] {
			t.Errorf("%q: a constant of the library %t, given by a text %t", message, constants[message], given[message])
		}
	}
	for message := range unfinished {
		if !libraryMessages[message] {
			t.Errorf("%q is not listed", message)
		}
	}
	// A message that has a text in it is no constant.
	if constants["unknown anchor '%s' referenced"] || len(constants) < len(libraryMessages) {
		t.Errorf("%d constants", len(constants))
	}
}

// TestRootWording: a root that is not a map is refused in the schema's own words.
func TestRootWording(t *testing.T) {
	schema, err := structure.Definition()
	if err != nil {
		t.Fatal(err)
	}
	for text, value := range map[string]any{
		`[1]`: []any{json.Number("1")}, `"a"`: "a", `true`: true, `0.1`: json.Number("0.1"),
	} {
		report := schema.Diagnose(value, structure.Given{})
		if report.Len() != 1 {
			t.Fatalf("%s: %d findings", text, report.Len())
		}
		want := report.Advise(0)
		for _, form := range []string{text, "# YAML\n" + text} {
			res, found := Read("", []byte(form))
			if len(found) != 1 || found[0].Code != want.Code || found[0].Message != want.Message || found[0].Hint != want.Hint || res.Version != VersionUnknown {
				t.Errorf("%q: %+v, want %+v", form, found, want)
			}
		}
	}
}

// TestFailureWithoutPlaces gives the lookup decoders whose fields are not those of
// the library: missing, of another kind, nil, or outside the text. It must return
// nothing at all, since half of it would put a wrong place in the message.
func TestFailureWithoutPlaces(t *testing.T) {
	type mark struct{ index, line, column int }
	type inner struct {
		error                      int
		problem_mark, context_mark mark
		context                    string
	}
	type parser struct{ parser inner }
	type decoder struct{ parser *parser }
	at := mark{0, 1, 3}
	r := &reading{text: newText([]byte("a: 1\nb: c: d\n"))}
	if got, want := r.failure(&decoder{&parser{inner{4, at, mark{}, "while"}}}), (failure{Position{2, 4}, Position{1, 1}, "while"}); got != want {
		t.Fatalf("with every field: %+v, want %+v", got, want)
	}

	type long struct{ line, column int64 }
	type embedded struct{ *parser }
	type withoutEvent struct {
		parser struct{ parser struct{ error int } }
	}
	type event struct{ start_mark mark }
	type badEvent struct {
		parser struct {
			parser struct{ error int }
			event  *event
		}
	}
	for name, library := range map[string]any{
		"nothing":                nil,
		"no struct":              7,
		"no fields":              struct{}{},
		"a nil decoder":          (*decoder)(nil),
		"a nil parser":           &decoder{},
		"a nil embedded one":     embedded{},
		"parser of another kind": struct{ parser string }{"x"},
		"no error": struct {
			parser struct {
				parser struct {
					problem_mark, context_mark mark
					context                    string
				}
			}
		}{},
		"error of another kind": struct {
			parser struct{ parser struct{ error string } }
		}{},
		"no marks": struct {
			parser struct{ parser struct{ error int } }
		}{struct{ parser struct{ error int } }{struct{ error int }{4}}},
		"an interface": struct{ parser any }{&parser{}},
		"no context mark": struct {
			parser struct{ parser oneMark }
		}{struct{ parser oneMark }{oneMark{error: 4}}},
		"marks of another kind": struct {
			parser struct {
				parser struct {
					problem_mark, context_mark long
					context                    string
					error                      int
				}
			}
		}{struct {
			parser struct {
				problem_mark, context_mark long
				context                    string
				error                      int
			}
		}{struct {
			problem_mark, context_mark long
			context                    string
			error                      int
		}{error: 4}}},
		"context of another kind": struct {
			parser struct{ parser wrongContext }
		}{struct{ parser wrongContext }{wrongContext{error: 4}}},
		"no event":           withoutEvent{},
		"a nil event":        badEvent{},
		"a line before 0":    &decoder{&parser{inner{4, mark{0, -1, 0}, at, "while"}}},
		"a column before 0":  &decoder{&parser{inner{4, at, mark{0, 0, -9}, "while"}}},
		"a line far outside": &decoder{&parser{inner{4, mark{0, math.MaxInt, math.MaxInt}, at, "while"}}},
	} {
		if got := r.failure(library); got != (failure{}) {
			t.Errorf("%s: %+v", name, got)
		}
	}

	// The words that need a place are left out with it.
	for _, message := range []string{"did not find expected key", "found unexpected end of stream"} {
		r := &reading{text: newText([]byte("a: 1\n"))}
		r.syntax(&documents{}, errors.New("yaml: line 3: "+message))
		if f := r.found[0]; f.Line != 0 || f.Column != 0 || f.Message != "the file is not valid YAML: "+message {
			t.Errorf("%+v", f)
		}
	}
}

// wrongContext is a parser whose marks are right and whose context is not a text.
type wrongContext struct {
	problem_mark, context_mark struct{ line, column int }
	context                    []byte
	error                      int
}

// oneMark is a parser that lacks the mark of where its context begins.
type oneMark struct {
	problem_mark struct{ line, column int }
	context      string
	error        int
}

// TestKeySpellings holds each way to write a key that may look like the merge key
// to what it does. It merges when it is << without quotes and without a tag, with an
// anchor or not; any other spelling without a tag is the name of a member; and a tag
// is reported once, at the key, whatever it is and whatever it stands before.
func TestKeySpellings(t *testing.T) {
	const before = "base: &base {p: 1}\ntext: &text <<\nm: "
	merged, literal := map[string]any{"p": json.Number("1")}, map[string]any{"<<": map[string]any{"p": json.Number("1")}}
	for key, want := range map[string]any{
		"<<":                  merged,
		"&a <<":               merged,
		"? <<\n  ":            merged,
		"? &a <<\n  ":         merged,
		`"<<"`:                literal,
		"'<<'":                literal,
		`&a "<<"`:             literal,
		`"\x3c<"`:             literal,
		"? |-\n    <<\n  ":    literal,
		"? >-\n    <<\n  ":    literal,
		"*text ":              literal,
		"? *text\n  ":         literal,
		"? |\n    <<\n  ":     map[string]any{"<<\n": literal["<<"]},
		"<<<":                 map[string]any{"<<<": literal["<<"]},
		"? &a |-\n    <<\n  ": literal,
	} {
		text := before + "\n  " + key + ": *base\n"
		res, found := Read("", []byte(text))
		check(t, []byte(text), res, found)
		if len(found) > 0 || !reflect.DeepEqual(res.Tree.(map[string]any)["m"], want) {
			t.Errorf("%q: %v, %v; want %v", key, res.Tree, found, want)
		}
	}

	for _, tag := range []string{"!", "!<!>", "!x", "!!str", "!!merge", "!!null", "!!map", "!<tag:yaml.org,2002:merge>", "!<tag:yaml.org,2002:str>"} {
		for key, name := range map[string]string{
			"TAG <<": "<<", `TAG "<<"`: "<<", "TAG '<<'": "<<", "TAG ignored": "ignored", "TAG base": "base", "TAG 1": "1", "TAG": "",
			"&a TAG <<": "<<", "TAG &a <<": "<<", "&a TAG x": "x", "? TAG <<\n  ": "<<", "? TAG |-\n    <<\n  ": "<<", "? &a TAG |-\n    x\n  ": "x",
		} {
			key = strings.ReplaceAll(key, "TAG", tag)
			shown := "/m/" + name
			if strings.Contains(key, "&a") { // the text of an anchor is not shown
				shown = "/m"
			}
			at, colon := Position{4, 3}, " : "
			if key[0] == '?' {
				at.Column, colon = 5, ": "
			}
			for value, more := range map[string]int{"*base": 0, "{p: 1}": 0, "[*base]": 0, "010": 1} {
				text := before + "\n  " + key + colon + value + "\n"
				_, found := Read("", []byte(text))
				if len(found) != 1+more || !aboutTag(found[0]) || found[0].Pointer != shown || (Position{found[0].Line, found[0].Column}) != at {
					t.Errorf("%q: %+v", text, found)
				}
			}
			// With a merge key that is right, it is no second one.
			text := before + "\n  <<: *base\n  " + key + colon + "*base\n"
			if _, found := Read("", []byte(text)); len(found) != 1 || !aboutTag(found[0]) || found[0].Line != 5 {
				t.Errorf("%q: %+v", text, found)
			}
		}
	}
}

// TestSecondMergeKey: a map has one merge key. A second one is refused, and what is
// written in it is looked at all the same, as in any member that is not taken. What
// it refers to is looked at where it is written, and there only.
func TestSecondMergeKey(t *testing.T) {
	type fault struct {
		code    diag.Code
		pointer string
		at      Position
	}
	second := fault{diag.DefinitionDuplicateKey, "/m/<<", Position{4, 3}}
	for value, want := range map[string][]fault{
		"{y: 1}":           nil,
		"*a":               nil,
		"{x: 010}":         {{diag.DefinitionUnsupportedValue, "/m/x", Position{4, 8}}},
		"{y: 010}":         {{diag.DefinitionUnsupportedValue, "/m/y", Position{4, 8}}},
		"[*a, {y: [010]}]": {{diag.DefinitionUnsupportedValue, "/m/y/0", Position{4, 17}}},
		"{!!str y: 1}":     {{diag.DefinitionUnsupportedValue, "/m/y", Position{4, 8}}},
		"{1: 1}":           {{diag.DefinitionKeyNotString, "/m/1", Position{4, 8}}},
		"!!map {y: 1}":     {{diag.DefinitionUnsupportedValue, "/m/<<", Position{4, 3}}},
		"text":             {{diag.DefinitionMergeInvalid, "/m/<<", Position{4, 3}}},
		"[*a, *m]":         {{diag.DefinitionAliasCycle, "/m/<<", Position{4, 12}}},
		"{<<: *a, <<: *a}": {{diag.DefinitionDuplicateKey, "/m/<<", Position{4, 16}}},
	} {
		text := "a: &a {x: 1}\nm: &m\n  <<: *a\n  <<: " + value + "\n"
		r := &reading{}
		r.read([]byte(text))
		var got []fault
		for i, d := range r.found {
			for _, code := range diag.Codes() {
				if code.String() == d.Code {
					got = append(got, fault{code, r.exact[i], Position{d.Line, d.Column}})
				}
			}
		}
		want = append([]fault{second}, want...)
		slices.SortFunc(got, func(a, b fault) int { return a.at.Column - b.at.Column })
		slices.SortFunc(want, func(a, b fault) int { return a.at.Column - b.at.Column })
		for _, f := range want {
			if !slices.Contains(got, f) {
				t.Errorf("%q: no %v in %+v", text, f, r.found)
			}
		}
		if len(got) != len(want) {
			t.Errorf("%q: %+v, want %v", text, r.found, want)
		}
	}
	text := "a: &a {x: 1}\nb: &b {q: 010}\nm:\n  <<: *a\n  <<: *b\n"
	if _, found := Read("", []byte(text)); len(found) != 2 || found[0].Pointer != "/b" || found[1].Code != diag.DefinitionDuplicateKey.String() {
		t.Errorf("%q: %+v", text, found)
	}
}

// TestAliasesAsKeys: a finding about a key that is an alias stands at the alias, since
// the text it stands for may be right in its other uses. Quotes at that text would
// change them, so the hint tells no edit. What it says of a key is right: one written
// as a string in place of the alias is read.
func TestAliasesAsKeys(t *testing.T) {
	const text = "port: &port 80\nports:\n  *port : web\n"
	_, found := Read("", []byte(text))
	if len(found) != 1 || found[0].Code != diag.DefinitionKeyNotString.String() || (Position{found[0].Line, found[0].Column}) != (Position{3, 3}) || found[0].Hint != keyRule+"; "+display.EditReachesFurther {
		t.Fatalf("%+v", found)
	}
	res, found := Read("", []byte(strings.Replace(text, "*port", `"80"`, 1)))
	if want := map[string]any{"port": json.Number("80"), "ports": map[string]any{"80": "web"}}; len(found) > 0 || !reflect.DeepEqual(res.Tree, want) {
		t.Errorf("after the edit: %v, %+v", res.Tree, found)
	}
	// Without an alias the quotes are put where the finding stands.
	_, found = Read("", []byte("ports:\n  80: web\n"))
	if len(found) != 1 || (Position{found[0].Line, found[0].Column}) != (Position{2, 3}) || found[0].Hint != `put it in quotes: "80"` {
		t.Errorf("%+v", found)
	}
	// A tag has to go from the text, so every finding about it stands there.
	_, found = Read("", []byte("text: &text !!merge x\nm: {*text : {p: 1}}\n"))
	if len(found) != 2 || !aboutTag(found[0]) || !aboutTag(found[1]) || found[0].Pointer != "/text" || found[1].Pointer != "/m" || (Position{found[1].Line, found[1].Column}) != (Position{1, 7}) {
		t.Errorf("%+v", found)
	}
}

func aboutTag(d diag.Diagnostic) bool {
	return d.Code == diag.DefinitionUnsupportedValue.String() && strings.Contains(d.Message, "YAML tag")
}

// TestTagsInMerges: a tag on what a merge key takes in is reported as a tag, before
// anything is made of what stands behind it.
func TestTagsInMerges(t *testing.T) {
	for _, tag := range []string{"!", "!x", "!!map", "!!seq", "!!merge", "!!str", "!<tag:yaml.org,2002:map>"} {
		for text, want := range map[string][]Position{
			"m: {<<: TAG {p: 1}}\n":                       {{1, 5}},
			"m: {<<: TAG {p: 010}}\n":                     {{1, 5}},
			"m: {<<: TAG [{p: 1}]}\n":                     {{1, 5}},
			"m: {<<: TAG text}\n":                         {{1, 5}},
			"m: {<<: &a TAG {p: 1}}\n":                    {{1, 5}},
			"m:\n  <<: TAG\n    p: 1\n":                   {{2, 3}},
			"m: {<<: [{q: 1}, TAG {p: 1}]}\n":             {{1, 18}},
			"m: {<<: [TAG [], &a TAG {p: 1}]}\n":          {{1, 10}, {1, 13 + len("TAG")}},
			"m: {<<: [TAG x]}\n":                          {{1, 10}},
			"a: &a TAG {p: 1}\nm: {<<: *a}\n":             {{1, 1}, {1, 4}},
			"a: &a TAG [{p: 1}]\nm: {<<: *a}\n":           {{1, 1}, {1, 4}},
			"a: &a TAG {p: 1}\nm: {<<: [*a, {q: 1}]}\n":   {{1, 1}, {1, 4}},
			"a: &a [TAG {p: 1}]\nm: {<<: *a}\n":           {{1, 8}, {1, 8}},
			"m: {<<: {TAG p: 1}}\n":                       {{1, 10}},
			"m: {<<: {p: TAG 1}, p: 2}\n":                 {{1, 10}},
			"m: {<<: {TAG <<: {p: 1}}}\n":                 {{1, 10}},
			"a: &a {p: 1}\nm: {<<: {TAG <<: *a, p: 1}}\n": {{2, 10}},
		} {
			if strings.Contains(text, "[TAG [], &a") { // the second tag stands further on after a longer first
				want = []Position{{1, 10}, {1, 10 + len(tag) + len(" [], ")}}
			}
			text = strings.ReplaceAll(text, "TAG", tag)
			_, found := Read("", []byte(text))
			var got []Position
			for _, d := range found {
				if aboutTag(d) {
					got = append(got, Position{d.Line, d.Column})
				}
			}
			if len(got) != len(found) || !reflect.DeepEqual(got, want) {
				t.Errorf("%q: %+v, want %v", text, found, want)
			}
		}
	}
}

// TestTagAnywhere writes a tag before every node of every YAML file that is read,
// and requires that none of these texts is read. As long as the text is still YAML,
// one finding is about the tag, and stands at the node or at the key that
// introduces it.
func TestTagAnywhere(t *testing.T) {
	t.Parallel()
	texts := map[string]string{
		"merges and aliases": "a: &a {p: 1, q: &q [x, *n]}\nb: &b\n  <<: *a\n  r: *q\nc:\n  <<: [*a, *b, {s: 1, p: 2}]\n  t: {<<: {u: }}\n  \"<<\": *q\n  &k key: 1\nd: {*k : 1, ? |-\n   <<\n : 2}\n",
	}
	texts["merges and aliases"] = "n: &n 5\n" + strings.Replace(texts["merges and aliases"], "d: {*k : 1, ? |-\n   <<\n : 2}\n", "d:\n  *k : 1\n  ? |-\n    <<\n  : 2\n", 1)
	for name, data := range fixtures(t) {
		if filepath.Ext(name) != ".yaml" {
			continue
		}
		if _, found := Read("", data); len(found) == 0 {
			texts[name] = string(data)
		}
	}
	tried, valid := 0, 0
	for name, original := range texts {
		original = strings.TrimPrefix(original, byteOrderMark)
		if res, found := Read("", []byte(original)); res.Tree == nil {
			t.Fatalf("%s: %v", name, found)
		}
		var document yaml.Node
		if err := yaml.Unmarshal([]byte(original), &document); err != nil {
			t.Fatal(name, err)
		}
		lines := newText([]byte(original))
		var write func(n, key *yaml.Node)
		write = func(n, key *yaml.Node) {
			offset := lines.offset(n.Line, n.Column)
			space := ""
			if offset > 0 && original[offset-1] == ':' { // a value left empty stands right after its key
				space = " "
			}
			for _, tag := range []string{"!!str ", "!!merge ", "!x ", "! ", "!<tag:yaml.org,2002:merge> "} {
				text := []byte(original[:offset] + space + tag + original[offset:])
				res, found := Read("", text)
				tried++
				if res.Tree != nil || len(found) == 0 {
					t.Errorf("%s: read with %sat %d:%d", name, tag, n.Line, n.Column)
					continue
				}
				if yaml.Unmarshal(text, new(yaml.Node)) != nil {
					continue
				}
				valid++
				at := []Position{lines.position(offset), lines.position(lines.offset(key.Line, key.Column))}
				if !slices.ContainsFunc(found, func(d diag.Diagnostic) bool {
					return aboutTag(d) && slices.Contains(at, Position{d.Line, d.Column})
				}) {
					t.Errorf("%s: with %sat %d:%d: %+v", name, tag, n.Line, n.Column, found)
				}
			}
			for i, c := range n.Content {
				if n.Kind == yaml.MappingNode && i%2 == 1 {
					write(c, n.Content[i-1])
				} else {
					write(c, c)
				}
			}
		}
		write(document.Content[0], document.Content[0])
	}
	t.Logf("%d texts from %d, of which %d are YAML", tried, len(texts), valid)
	if valid < 1000 {
		t.Errorf("only %d texts with a tag were YAML", valid)
	}
}
