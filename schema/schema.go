// Package schema holds the JSON Schema of a Caravan definition, so that the
// file published under its $id and the file Caravan checks a definition with
// are one file. It holds the table of setting names in the same way.
//
// The package gives bytes only. It compiles nothing and reads no file when it
// runs; internal/structure compiles the schema and judges values with it, and
// internal/naming reads the table.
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

// SettingsFormat and SettingsVersion are what the table of setting names says it
// is. The version is the table's own, and not that of a definition.
const (
	SettingsFormat  = "build.caravanserai.settings"
	SettingsVersion = "0.1.0"
)

//go:embed settings.json
var settings []byte

// Settings returns the table of setting names, as schema/settings.json has it.
// The slice is a copy, so a caller may change it.
func Settings() []byte { return bytes.Clone(settings) }
