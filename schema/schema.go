// Package schema holds the JSON Schema of a Caravan definition, so that the
// file published under its $id and the file Caravan checks a definition with
// are one file.
//
// The package gives bytes only. It compiles nothing and reads no file when it
// runs; internal/structure compiles the schema and judges values with it.
package schema

import (
	"bytes"
	_ "embed"
)

// DefinitionID is the $id of the definition's schema.
const DefinitionID = "https://caravanserai.build/schema/definition.json"

//go:embed definition.json
var definition []byte

// Definition returns the schema of a definition, as schema/definition.json has
// it. The slice is a copy, so a caller may change it.
func Definition() []byte { return bytes.Clone(definition) }
