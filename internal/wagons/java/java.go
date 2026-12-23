// Package java recognizes the Java source files that caravan-rpc-generator
// writes, by the rules of wire/wagons.md.
//
// A generated Java file states what it was built from in an annotation on its
// one top-level type, and only the file's head is read: the package
// declaration and the annotation, to its closing parenthesis. The file is not
// parsed past that, so any other Java file costs one search for the generated
// package name.
package java

import (
	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/wagons/source"
)

// Language returns the recognizer for *.java files. Nothing else of the JVM is
// opened: the extension is matched byte for byte, so *.scala, *.kt, *.class and
// archives are never read.
func Language() source.Language {
	return source.Language{
		Name:       "java",
		Extensions: []string{".java"},
		Recognize:  recognize,
		ValidName:  noDescription,
	}
}

// noDescription is the language's answer for a name listed without a
// description: a generated Java file always names one, so there is none.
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
		return alone(source.Malformed(lines.At(bad.at), "Java", bad.reason))
	case c == nil:
		return alone(source.NotGeneratedJava(lines.At(mention), generatedPackage))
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
	if form := c.values[0]; form != "java" {
		return alone(source.OtherJavaForm(at, form))
	}
	desc := c.values[1]
	return source.File{Declarations: []source.Declaration{{
		Role:        c.role,
		Name:        c.values[2],
		Description: &desc,
		Generated:   &source.Generated{Version: c.values[3], Digest: c.values[4], Noun: "file"},
		Markers:     []source.Position{at},
	}}}
}

func alone(d diag.Diagnostic) source.File { return source.File{Findings: []diag.Diagnostic{d}} }

// argumentNames are the marker's arguments, in order, as a finding names them.
var argumentNames = [argumentCount]string{"form", "description", "name", "version", "digest"}
