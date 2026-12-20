// Package wagons holds the wagon list: the record that says which wagons a
// code set declares, format build.caravanserai.wagons, published in
// wire/wagons.md with its schema in schema/wagons.json.
//
// The types here are the record's values; Encode writes their one byte form.
// The scan that fills them is not in this package.
package wagons

import "github.com/paulxiep/caravan/internal/diag"

// Format is the record's format identity.
const Format = "build.caravanserai.wagons"

// SchemaVersion is the version of the format this package writes.
const SchemaVersion = "0.1.0"

// Options says what to scan.
type Options struct {
	// Dir is the directory scanned, a path in the file system given to the
	// scan; "" means ".".
	Dir string
	// Exclude names directories, in the same file system, that are not
	// scanned, nor anything below them.
	Exclude []string
}

// List is one record: the wagons declared below Root, and the findings.
type List struct {
	// Root is the directory scanned, as given; "." when none was.
	Root string
	// Excluded are the exclusions that apply within Root, relative to it,
	// sorted; "." when Root itself is excluded.
	Excluded []string
	// Wagons are the rows, sorted by file, line and position in the line.
	Wagons []Wagon
	// Diagnostics are the findings, sorted as diag.Diagnostics.Sort sorts.
	Diagnostics diag.Diagnostics
}

// Wagon is one row: a declaration of a wagon.
type Wagon struct {
	// Interface is the wagon's name.
	Interface string
	// Language is the language of the file: "python", "rust", "typescript",
	// "javascript", "go" or "java".
	Language string
	// File is the file holding the marker, relative to Root.
	File string
	// Line is the line of the marker's first character, from 1.
	Line int
	// Description is the description the marker names, or nil when it names
	// none.
	Description *Description
}

// Description identifies an interface description a row names.
type Description struct {
	// Path is the description's path relative to Root.
	Path string
	// Version is the description's own version, M.n.p.
	Version string
	// Digest is "sha256:" and the SHA-256 of the description's bytes.
	Digest string
}
