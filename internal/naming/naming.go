// Package naming says under which setting names the connection details of a
// resource, and a secret, are delivered.
//
// The names are data, schema/settings.json, and the rules are functions of plain
// facts: an id, a type, whether the resource is the only one of its type in the
// definition, and the names that its "settings" states. Whose
// region a unit is given is decided here too, from such facts, since that decides under
// which names it gets one. The package knows neither a target nor how a definition is
// held, so everything that names a setting can ask it.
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

// SecretDetail says whether what a detail holds is secret where an engine provides the
// resource. A detail that the type does not have is not.
func SecretDetail(resourceType, detail, engine string) bool {
	for _, d := range table[resourceType].Details {
		if d.Name == detail {
			return d.Secret && (len(d.SecretEngines) == 0 || slices.Contains(d.SecretEngines, engine))
		}
	}
	return false
}

// Main returns the detail that most code needs of a resource of a type, and nothing for a
// type with no details.
func Main(resourceType string) string { return table[resourceType].Main }

// Selector returns the setting that tells a process which engine it has for a type. A
// process has one, however many resources of the type it uses. It is empty for a type
// that needs none.
func Selector(resourceType string) string { return table[resourceType].Selector.Setting }

// SelectorValue returns what the selector of a type holds for an engine, and false where
// the type has no selector or the selector no value for the engine.
func SelectorValue(resourceType, engine string) (string, bool) {
	v, ok := table[resourceType].Selector.Values[engine]
	return v, ok
}

// Secret returns the name that a secret is delivered under: the one it states, or its id
// in capital letters.
func Secret(id, stated string) string {
	if stated != "" {
		return stated
	}
	return UpperSnake(id)
}

// Reserved says whether a setting name has a meaning of its own in every process that
// serves or calls a wagon, so that nothing else can be delivered under it.
func Reserved(setting string) bool {
	return setting == "PORT" || strings.HasPrefix(setting, "CARAVAN_RPC_")
}

// UpperSnake writes an id as a setting name, or as a part of one.
func UpperSnake(id string) string { return strings.ToUpper(strings.ReplaceAll(id, "-", "_")) }

// typeOfResource is one type of the table.
type typeOfResource struct {
	Main    string `json:"main"`
	Details []struct {
		Name          string   `json:"name"`
		Setting       string   `json:"setting"`
		Secret        bool     `json:"secret"`
		Engines       []string `json:"engines"`
		SecretEngines []string `json:"secretEngines"`
	} `json:"details"`
	Selector struct {
		Setting string            `json:"setting"`
		Values  map[string]string `json:"values"`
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
