// Package structure judges the structure of a decoded JSON value with a JSON
// Schema: which members it has, their types, and the values a schema can
// describe. Rules that need more than one place of the value, such as a name
// that must refer to something, are not its work.
//
// # Compiling
//
// A schema is compiled from its bytes and from nothing else. The validator's
// own loader opens a local file when a schema refers to one, so Compile gives
// it a loader that refuses every request and keeps a list of them; a schema
// that refers to another document is refused with that list. The meta-schemas
// of JSON Schema are part of the validator and need no loader.
//
// The validator compiles only what a schema uses, so a reference to another
// document in a definition that nothing uses does not reach the loader. The
// tests of package schema refuse such a reference in the published file.
//
// # Failures
//
// Check reports what is wrong, not how the schema is built: a failure below a
// $ref is reported once, at the keyword that failed. The rules are these.
//
//   - Each unknown member and each missing member is a failure of its own. Its
//     pointer is that of the object which holds or lacks the member, and Member
//     names it.
//   - A value of the wrong JSON type is reported for its type only.
//   - Where the value must match exactly one of several alternatives (oneOf),
//     the failures are those of the alternative the value was meant to be: the
//     one of its JSON type or, among several objects, the one whose required
//     member is present. When there is no such alternative, the failure is that
//     of the choice itself. It is an unknown member when the value has a member
//     no alternative knows, a wrong type when no alternative has the value's
//     type, and otherwise a failed oneOf, for a value with none of the required
//     members or with those of several alternatives.
//
// The order is that of the pointers, then of the keywords, the members and the
// schema locations, each compared byte by byte. It does not depend on the order
// in which a map is read.
//
// # Diagnostics
//
// Diagnose turns the failures of a definition into what its author reads, and
// Report.Advise says what to do about one of them. They add to the rules above:
//
//   - An unknown key is reported at the key itself, and a missing one at the
//     object that lacks it.
//   - An unknown key gets the key it was likely meant to be as its hint. If that
//     key is required and missing, the two failures are one problem, reported at
//     the misspelled key, whatever the value there.
//   - A key of a map of names that does not have the form of a name is an invalid
//     name, not an unknown key, and so is a value that is a name.
//   - A hint tells its author to make an edit only if the schema accepts the value
//     after it. Otherwise it says what the place takes.
//   - Where the caller says that an edit of a part would change more than the part,
//     the hint states what the schema asks of it and tells no edit.
//   - A key of a later version, a reserved value and a declined one get a code of
//     their own.
package structure

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/paulxiep/caravan/schema"
)

// Schema is a compiled JSON Schema. It is safe for concurrent use.
type Schema struct {
	compiled *jsonschema.Schema
	doc      any      // the schema as JSON, which Diagnose reads for what a place takes
	members  []string // the names of the members it states
	kinds    []string // of them, those that tell the alternatives of a choice apart
}

// Definition returns the schema of a definition, compiled on the first call.
var Definition = sync.OnceValues(func() (*Schema, error) {
	return Compile(schema.Definition())
})

// Compile compiles a schema given as JSON. It opens no file and no connection.
// A schema that needs another document gives a *LoadRefusedError.
func Compile(schema []byte) (*Schema, error) {
	r := &refuser{}
	s, err := compile(schema, r)
	if len(r.asked) > 0 {
		return nil, &LoadRefusedError{URLs: r.asked}
	}
	return s, err
}

// base is the address a schema is compiled under. It only keeps the validator
// from making one out of the working directory; a schema's $id replaces it.
const base = "mem:///schema.json"

func compile(schema []byte, loader jsonschema.URLLoader) (*Schema, error) {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(schema))
	if err != nil {
		return nil, fmt.Errorf("the schema is not JSON: %w", err)
	}
	c := jsonschema.NewCompiler()
	c.UseLoader(loader)
	if err := c.AddResource(base, doc); err != nil {
		return nil, fmt.Errorf("adding the schema: %w", err)
	}
	compiled, err := c.Compile(base)
	if err != nil {
		return nil, fmt.Errorf("compiling the schema: %w", err)
	}
	s := &Schema{compiled: compiled, doc: doc, members: namesIn(doc)}
	s.kinds = s.kindsIn(doc)
	return s, nil
}

// LoadRefusedError says that a schema refers to documents outside itself.
type LoadRefusedError struct {
	URLs []string // each document asked for, in the order asked
}

func (e *LoadRefusedError) Error() string {
	return "the schema refers to documents outside itself, and none is loaded: " + strings.Join(e.URLs, ", ")
}

// refuser is a loader that loads nothing and records what it was asked for.
type refuser struct {
	asked []string
}

var errRefused = errors.New("documents outside the schema are not loaded")

func (r *refuser) Load(url string) (any, error) {
	if !slices.Contains(r.asked, url) {
		r.asked = append(r.asked, url)
	}
	return nil, errRefused
}
