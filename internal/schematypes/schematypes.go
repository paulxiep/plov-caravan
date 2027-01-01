// Package schematypes compares a JSON Schema with the Go types that are
// written by hand to hold what it describes. It is for tests: it walks the two
// together and reports every place where they differ.
//
// # How a Go type is read
//
//   - A struct is an object with fixed members, named by the json tags.
//   - A map with string keys is an object whose member names are free. The
//     schema writes one with patternProperties, or with a schema for
//     additionalProperties. The form of the names is not compared, since a Go
//     map does not state it.
//   - A member is optional when its tag has omitzero or omitempty. The schema
//     must then not require it, and the reverse. An optional member must also
//     be able to tell a stated zero from an absent one, so it is a pointer, or
//     a list or map with omitzero.
//   - A struct with a MarshalJSON method is a union, the schema's oneOf. Each
//     exported field is one alternative. With a name in its json tag it is an
//     object with that one member; without one it is the field's own type.
//   - A named string type is an enumeration when it has constants, which
//     Constants reads from the source. A const of the schema is an enumeration
//     of one value.
//
// # What is not compared
//
// Limits on a value, such as pattern and minimum, have no counterpart in a Go
// type and are passed over. So are if, then and else: a member required only
// under a condition is an optional one. Whether an object is closed to unknown
// members is not compared either. Any other keyword the walk does not know is
// reported as Unsupported, so that a schema is never half read in silence.
package schematypes

import (
	"cmp"
	"encoding"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
)

// Kind is a kind of difference.
type Kind string

// The kinds of differences.
const (
	// Name is a member that only one side has.
	Name Kind = "name"
	// Type is another JSON type.
	Type Kind = "type"
	// Required is a member that one side requires and the other does not.
	Required Kind = "required"
	// Absence is a member whose Go type cannot tell a stated value from an
	// absent one, or can be nil where the member is required.
	Absence Kind = "absence"
	// Map is an object with fixed members on one side and free ones on the
	// other, or a Go map whose keys are not strings.
	Map Kind = "map"
	// Union is an alternative that only one side has, or a union on one side.
	Union Kind = "union"
	// Enum is a value of an enumeration that only one side has.
	Enum Kind = "enum"
	// Const is a constant that differs.
	Const Kind = "const"
	// Unsupported is something the walk cannot read, on either side.
	Unsupported Kind = "unsupported"
)

// Difference is one place where a schema and a Go type differ.
type Difference struct {
	Kind Kind
	// Place is the path of the value: member names joined by dots, with * for
	// a free name and [] for an item of a list, for example
	// "entries.*.uses[]". It is empty for the whole value.
	Place string
	// Detail says what differs.
	Detail string
}

func (d Difference) String() string {
	return fmt.Sprintf("%s at %q: %s", d.Kind, d.Place, d.Detail)
}

// Compare returns the differences between a schema and a Go type, sorted by
// place. Constants holds the values of the enumerations by type, as the
// function Constants returns them. The error is that of a schema that is no
// JSON object.
func Compare(schema []byte, t reflect.Type, constants map[string][]string) ([]Difference, error) {
	var root map[string]any
	if err := json.Unmarshal(schema, &root); err != nil {
		return nil, fmt.Errorf("reading the schema: %w", err)
	}
	w := &walker{root: root, constants: constants, active: map[step]bool{}}
	w.compare("", root, t)
	slices.SortFunc(w.out, func(a, b Difference) int {
		return cmp.Or(cmp.Compare(a.Place, b.Place), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Detail, b.Detail))
	})
	return slices.Compact(w.out), nil
}

// step is a reference followed for a Go type. A type that holds itself comes
// back to a step the walk is still in.
type step struct {
	ref string
	t   reflect.Type
}

type walker struct {
	root      map[string]any
	constants map[string][]string
	active    map[step]bool
	out       []Difference
}

func (w *walker) add(kind Kind, place, format string, args ...any) {
	w.out = append(w.out, Difference{Kind: kind, Place: place, Detail: fmt.Sprintf(format, args...)})
}

// shape are the keywords that say what a value is made of.
var shape = []string{"type", "enum", "const", "properties", "required", "patternProperties", "additionalProperties", "items", "oneOf"}

// passedOver are the keywords the package comment says are not compared.
var passedOver = []string{
	"$schema", "$id", "$defs", "$comment", "title", "description", "default", "examples", "format",
	"pattern", "minLength", "maxLength", "minimum", "maximum", "exclusiveMinimum", "exclusiveMaximum",
	"multipleOf", "minItems", "maxItems", "uniqueItems", "minProperties", "maxProperties", "propertyNames",
	"if", "then", "else",
}

func (w *walker) compare(place string, node any, t reflect.Type) {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if m, ok := node.(map[string]any); ok {
		if ref, ok := m["$ref"].(string); ok {
			s := step{ref, t}
			if w.active[s] {
				return
			}
			w.active[s] = true
			defer delete(w.active, s)
		}
	}
	n, ok := w.resolve(place, node)
	if !ok {
		return
	}
	for _, k := range slices.Sorted(maps.Keys(n)) {
		if !slices.Contains(shape, k) && !slices.Contains(passedOver, k) {
			w.add(Unsupported, place, "the keyword %s", k)
		}
	}

	if _, choice := n["oneOf"]; choice || isUnion(t) {
		w.union(place, n, t)
		return
	}
	if ownEncoding(t) {
		w.add(Unsupported, place, "%s writes itself, so its fields do not say what it writes", t)
		return
	}
	want, ok := schemaType(n)
	if !ok {
		w.add(Unsupported, place, "the schema gives no single type")
		return
	}
	if got := goType(t); got != want {
		w.add(Type, place, "the schema has %s, %s is %s", want, t, got)
		return
	}
	switch want {
	case "object":
		w.object(place, n, t)
	case "array":
		w.compare(place+"[]", n["items"], t.Elem())
	default:
		w.values(place, want, n, t)
	}
}

// resolve follows the references of a node. Keywords beside a reference apply
// together with those it refers to.
func (w *walker) resolve(place string, node any) (map[string]any, bool) {
	n, ok := node.(map[string]any)
	if !ok {
		w.add(Unsupported, place, "the schema does not describe the value")
		return nil, false
	}
	seen := map[string]bool{}
	for {
		ref, ok := n["$ref"]
		if !ok {
			return n, true
		}
		to, _ := ref.(string)
		target, ok := w.lookup(to)
		if !ok || seen[to] {
			w.add(Unsupported, place, "the reference %v leads to no definition", ref)
			return nil, false
		}
		seen[to] = true
		merged := maps.Clone(target)
		for _, k := range slices.Sorted(maps.Keys(n)) {
			if k == "$ref" {
				continue
			}
			if other, both := target[k]; both && slices.Contains(shape, k) && !reflect.DeepEqual(other, n[k]) {
				w.add(Unsupported, place, "the keyword %s stands beside the reference %s and differs from the one there", k, to)
			}
			merged[k] = n[k]
		}
		n = merged
	}
}

func (w *walker) lookup(ref string) (map[string]any, bool) {
	if ref == "#" {
		return w.root, true
	}
	name, ok := strings.CutPrefix(ref, "#/$defs/")
	defs, _ := w.root["$defs"].(map[string]any)
	def, found := defs[name].(map[string]any)
	return def, ok && found
}

// object compares a node of type object with a struct or a map.
func (w *walker) object(place string, n map[string]any, t reflect.Type) {
	value, free := freeMembers(n)
	_, fixed := n["properties"]
	if patterns := object(n["patternProperties"]); len(patterns) > 1 || free && fixed {
		w.add(Unsupported, place, "an object with free names of several kinds, or with free names and fixed ones")
		return
	}
	isMap := t.Kind() == reflect.Map
	switch {
	case free && !isMap:
		w.add(Map, place, "the schema leaves the names free, %s has fixed ones", t)
	case !free && isMap:
		w.add(Map, place, "the schema has fixed names, %s leaves them free", t)
	case isMap && t.Key().Kind() != reflect.String:
		w.add(Map, place, "the keys of %s are not strings", t)
	case isMap:
		w.compare(join(place, "*"), value, t.Elem())
	default:
		w.members(place, n, t)
	}
}

// freeMembers returns the schema of the members whose names a node leaves
// free, if it has such members.
func freeMembers(n map[string]any) (any, bool) {
	for _, v := range object(n["patternProperties"]) {
		return v, true
	}
	v, ok := n["additionalProperties"].(map[string]any)
	return v, ok
}

func (w *walker) members(place string, n map[string]any, t reflect.Type) {
	properties, required := object(n["properties"]), strs(n["required"])
	fields := map[string]field{}
	for _, f := range w.fields(place, t) {
		fields[f.name] = f
	}
	for _, name := range required {
		if _, ok := properties[name]; !ok {
			w.add(Unsupported, join(place, name), "the schema requires the member and does not describe it")
		}
	}
	for _, name := range slices.Sorted(maps.Keys(fields)) {
		if _, ok := properties[name]; !ok {
			w.add(Name, join(place, name), "%s has the member, the schema does not", t)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(properties)) {
		at := join(place, name)
		f, ok := fields[name]
		if !ok {
			w.add(Name, at, "the schema has the member, %s does not", t)
			continue
		}
		switch must := slices.Contains(required, name); {
		case must && f.optional():
			w.add(Required, at, "the schema requires the member, %s may leave it out", t)
		case !must && !f.optional():
			w.add(Required, at, "the schema does not require the member, %s always writes it", t)
		case must && f.t.Kind() == reflect.Pointer:
			w.add(Absence, at, "the member is required, and %s can be nil", f.t)
		case !must && !f.tellsAbsent():
			w.add(Absence, at, "a stated zero or empty value of %s is left out", f.t)
		}
		w.compare(at, properties[name], f.t)
	}
}

// field is a field of a struct that encoding/json writes.
type field struct {
	name                string
	tagged              bool // the name is from the tag
	t                   reflect.Type
	omitzero, omitempty bool
}

func (f field) optional() bool { return f.omitzero || f.omitempty }

// tellsAbsent says whether an optional field leaves out nothing but an absent
// value. omitempty also leaves out an empty list or map.
func (f field) tellsAbsent() bool {
	switch f.t.Kind() {
	case reflect.Pointer:
		return true
	case reflect.Slice, reflect.Map:
		return !f.omitempty
	}
	return false
}

func (w *walker) fields(place string, t reflect.Type) []field {
	var out []field
	for i := range t.NumField() {
		sf := t.Field(i)
		tag := sf.Tag.Get("json")
		if tag == "-" {
			continue
		}
		if sf.Anonymous {
			w.add(Unsupported, place, "the embedded field %s of %s", sf.Name, t)
			continue
		}
		if !sf.IsExported() {
			continue
		}
		options := strings.Split(tag, ",")
		f := field{name: options[0], tagged: options[0] != "", t: sf.Type}
		if !f.tagged {
			f.name = sf.Name
		}
		for _, o := range options[1:] {
			switch o {
			case "omitzero":
				f.omitzero = true
			case "omitempty":
				f.omitempty = true
			default:
				w.add(Unsupported, join(place, f.name), "the option %q in a json tag of %s", o, t)
			}
		}
		out = append(out, f)
	}
	return out
}

// alternative is one alternative of a union, on either side. The label tells
// the alternatives of one union apart.
type alternative struct {
	label string
	// member is the name of the one member, where that is what t or node
	// describe, and empty where they describe the alternative as a whole.
	member string
	node   any          // for one of the schema
	t      reflect.Type // for one of a Go type
}

func oneMember(name string) string { return fmt.Sprintf("an object with the one member %s", name) }

func (w *walker) union(place string, n map[string]any, t reflect.Type) {
	choice, ok := n["oneOf"].([]any)
	if !ok {
		w.add(Union, place, "%s is a union, the schema has no alternatives", t)
		return
	}
	if !isUnion(t) {
		w.add(Union, place, "the schema has %d alternatives, %s is no union", len(choice), t)
		return
	}
	for _, k := range shape {
		if _, ok := n[k]; ok && k != "oneOf" && k != "type" {
			w.add(Unsupported, place, "the keyword %s beside oneOf", k)
		}
	}

	inSchema, inGo := map[string]alternative{}, map[string]alternative{}
	collect := func(to map[string]alternative, a alternative) {
		if _, twice := to[a.label]; twice {
			w.add(Unsupported, place, "two alternatives that are %s", a.label)
		}
		to[a.label] = a
	}
	for _, node := range choice {
		r, ok := w.resolve(place, node)
		if !ok {
			continue
		}
		label, ok := schemaType(r)
		if !ok {
			w.add(Unsupported, place, "an alternative with no single type")
			continue
		}
		properties, required := object(r["properties"]), strs(r["required"])
		if len(properties) == 1 && len(required) == 1 {
			label = oneMember(required[0])
		}
		collect(inSchema, alternative{label: label, node: node})
	}
	for _, f := range w.fields(place, t) {
		a := alternative{t: f.t}
		if f.tagged {
			a.member, a.label = f.name, oneMember(f.name)
		} else {
			a.label = goType(f.t)
			if s := deref(f.t); s.Kind() == reflect.Struct {
				if fs := w.fields(place, s); len(fs) == 1 && !fs[0].optional() {
					a.label = oneMember(fs[0].name)
				}
			}
		}
		collect(inGo, a)
	}

	for _, label := range slices.Sorted(maps.Keys(inGo)) {
		if _, ok := inSchema[label]; !ok {
			w.add(Union, place, "%s has an alternative that is %s, the schema does not", t, label)
		}
	}
	for _, label := range slices.Sorted(maps.Keys(inSchema)) {
		a, ok := inGo[label]
		if !ok {
			w.add(Union, place, "the schema has an alternative that is %s, %s does not", label, t)
			continue
		}
		node := inSchema[label].node
		if a.member == "" {
			w.compare(place, node, a.t)
			continue
		}
		if r, ok := w.resolve(place, node); ok {
			w.compare(join(place, a.member), object(r["properties"])[a.member], a.t)
		}
	}
}

// values compares the listed values of a node with the constants of a type.
func (w *walker) values(place, typ string, n map[string]any, t reflect.Type) {
	kind := Enum
	listed, _ := n["enum"].([]any)
	if c, ok := n["const"]; ok {
		kind, listed = Const, []any{c}
	}
	if typ != "string" {
		if len(listed) > 0 {
			w.add(Unsupported, place, "listed values that are not strings")
		}
		return
	}
	constants := w.constants[t.String()]
	var want []string
	for _, v := range listed {
		s, ok := v.(string)
		if !ok {
			w.add(Unsupported, place, "a listed value that is not a string: %v", v)
			continue
		}
		want = append(want, s)
		if !slices.Contains(constants, s) {
			w.add(kind, place, "the schema lists %q, %s has no such constant", s, t)
		}
	}
	for _, c := range constants {
		if !slices.Contains(want, c) {
			w.add(kind, place, "%s has the constant %q, the schema does not list it", t, c)
		}
	}
}

// schemaType returns the JSON type of a node: the one it states, or that of
// its listed values when they are strings.
func schemaType(n map[string]any) (string, bool) {
	if t, ok := n["type"]; ok {
		s, ok := t.(string)
		return s, ok
	}
	listed, _ := n["enum"].([]any)
	if c, ok := n["const"]; ok {
		listed = []any{c}
	}
	return "string", len(listed) > 0 && len(strs(listed)) == len(listed)
}

// goType returns the JSON type encoding/json writes a Go type as.
func goType(t reflect.Type) string {
	t = deref(t)
	switch t.Kind() {
	case reflect.String:
		return "string"
	case reflect.Bool:
		return "boolean"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return "integer"
	case reflect.Float32, reflect.Float64:
		return "number"
	case reflect.Slice:
		if t.Elem().Kind() == reflect.Uint8 {
			return "string" // in base64
		}
		return "array"
	case reflect.Array:
		return "array"
	case reflect.Map, reflect.Struct:
		return "object"
	}
	return "no one JSON type"
}

func deref(t reflect.Type) reflect.Type {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return t
}

var (
	marshaler     = reflect.TypeFor[json.Marshaler]()
	textMarshaler = reflect.TypeFor[encoding.TextMarshaler]()
)

// isUnion says whether t is a struct that writes itself. The method must be
// one of the value: encoding/json does not find that of the pointer for a
// value in a map.
func isUnion(t reflect.Type) bool { return t.Kind() == reflect.Struct && t.Implements(marshaler) }

func ownEncoding(t reflect.Type) bool {
	p := reflect.PointerTo(t)
	return t.Kind() != reflect.Interface && (p.Implements(marshaler) || p.Implements(textMarshaler))
}

func object(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func strs(v any) []string {
	l, _ := v.([]any)
	var out []string
	for _, x := range l {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func join(place, name string) string {
	if place == "" {
		return name
	}
	return place + "." + name
}
