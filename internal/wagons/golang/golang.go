// Package golang recognizes the Go source files that caravan-gen-go writes,
// by the rules of wire/wagons.md.
//
// A generated Go file states what it was built from in its leading
// declarations (package, imports, and a blank-identifier marker var), and only
// those are read: the file is not parsed past them, so any other Go file costs
// one search for the generated-code package path.
package golang

import (
	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/wagons/source"
)

// Language returns the recognizer for *.go files, skipping *_test.go and files
// whose base name begins with "_" or ".".
func Language() source.Language {
	return source.Language{
		Name:           "go",
		Extensions:     []string{".go"},
		Except:         []string{"_test.go"},
		ExceptPrefixes: []string{"_", "."},
		Recognize:      recognize,
		ValidName:      noDescription,
	}
}

// noDescription is the language's answer for a name listed without a
// description: a generated Go file always names one, so there is none.
func noDescription(string) bool { return false }

func recognize(data []byte) source.File {
	mention := mentionOf(data)
	if mention < 0 {
		return source.File{}
	}
	lines := source.NewLines(data)
	c, bad := readHead(data)
	switch {
	case bad != nil:
		return alone(source.Malformed(lines.At(bad.at), "Go", bad.reason))
	case c == nil:
		return alone(source.NotGeneratedGo(lines.At(mention), generatedPackage))
	}
	at := lines.At(c.at)
	switch c.fault {
	case faultShape:
		return alone(source.BadForm(at))
	case faultNotLiteral:
		return alone(source.NotLiteral(at, argumentNames[c.arg]))
	case faultEscape:
		return alone(source.BadEscape(at, argumentNames[c.arg]))
	}
	if form := c.values[0]; form != "go" {
		return alone(source.OtherGoForm(at, form))
	}
	desc := c.values[1]
	return source.File{Declarations: []source.Declaration{{
		Role:        c.role,
		Name:        c.values[2],
		Description: &desc,
		Generated:   &source.Generated{Version: c.values[3], Digest: c.values[4]},
		Markers:     []source.Position{at},
	}}}
}

func alone(d diag.Diagnostic) source.File { return source.File{Findings: []diag.Diagnostic{d}} }

// argumentNames are the marker's arguments, in order, as a finding names them.
var argumentNames = [argumentCount]string{"form", "description", "name", "version", "digest"}
