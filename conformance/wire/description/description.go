// Package description reads Caravan interface descriptions, the format
// wire/interface.md publishes as build.caravanserai.interface 0.1.0.
//
// A reader takes bytes and returns either the description they state or one
// Diagnostic: it does no file discovery, opens no sockets and reads no
// environment, so a wagon lister, a compiler comparing name, version and
// digest across code sets, an SDK's start-up check and the conformance kit
// all call the same code.
//
//	d, err := description.Read(data)
//	if err != nil {
//		diag := err.(*description.Diagnostic) // rule, line, column, expected text
//		...
//	}
//	d.Identity() // "Comments@1.4.0"
//	d.Digest     // "sha256:…", of the bytes as they are
//
// Read checks, in this order, and reports the first fault: the bytes as a
// JSON text (UTF-8, no byte-order mark, one value, no duplicate key, no lone
// surrogate, no equal entries in a sorted list); the byte form (the file is
// compared with the accepted bytes of the same value); the structure (what
// schema/interface.json states, written here as code, with the version
// grammar in full); and the meaning (references, cycles, unused entries,
// names, defaults).
//
// Format rewrites a file whose only faults are in its byte form into the
// accepted bytes. ParseVersion is the version grammar, shared by the reader
// and by the wire server's Step 5.
package description

// Read checks data as an interface description. It returns the description,
// or a nil description and a *Diagnostic naming the first fault.
func Read(data []byte) (*Description, error) {
	root, toks, diag := readText(data, false)
	if diag != nil {
		return nil, diag
	}
	if diag := checkForm(data, toks, root); diag != nil {
		return nil, diag
	}
	canon := canonical(root, roleRoot)
	if out := render(canon); string(out) != string(data) {
		// Step 2 found no departure, so the bytes are the accepted form; a
		// difference here is a fault in this reader, reported, not hidden.
		i := 0
		for i < len(out) && i < len(data) && out[i] == data[i] {
			i++
		}
		// The expected text runs to the end of the accepted line.
		end := i
		for end < len(out) && out[end] != '\n' {
			end++
		}
		if end < len(out) && end == i {
			end++
		}
		return nil, newDiag(data, i, RuleLayout, string(out[i:end]),
			"the file departs from the accepted form here (the format command rewrites the file)")
	}
	b, diag := structure(data, canon)
	if diag != nil {
		return nil, diag
	}
	if diag := meaning(data, b); diag != nil {
		return nil, diag
	}
	b.d.Digest = Digest(data)
	return b.d, nil
}

// Format returns the accepted bytes of a file whose only faults are in its
// byte form: a byte-order mark, line endings, the final LF, indentation and
// layout, string escapes, number spelling, key and list order, the pair
// order, empty members and a void result. Formatting an accepted file
// returns it unchanged. A file wrong in any other way (not a JSON text, a
// duplicate key, wrong structure or meaning) is refused with its *Diagnostic,
// whose position is in data.
func Format(data []byte) ([]byte, error) {
	root, _, diag := readText(data, true)
	if diag != nil {
		return nil, diag
	}
	canon := canonical(root, roleRoot)
	b, diag := structure(data, canon)
	if diag != nil {
		return nil, diag
	}
	if diag := meaning(data, b); diag != nil {
		return nil, diag
	}
	return render(canon), nil
}
