package load

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"github.com/paulxiep/caravan/definition"
	"github.com/paulxiep/caravan/internal/bound"
	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/display"
	"github.com/paulxiep/caravan/internal/structure"
)

// Loaded is a definition read from a text.
type Loaded struct {
	// Definition is the definition, with its positions. It is nil when the text
	// was refused, and when the text states no version.
	Definition *definition.Definition
	// Result is what was read. When the text was refused it has a version at
	// most, as Read leaves it.
	Result
}

// Definition reads a definition and judges its structure. The name goes into the
// findings and the positions, and may be empty. The hints are asked about each
// key the format does not have, before the format's own keys are. Each is given the tree
// and Places.Plain, and is told whether it may tell an edit, see structure.Asked.
//
// A text that states no version comes back with its tree and places, no
// definition and no finding: it may be a definition from before the format had a
// version, and what is said of it is the caller's to decide.
//
// The findings are sorted, and there are at most maxFindings of them, of which one says
// so where there were more, see bound.Bounded.
func Definition(name string, data []byte, hints ...structure.KeyHint) (Loaded, diag.Diagnostics) {
	read, found := Read(name, data)
	if len(found) > 0 || read.Version != VersionCurrent {
		return Loaded{Result: read}, found
	}
	schema, err := structure.Definition()
	if err != nil {
		return refused(read), OurFault(name, "its schema cannot be used")
	}
	report := schema.Diagnose(read.Tree, structure.Given{KeyHints: hints, Plain: read.Places.Plain, View: display.Written(read.Places.Own)})
	if report.Len() > 0 {
		return refused(read), Advised(name, report, func(pointer string, onKey bool) definition.Position {
			at := read.position(pointer, onKey)
			return definition.Position{Line: at.Line, Column: at.Column}
		})
	}
	return typed(name, read)
}

// Advised returns what the schema refuses, at most maxFindings of it, with positions and
// hints. A text can have many times more faults than that, and a hint costs far more than
// a finding. No hint has a part in which are kept, so hints are made only for those.
//
// A position is looked up by the exact pointer, since the public one may be that of a
// part further out. at returns that of the value at a pointer, or of its key.
func Advised(name string, report *structure.Report, at func(pointer string, onKey bool) definition.Position) diag.Diagnostics {
	var found bound.Bounded
	for i := range report.Len() {
		f := report.Finding(i)
		where := at(f.Exact, f.OnKey)
		f.File, f.Line, f.Column = name, where.Line, where.Column
		found.Add(f.Diagnostic)
	}
	report.Returns(found.Numbers())
	return found.List(name, func(number int, d *diag.Diagnostic) {
		f := report.Advise(number)
		d.Hint = told(f.Withheld, f.Hint, f.Hint)
	})
}

func refused(read Result) Loaded { return Loaded{Result: Result{Version: read.Version}} }

// position returns the position of a finding about a key, or about a value.
func (r Result) position(pointer string, onKey bool) Position {
	place, _ := r.Places.At(pointer)
	if onKey {
		return place.Key
	}
	return place.Value
}

// typed makes the definition from a tree the schema accepts.
func typed(name string, read Result) (Loaded, diag.Diagnostics) {
	d, err := decodeTree(read.Tree)
	if err != nil {
		return refused(read), OurFault(name, "its types do not take what its schema accepts")
	}
	digest, err := Digest(d)
	if err != nil {
		return refused(read), OurFault(name, "no digest of the definition can be made")
	}
	d.Positions = definition.NewPositions(digest, positions(name, read.Places))
	return Loaded{Definition: d, Result: read}, nil
}

// decodeTree decodes a tree into the types. They take a whole number only when it
// is written as one, and the schema takes 1.0 as well.
func decodeTree(tree any) (*definition.Definition, error) {
	data, err := json.Marshal(wholeNumbers(tree))
	if err != nil {
		return nil, err
	}
	d := &definition.Definition{}
	if err := json.Unmarshal(data, d); err != nil {
		return nil, err
	}
	return d, nil
}

// wholeNumbers returns a copy of a tree with each whole number written as one.
func wholeNumbers(v any) any {
	switch v := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, member := range v {
			out[key] = wholeNumbers(member)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = wholeNumbers(item)
		}
		return out
	case json.Number:
		return json.Number(whole(v.String()))
	}
	return v
}

// positions returns the table a definition carries: for each pointer where the part
// and its key stand, and what the text says of an edit and of what may be shown there.
//
// All these pointers together are bounded: reading refuses a text whose pointers
// come to more than maxPointers, since the schema sets no limit to some names. The
// same bound holds for the pointers of what the schema refuses.
func positions(name string, places Places) map[string]definition.Part {
	at := func(p Position) definition.Position {
		return definition.Position{File: name, Line: p.Line, Column: p.Column}
	}
	table := map[string]definition.Part{}
	if places.root == nil {
		return table
	}
	places.root.walk(nil, func(path []string, n *node) bool {
		table[pointer(path)] = definition.Part{
			Value: at(n.Value), Key: at(n.Key),
			KeyPlain: n.plain(true), ValuePlain: n.plain(false),
			KeyOwn: n.own(true), ValueOwn: n.own(false),
		}
		return true
	})
	return table
}

// Digest returns the digest of a definition: the SHA-256, in lowercase
// hexadecimal, of its JSON as encoding/json writes it, which has the members of a
// type in a fixed order and those of a map in the order of their keys. The
// positions are no part of it. A definition whose digest is not the one its
// Positions hold was changed after it was loaded.
func Digest(d *definition.Definition) (string, error) {
	data, err := json.Marshal(d)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

const reportIt = "report it, with the file if you can share it"

// OurFault reports what can only be a defect of Caravan's: a schema that does not
// compile, or a definition the schema accepts and the types do not. It is given words of
// its own for what failed. The error itself can name a key or a value of the file, so it
// is not passed on.
func OurFault(name, failed string) diag.Diagnostics {
	d := diag.New(diag.DefinitionInternal, "Caravan failed to load the definition, which is a fault in Caravan and not in the file: "+failed)
	d.File, d.Hint = name, reportIt
	return diag.Diagnostics{d}
}
