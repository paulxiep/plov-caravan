// Package naming says under which setting names the connection details of a
// resource, and a secret, are delivered.
//
// The names are data, schema/settings.json, and the rules are functions of plain
// facts: an id, a type, whether the resource is the only one of its type in the
// definition, and the names that its "settings" states. The package knows neither a
// target nor how a definition is held, so everything that names a setting can ask it.
package naming

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/paulxiep/caravan/schema"
)

// Resource is what the names of a resource follow from.
type Resource struct {
	ID, Type string
	// Sole says that no other resource of the definition has the type, whichever
	// entries use it.
	Sole bool
	// Stated has the names that the resource states, by detail. A detail that the type
	// does not have gives no name.
	Stated map[string]string
}

// Name is the setting name of one detail of a resource.
type Name struct {
	Detail, Setting string
	// Engines are the only engines that have the detail. When empty, each has it.
	Engines []string
}

// Names returns the name of each detail that a resource of the type can have, in the
// order of the table: the one that is stated, else the plain name of the type for the
// only resource of it, else the id with the detail. A type with no details, and one that
// the table does not have, gives none.
func (r Resource) Names() []Name {
	var out []Name
	for _, d := range table[r.Type].Details {
		setting, stated := r.Stated[d.Name]
		switch {
		case stated:
		case r.Sole:
			setting = d.Setting
		default:
			setting = UpperSnake(r.ID) + "_" + UpperSnake(d.Name)
		}
		out = append(out, Name{Detail: d.Name, Setting: setting, Engines: slices.Clone(d.Engines)})
	}
	return out
}

// Known says whether the table has a type.
func Known(resourceType string) bool { _, ok := table[resourceType]; return ok }

// Selector returns the setting that tells a process which engine it has for a type. A
// process has one, however many resources of the type it uses. It is empty for a type
// that needs none.
func Selector(resourceType string) string { return table[resourceType].Selector.Setting }

// Secret returns the name that a secret is delivered under: the one it states, or its id
// in capital letters.
func Secret(id, stated string) string {
	if stated != "" {
		return stated
	}
	return UpperSnake(id)
}

// UpperSnake writes an id as a setting name, or as a part of one.
func UpperSnake(id string) string { return strings.ToUpper(strings.ReplaceAll(id, "-", "_")) }

// typeOfResource is one type of the table, as far as a name depends on it.
type typeOfResource struct {
	Details []struct {
		Name    string   `json:"name"`
		Setting string   `json:"setting"`
		Engines []string `json:"engines"`
	} `json:"details"`
	Selector struct {
		Setting string `json:"setting"`
	} `json:"selector"`
}

// table is the embedded file. A file that did not read would leave the table empty, with
// no type known and no name given: the test of this package refuses that, so a build that
// passes its tests has the whole table.
var table = func() map[string]typeOfResource {
	var file struct {
		Types map[string]typeOfResource `json:"types"`
	}
	_ = json.Unmarshal(schema.Settings(), &file)
	return file.Types
}()
