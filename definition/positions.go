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

// Part is what a file shows of one part of a definition: where it stands, and
// what is known of the text written for it. Code that loads a definition from a
// file fills it; see NewPositions.
type Part struct {
	// Value is where the value stands.
	Value Position
	// Key is where the key of the part is written. A part with no key of its
	// own, an item of a list or the whole definition, has the position of its
	// value here.
	Key Position
	// KeyPlain and ValuePlain say whether an edit of the key, or of the value,
	// as it is written there changes this part and nothing else.
	KeyPlain, ValuePlain bool
	// KeyOwn and ValueOwn say whether the key, or the value where it is a
	// scalar, is itself written there, and not text that is written once and
	// read in more than one place.
	KeyOwn, ValueOwn bool
}

// Positions says where in its file each part of a definition stands, under the
// JSON Pointer of the part, and what the file shows of the text written there.
// It also keeps the digest the definition had when the table was made, since a
// definition changed afterwards no longer matches its file.
//
// The zero value is empty. Positions does not change once made, so copies of a
// definition may share it.
type Positions struct {
	digest string
	parts  map[string]Part
}

// NewPositions returns the positions a table holds, for code that loads a
// definition from a file. The digest is that of the canonical JSON of the
// definition as it was loaded. The table is copied.
func NewPositions(digest string, parts map[string]Part) Positions {
	return Positions{digest: digest, parts: maps.Clone(parts)}
}

// At returns the position of the value a JSON Pointer names, such as
// "/entries/web/path", and whether it is known. The empty pointer names the
// whole definition.
func (p Positions) At(pointer string) (Position, bool) {
	part, ok := p.parts[pointer]
	return part.Value, ok
}

// KeyAt returns the position of the key written for the part a JSON Pointer
// names, and whether it is known. It differs from At where the value is not
// written beside its key. For a part with no key of its own it is the position
// of the value.
func (p Positions) KeyAt(pointer string) (Position, bool) {
	part, ok := p.parts[pointer]
	return part.Key, ok
}

// Plain says whether an edit of what is written for a part changes that part
// and nothing else. With onKey it is asked about the key written at the
// pointer, to rename it or to take its member out, and without it about the
// value there. Text that is written once and read in more than one place is
// not plain, and nor is a part that holds such text. For a pointer the table
// does not hold the answer is no.
func (p Positions) Plain(pointer string, onKey bool) bool {
	part := p.parts[pointer]
	if onKey {
		return part.KeyPlain
	}
	return part.ValuePlain
}

// Own says whether the text written for a part is that part's own: with onKey
// the key written at the pointer, and without it the scalar there. It asks
// less than Plain does: a part that holds shared text further in can still
// have a key of its own. For a pointer the table does not hold the answer is
// no.
func (p Positions) Own(pointer string, onKey bool) bool {
	part := p.parts[pointer]
	if onKey {
		return part.KeyOwn
	}
	return part.ValueOwn
}

// Empty says whether no position is known, as for a definition built in Go.
func (p Positions) Empty() bool { return len(p.parts) == 0 }

// Digest returns the digest of the definition's canonical JSON at the time it
// was loaded. A definition whose digest is another now was changed since, and
// its positions no longer hold.
func (p Positions) Digest() string { return p.digest }
