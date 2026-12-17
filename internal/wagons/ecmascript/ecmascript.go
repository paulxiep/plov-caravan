// Package ecmascript recognizes the modules the TypeScript SDK's generator
// writes, in .ts, .js and .mjs files, by the rules of wire/wagons.md.
//
// A generated module states what it was built from in its first two
// statements, and only those are read: the file is not parsed or split into
// tokens past them, so a bundle, a minified file or a file of any other
// content costs one search for the package's name (head.go reads the
// statements, arguments.go the argument list, literal.go the strings).
package ecmascript

import (
	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/wagons/source"
)

// files is what differs between the two languages the recognizer serves.
type files struct {
	name       string // the value of a row's language
	extensions []string
	except     []string
	title      string // the language, for people
	output     string // the output form a module of these files states
	wrongForm  func(source.Position) diag.Diagnostic
}

// TypeScript returns the recognizer of *.ts files, declaration files (*.d.ts)
// excepted.
func TypeScript() source.Language {
	return language(files{"typescript", []string{".ts"}, []string{".d.ts"}, "TypeScript", "ts", source.RenamedModule})
}

// JavaScript returns the recognizer of *.js and *.mjs files.
func JavaScript() source.Language {
	return language(files{"javascript", []string{".js", ".mjs"}, nil, "JavaScript", "js", source.CompiledCopy})
}

func language(f files) source.Language {
	return source.Language{
		Name:       f.name,
		Extensions: f.extensions,
		Except:     f.except,
		Recognize:  func(data []byte) source.File { return f.recognize(data) },
		ValidName:  noDescription,
	}
}

// noDescription is the language's answer for a name listed without a
// description: a generated module always names one, so there is none.
func noDescription(string) bool { return false }

func (f files) recognize(data []byte) source.File {
	mention := mentionOf(data)
	if mention < 0 {
		return source.File{}
	}
	lines := source.NewLines(data)
	c, bad := readHead(data)
	switch {
	case bad != nil:
		return alone(source.Malformed(lines.At(bad.at), f.title, bad.reason))
	case c == nil:
		return alone(source.NotGenerated(lines.At(mention), generatedPackage))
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
	form := c.values[0]
	switch {
	case form != "ts" && form != "js":
		return alone(source.OtherForm(at, form))
	case form != f.output:
		return alone(f.wrongForm(at))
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
