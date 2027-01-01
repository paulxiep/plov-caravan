package load

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"reflect"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/paulxiep/caravan/internal/diag"
)

// decoder is what is used of the YAML library's Decoder.
type decoder interface{ Decode(v any) error }

// newDecoder returns the library's decoder. A test puts one that fails in its
// place, and must not be a parallel one, since others read with it.
var newDecoder = func(data []byte) decoder { return yaml.NewDecoder(bytes.NewReader(data)) }

func (r *reading) readYAML() (any, *node, bool) {
	if at, message, hint, found := r.text.unreadable(); found {
		r.stopText(diag.DefinitionSyntax, r.text.position(at), message, hint)
		return nil, nil, false
	}
	if at, version, found := r.text.otherYAML(); found {
		r.stopText(diag.DefinitionSyntax, r.text.position(at), "a %YAML line may only say 1.1, and this one says "+clip(version), "a file needs no %YAML line, and the only one that is read is %YAML 1.1")
		return nil, nil, false
	}
	if at, found := afterJSON(r.text.data); found {
		r.moreText(r.text.position(at))
		return nil, nil, false
	}
	return r.readDocuments(newDecoder(r.text.data))
}

// readDocuments reads the one document of a text, and requires its end after it.
func (r *reading) readDocuments(documents decoder) (any, *node, bool) {
	document, err := decode(documents)
	switch {
	case errors.Is(err, io.EOF) || err == nil && len(document.Content) == 0:
		r.empty()
		return nil, nil, false
	case err != nil:
		r.syntax(documents, err)
		return nil, nil, false
	}
	root := document.Content[0]
	y := r.newYAMLReader(root)

	// The library returns the first document and says nothing of what follows.
	second, err := decode(documents)
	switch {
	case err == nil:
		r.moreDocuments(root, r.position(second))
	case errors.As(err, new(*libraryFailure)):
		r.syntax(documents, err)
		return nil, nil, false
	case !errors.Is(err, io.EOF):
		r.moreDocuments(root, r.afterDocument(root, documents))
	}
	if len(r.found) > 0 {
		// The definition may be the other document, so this one is not read as one,
		// whatever it holds: nothing is said of what is in it, or of its version.
		return nil, nil, false
	}
	switch root.Kind {
	case yaml.MappingNode:
		return y.value(root, r.position(root), 1)
	case yaml.SequenceNode:
		r.refuseRoot([]any{}, r.position(root))
	default:
		s := y.scalar(root)
		v := s.value
		if s.no != (refusal{}) {
			v = s.no // a value that has no other name
		}
		r.refuseRoot(v, r.position(root))
	}
	return nil, nil, false
}

// libraryFailure is a panic raised by the YAML library.
type libraryFailure struct{ cause any }

func (e *libraryFailure) Error() string { return fmt.Sprint(e.cause) }

// decode reads the next document. The library raises a panic of its own for a
// state it takes to be impossible, and a text must not end the program.
func decode(documents decoder) (document *yaml.Node, err error) {
	defer func() {
		if p := recover(); p != nil {
			document, err = nil, &libraryFailure{p}
		}
	}()
	document = &yaml.Node{}
	return document, documents.Decode(document)
}

func (r *reading) position(n *yaml.Node) Position {
	return r.text.position(r.text.offset(n.Line, n.Column))
}

// oneDocument is the hint for every text of more than one document. Which of them
// the author wants is not known, so it names none and says nothing of the others.
const oneDocument = "keep the definition you want to use in this file as a single document"

// moreDocuments reports what follows the first document, which goes on at a
// position. Where nothing is written in the first one, the finding stands at the line
// that ends the empty document, and says so.
func (r *reading) moreDocuments(first *yaml.Node, at Position) {
	if first.Kind == yaml.ScalarNode && first.Value == "" && first.Style == 0 && first.Anchor == "" {
		// An empty document begins with a line "---", or the library refuses it.
		begun := false
		for _, start := range r.text.lines {
			line := r.text.data[start:]
			if begun && marker(line) {
				mark := strconv.Quote(string(line[:len("---")]))
				r.report(diag.DefinitionMultipleDocuments, r.text.position(start),
					"this "+mark+" ends a document that holds nothing, and the file goes on after it", oneDocument)
				return
			}
			begun = begun || marker(line)
		}
	}
	r.moreText(at)
}

func (r *reading) moreText(at Position) {
	r.report(diag.DefinitionMultipleDocuments, at, "the file goes on after the end of its one document", oneDocument)
}

// syntax reports an error of the YAML library, in its own words where they are among
// libraryMessages. A panic of the library is no error of the text, and is reported as a
// failure, without what the library says of it.
func (r *reading) syntax(documents decoder, err error) {
	if errors.As(err, new(*libraryFailure)) {
		r.stopText(diag.DefinitionInternal, Position{}, "the library Caravan reads YAML with failed, which is not a fault of the file", reportIt)
		return
	}
	message := errorLine.ReplaceAllString(strings.TrimPrefix(err.Error(), "yaml: "), "")
	at := r.failure(documents)
	hint := ""
	switch {
	case strings.HasPrefix(message, "exceeded max depth"):
		// Without a tree nothing says which part an anchor or a merge key is near.
		r.stopText(diag.DefinitionTooDeep, at.place, tooDeep, told(bytes.ContainsAny(r.text.data, "&*<"), fewerLevels, levelsRule))
		return
	case strings.HasPrefix(message, "unknown anchor "):
		// The library names the alias. A text that begins with * may be a password.
		message = "an alias stands here for an anchor that the file does not have before it"
		hint = told(true, "", "an alias stands for a value earlier in the file that has & and the same name before it")
	case !libraryMessages[message]:
		message = ""
	case at == failure{}: // the library no longer has the places
	case unfinished[message]:
		at.place = at.start
		message += " in what begins here"
	case around[at.during] != "" && at.start.Line != at.place.Line:
		message += fmt.Sprintf(", in the %s that begins on line %d", around[at.during], at.start.Line)
	}
	what := "the file is not valid YAML"
	if looksLikeJSON(r.text.data) {
		what = "the file is neither well-formed JSON nor YAML"
	}
	if message != "" {
		what += ": " + message
	}
	r.stopText(diag.DefinitionSyntax, at.place, what, hint)
}

// libraryMessages are the errors of the YAML library that are passed on. Each is a
// constant in its source, so none can have a part of the text in it. Of any other error
// only that the file is not valid is said: what the library puts in its messages is not
// for this package to rely on, and a text can hold a password.
var libraryMessages = map[string]bool{
	// Of its parser.
	"did not find expected <document start>": true,
	"did not find expected '-' indicator":    true,
	"did not find expected key":              true,
	"did not find expected ',' or ']'":       true,
	"did not find expected ',' or '}'":       true,
	"did not find expected node content":     true,
	"found undefined tag handle":             true,
	"found duplicate %YAML directive":        true,
	"found duplicate %TAG directive":         true,
	// Of its scanner.
	"mapping values are not allowed in this context":               true,
	"mapping keys are not allowed in this context":                 true,
	"block sequence entries are not allowed in this context":       true,
	"found character that cannot start any token":                  true,
	"could not find expected ':'":                                  true,
	"found unexpected end of stream":                               true,
	"found unexpected document indicator":                          true,
	"found unknown escape character":                               true,
	"did not find expected hexdecimal number":                      true,
	"found invalid Unicode character escape code":                  true,
	"found a tab character that violates indentation":              true,
	"found a tab character where an indentation space is expected": true,
	"found an indentation indicator equal to 0":                    true,
	"did not find expected comment or line break":                  true,
	"did not find expected alphabetic or numeric character":        true,
	"found unknown directive name":                                 true,
	"could not find expected directive name":                       true,
	"found unexpected non-alphabetical character":                  true,
	"did not find expected version number":                         true,
	"did not find expected whitespace":                             true,
	"did not find expected whitespace or line break":               true,
	"did not find expected '!'":                                    true,
	"did not find the expected '>'":                                true,
	"did not find expected tag URI":                                true,
	"did not find URI escaped octet":                               true,
	"found an incorrect leading UTF-8 octet":                       true,
	"found an incorrect trailing UTF-8 octet":                      true,
}

// errorLine is the line in a message of the library. It is not used, see failure.
var errorLine = regexp.MustCompile(`^line [0-9]+: `)

// unfinished are the library's messages for something whose end it did not find.
// It notices that where something else begins, or at the end of the file.
var unfinished = map[string]bool{
	"found unexpected end of stream":      true,
	"found unexpected document indicator": true,
	"could not find expected ':'":         true,
}

// around names the list or map the library was reading, by its own word for it.
var around = map[string]string{
	"while parsing a block mapping":    "map",
	"while parsing a flow mapping":     "map",
	"while parsing a block collection": "list",
	"while parsing a flow sequence":    "list",
}

// failure is what the YAML library's parser keeps of an error. The zero failure
// says that it could not be read.
type failure struct {
	place  Position // where it stopped
	start  Position // where what it was reading begins
	during string   // what it was reading
}

// failure returns where the library found an error, given its decoder.
//
// The library's message has at most a line, and often another one than that of
// the fault. Its parser has both places exactly, but in fields the library does
// not export: the marks problem_mark and context_mark, the text context, the
// number error, and the mark at which the last event starts. They are read here by
// name through reflection, and nothing is written. If any that is needed is not
// there, or is of another kind, all are left alone: the finding then has no position,
// and the library's message without the "line N: " it may begin with. For many
// errors that is not the line of the fault, and an author would look there first.
func (r *reading) failure(library any) failure {
	v := reflect.ValueOf(library)
	kind := part(v, reflect.Int, "parser", "parser", "error")
	if !kind.IsValid() {
		return failure{}
	}
	if kind.Int() == 0 {
		// An alias of an unknown anchor is no error to the parser. It is the
		// event at which reading stopped.
		at, _ := r.mark(v, "parser", "event", "start_mark")
		return failure{place: at, start: at}
	}
	place, hasPlace := r.mark(v, "parser", "parser", "problem_mark")
	start, hasStart := r.mark(v, "parser", "parser", "context_mark")
	during := part(v, reflect.String, "parser", "parser", "context")
	if !hasPlace || !hasStart || !during.IsValid() {
		return failure{}
	}
	return failure{place, start, during.String()}
}

// part follows the names of fields from a struct, or a pointer to one, and returns
// the last field. It returns the zero Value when a field is not there, a pointer
// on the way is nil, or the last field is not of the kind.
func part(v reflect.Value, kind reflect.Kind, path ...string) reflect.Value {
	for _, name := range path {
		if v.Kind() == reflect.Pointer {
			v = v.Elem()
		}
		if v.Kind() != reflect.Struct {
			return reflect.Value{}
		}
		f, ok := v.Type().FieldByName(name)
		if !ok || len(f.Index) != 1 { // a field of an embedded struct is not meant
			return reflect.Value{}
		}
		v = v.Field(f.Index[0])
	}
	if !v.IsValid() || v.Kind() != kind {
		return reflect.Value{}
	}
	return v
}

// mark returns the position of a mark of the library, which counts from 0. It
// returns false when there is none, or it is not in the text.
func (r *reading) mark(v reflect.Value, path ...string) (Position, bool) {
	mark := part(v, reflect.Struct, path...)
	line, column := part(mark, reflect.Int, "line"), part(mark, reflect.Int, "column")
	if !line.IsValid() || !column.IsValid() {
		return Position{}, false
	}
	size := int64(len(r.text.data))
	if line.Int() < 0 || line.Int() > size || column.Int() < 0 || column.Int() > size {
		return Position{}, false
	}
	return r.text.position(r.text.offset(int(line.Int())+1, int(column.Int())+1)), true
}

// afterDocument returns the position of what follows the first document, when the
// library could not read it. A line that starts with --- or ... always ends a
// document, so the first one after the root's start is the end. Without one, the
// text follows on the same line, and the library stopped at it.
func (r *reading) afterDocument(root *yaml.Node, documents decoder) Position {
	data := r.text.data
	start := r.text.offset(root.Line, root.Column)
	for _, at := range r.text.lines[min(root.Line, len(r.text.lines))-1:] {
		if at < start || !marker(data[at:]) {
			continue
		}
		for marker(data[at:]) && data[at] == '.' {
			at = skipComments(data, at+len("..."))
		}
		return r.text.position(at)
	}
	return r.failure(documents).place
}

// marker says whether a line is one that ends a document.
func marker(line []byte) bool {
	if !bytes.HasPrefix(line, []byte("---")) && !bytes.HasPrefix(line, []byte("...")) {
		return false
	}
	return len(line) == 3 || strings.IndexByte(" \t\r\n", line[3]) >= 0
}

// otherYAML returns the version of a %YAML line other than 1.1, with the line's
// offset. The library refuses such a file without saying where the line is.
func (t text) otherYAML() (offset int, version string, found bool) {
	for i, start := range t.lines {
		end := len(t.data)
		if i+1 < len(t.lines) {
			end = t.lines[i+1]
		}
		line := bytes.TrimSpace(t.data[start:end])
		if len(line) == 0 || line[0] == '#' {
			continue
		}
		if t.data[start] != '%' {
			break // directives stand before anything else
		}
		if words := bytes.Fields(line); len(words) > 1 && string(words[0]) == "%YAML" && string(words[1]) != "1.1" {
			return start, string(words[1]), true
		}
	}
	return 0, "", false
}
