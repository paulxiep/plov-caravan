// Package python recognizes the wagon markers of the Python SDK in a source
// file's text, by the rules of wire/wagons.md.
//
// A file is read in four steps, each a pass over the output of the one
// before: tokens (lex.go), statements and their blocks (stmt.go), the scope
// and use of every name with every binding of the file (scope.go), and the
// marker rules (identity.go, marker.go, pin.go, literal.go). No step
// recurses on the input.
package python

import (
	"bytes"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/wagons/source"
)

// Language returns the recognizer of *.py files.
func Language() source.Language {
	return source.Language{Name: "python", Extensions: []string{".py"}, Recognize: recognize, ValidName: validName}
}

// word is the name every spelling of the marker holds, once normalized.
var word = []byte("wagon")

func recognize(data []byte) source.File {
	// In another encoding the bytes are other text, the word wagon included.
	if nm, at := encoding(data); nm != "" && !readAsUTF8(nm) {
		return source.File{Findings: []diag.Diagnostic{source.OtherEncoding(source.NewLines(data).At(at), nm)}}
	}
	if !bytes.Contains(data, word) {
		// wagon may still stand there in another spelling of the same name.
		lx, bad := lex(data, false)
		if bad != nil {
			return malformed(data, bad)
		}
		if !lx.sawWagon {
			return source.File{}
		}
	}
	lx, bad := lex(data, true)
	if bad != nil {
		return malformed(data, bad)
	}
	if !lx.sawWagon {
		return source.File{}
	}
	a := analyze(statements(data, lx))
	r := recognizer{analysis: a, lines: source.NewLines(data), roots: a.identify(),
		p2s: map[int][]marker{}, nameSets: map[string][]int{}, pinSets: map[string]int{},
		constants: map[string]int{}, onlyMarkers: map[int]bool{}}
	return r.run()
}

func malformed(data []byte, bad *failure) source.File {
	at := source.NewLines(data).At(bad.at)
	return source.File{Findings: []diag.Diagnostic{source.Malformed(at, "Python", bad.reason)}}
}

// validName reports whether name is an ASCII identifier. Python normalizes
// identifiers before the SDK sees them, so a name with other characters
// could differ from the one registered.
func validName(name string) bool {
	if name == "" || isDigit(name[0]) {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if !(c == '_' || isDigit(c) || (c|0x20 >= 'a' && c|0x20 <= 'z')) {
			return false
		}
	}
	return true
}
