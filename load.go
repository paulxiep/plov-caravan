package caravan

import (
	"github.com/paulxiep/caravan/definition"
	"github.com/paulxiep/caravan/internal/fate"
	"github.com/paulxiep/caravan/internal/load"
	"github.com/paulxiep/caravan/internal/structure"
)

// LoadDefinition reads a definition, YAML or JSON, and checks its structure. The
// definition it returns holds the position of each of its parts, under doc.Name,
// and its digest. It is nil exactly when a diagnostic is an error.
//
// A file that reads and has no key spelled exactly "caravan" states no version. It
// is taken as written in the format from before there was one: the diagnostics say
// what became of its keys and values, always with definition.version-missing.
//
// Only the document is looked at. Whether its parts agree with each other, with a
// compose file and with the source is not asked here: a definition that names a
// resource it does not have loads.
func LoadDefinition(doc Document) (*definition.Definition, Diagnostics) {
	loaded, found := load.Definition(doc.Name, doc.Bytes, formerKeys())
	if loaded.Version == load.VersionAbsent {
		return nil, fate.Unversioned(doc.Name, loaded.Tree, loaded.Places)
	}
	return loaded.Definition, found
}

// formerKeys returns the source of hints for the keys and the words of the format from
// before there was a version, in a file that states one. It serves one definition.
func formerKeys() structure.KeyHint {
	var hints *fate.Hints
	return func(asked structure.Asked) (hint, key string) {
		if hints == nil {
			hints = fate.HintsOf(asked.Value, asked.Plain)
		}
		hints.Returned(asked.Returned)
		return hints.Hint(asked.Pointer, asked.Advise)
	}
}
