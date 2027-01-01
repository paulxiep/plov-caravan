package caravan

import (
	"io/fs"

	"github.com/paulxiep/caravan/definition"
)

// Inputs are what a definition is checked with. The caller reads the files: Caravan opens
// none, asks for no environment variable and uses no network. Fill it in by the names of its
// fields, since later versions add to them.
type Inputs struct {
	// Definition is the definition, from LoadDefinition or built in Go. A call reads it and
	// changes nothing in it, so it must not be changed meanwhile.
	Definition *definition.Definition
	// Target is the id of the target to check. When it is empty it is the sole target of the
	// definition, or else its default one.
	Target string
	// Compose is the project's compose file. When nil there is none, which is an error for a
	// target that needs one.
	Compose *Document
	// Source is the project's tree, rooted at the directory of the definition. The directories
	// that entries name are listed, which shows the language of their code, and no file in
	// them is opened. When nil the tree is not looked at, and only the languages that the
	// definition states are known.
	Source fs.FS
}
