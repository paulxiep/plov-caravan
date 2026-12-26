package definition

import "maps"

// Position is a place in a file.
type Position struct {
	// File is the name of the file, or empty when the text had none.
	File string
	// Line is the line, from 1.
	Line int
	// Column is the column in the line, from 1, counted in bytes of UTF-8.
	Column int
}

// Positions says where in its file each part of a definition stands: a table
// from a JSON Pointer to a Position. It also keeps the digest the definition
// had when the table was made, since a definition changed afterwards no longer
// matches its file.
//
// The zero value is empty. Positions does not change once made, so copies of a
// definition may share it.
type Positions struct {
	digest string
	table  map[string]Position
}

// NewPositions returns the positions a table holds, for code that loads a
// definition from a file. The digest is that of the canonical JSON of the
// definition as it was loaded. The table is copied.
func NewPositions(digest string, table map[string]Position) Positions {
	return Positions{digest: digest, table: maps.Clone(table)}
}

// At returns the position of the value a JSON Pointer names, such as
// "/entries/web/path", and whether it is known. The empty pointer names the
// whole definition.
func (p Positions) At(pointer string) (Position, bool) {
	at, ok := p.table[pointer]
	return at, ok
}

// Empty says whether no position is known, as for a definition built in Go.
func (p Positions) Empty() bool { return len(p.table) == 0 }

// Digest returns the digest of the definition's canonical JSON at the time it
// was loaded. A definition whose digest is another now was changed since, and
// its positions no longer hold.
func (p Positions) Digest() string { return p.digest }
