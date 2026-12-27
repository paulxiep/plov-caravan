package load

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"

	"github.com/paulxiep/caravan/definition"
	"github.com/paulxiep/caravan/internal/diag"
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
// key the format does not have, before the format's own keys are, and are told
// whether the key is plain, see Places.Plain.
//
// A text that states no version comes back with its tree and places, no
// definition and no finding: it may be a definition from before the format had a
// version, and what is said of it is the caller's to decide.
//
// The findings are sorted, and there are at most maxFindings of them.
func Definition(name string, data []byte, hints ...structure.KeyHint) (Loaded, diag.Diagnostics) {
	read, found := Read(name, data)
	if len(found) > 0 || read.Version != VersionCurrent {
		return Loaded{Result: read}, found
	}
	schema, err := structure.Definition()
	if err != nil {
		return refused(read), ourFault(name, err)
	}
	report := schema.Diagnose(read.Tree, structure.Given{KeyHints: hints, Plain: read.Places.Plain})
	if report.Len() > 0 {
		return refused(read), read.advised(name, report)
	}
	return typed(name, read)
}

// advised returns the first maxFindings of what the schema refuses, in the order
// of diag.Diagnostics.Sort, with their hints. A text can have many times more
// faults than that, and a hint costs far more than a finding. No hint has a part
// in the order, so hints are made only for the findings that are kept.
func (r Result) advised(name string, report *structure.Report) diag.Diagnostics {
	type numbered struct {
		diag.Diagnostic
		number int // in the report
	}
	var kept []numbered
	for i := range report.Len() {
		f := report.Finding(i)
		at := r.position(f.Pointer, f.OnKey)
		f.File, f.Line, f.Column = name, at.Line, at.Column
		kept = append(kept, numbered{f.Diagnostic, i})
		// Far more than are kept need not be held at one time either.
		if len(kept) < 2*maxFindings && i < report.Len()-1 {
			continue
		}
		slices.SortStableFunc(kept, func(a, b numbered) int {
			return cmp.Or(cmp.Compare(a.Line, b.Line), cmp.Compare(a.Column, b.Column),
				cmp.Compare(a.Code, b.Code), cmp.Compare(a.Message, b.Message))
		})
		kept = kept[:min(len(kept), maxFindings)]
	}
	var found diag.Diagnostics
	for _, k := range kept {
		f := report.Advise(k.number)
		k.Hint = told(f.Withheld, f.Hint, f.Hint)
		found = append(found, k.Diagnostic)
	}
	return found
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
		return refused(read), ourFault(name, err)
	}
	digest, err := Digest(d)
	if err != nil {
		return refused(read), ourFault(name, err)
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

// positions returns the table a definition carries: one position for each
// pointer, which is Place.Value. The schema has accepted every key by now, so
// what is still to be found is about values and about members they lack, and that
// is where such a finding stands.
//
// All these pointers together are bounded: reading refuses a text whose pointers
// come to more than maxPointers, since the schema sets no limit to some names. The
// same bound holds for the pointers of what the schema refuses.
func positions(name string, places Places) map[string]definition.Position {
	table := map[string]definition.Position{}
	for pointer, place := range places.All() {
		table[pointer] = definition.Position{File: name, Line: place.Value.Line, Column: place.Value.Column}
	}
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

// ourFault reports what can only be a defect of Caravan's: a schema that does not
// compile, or a definition the schema accepts and the types do not.
func ourFault(name string, err error) diag.Diagnostics {
	d := diag.New(diag.DefinitionInternal, "Caravan failed to load the definition, which is a fault in Caravan and not in the file: "+err.Error())
	d.File, d.Hint = name, reportIt
	return diag.Diagnostics{d}
}
