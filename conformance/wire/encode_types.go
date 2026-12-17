package wire

import (
	"encoding"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"unicode"
)

// This file holds what the writer needs to know about a type: how
// encoding/json writes it, and which fields of a struct it writes.

type typeInfo struct {
	json, text                   bool // T has MarshalJSON, MarshalText
	jsonByPointer, textByPointer bool // *T has; it serves a T that has an address

	base64      bool    // a slice of plain bytes
	writableKey bool    // a map whose keys have a text
	fields      []field // of a struct, in the order they are written
	clash       error   // of a struct whose fields do not all have a place
}

var typeInfos sync.Map // reflect.Type to *typeInfo

func typeInfoOf(t reflect.Type) *typeInfo {
	if info, ok := typeInfos.Load(t); ok {
		return info.(*typeInfo)
	}
	info, _ := typeInfos.LoadOrStore(t, newTypeInfo(t))
	return info.(*typeInfo)
}

var (
	marshalerType     = reflect.TypeFor[json.Marshaler]()
	textMarshalerType = reflect.TypeFor[encoding.TextMarshaler]()
)

func newTypeInfo(t reflect.Type) *typeInfo {
	info := &typeInfo{json: t.Implements(marshalerType), text: t.Implements(textMarshalerType)}
	if t.Kind() != reflect.Pointer {
		p := reflect.PointerTo(t)
		info.jsonByPointer, info.textByPointer = p.Implements(marshalerType), p.Implements(textMarshalerType)
	}
	switch t.Kind() {
	case reflect.Slice:
		item := reflect.PointerTo(t.Elem())
		info.base64 = t.Elem().Kind() == reflect.Uint8 && !item.Implements(marshalerType) && !item.Implements(textMarshalerType)
	case reflect.Map:
		info.writableKey = isScalar(t.Key().Kind(), reflect.String, reflect.Int, reflect.Uintptr) || t.Key().Implements(textMarshalerType)
	case reflect.Struct:
		info.fields, info.clash = fieldsOf(t)
	}
	return info
}

// field is one member of the object that a struct is written as.
type field struct {
	index     []int  // the way to it, through embedded structs
	goName    string // for errors
	name      string
	member    string // the name as it is written, with its colon
	tagged    bool   // the name is from the tag
	omitEmpty bool
	quoted    bool                     // ",string"
	isZero    func(reflect.Value) bool // nil unless ",omitzero"
}

// of is the field in the struct v; false when a nil embedded pointer is in
// the way.
func (f *field) of(v reflect.Value) (reflect.Value, bool) {
	for _, i := range f.index {
		if v.Kind() == reflect.Pointer {
			if v.IsNil() {
				return reflect.Value{}, false
			}
			v = v.Elem()
		}
		v = v.Field(i)
	}
	return v, true
}

// embedded is a struct whose fields count as those of the struct around it.
type embedded struct {
	typ   reflect.Type
	index []int
	again bool // its level has it more than once, itself or through a struct around it
}

// fieldsOf selects the fields as encoding/json does: level by level through
// the embedded structs, where a name belongs to the first level that has it.
//
// Where two fields of that level have the name and neither goes first, none can
// be written without losing the other, so the type is an error. encoding/json
// leaves both out in silence, or writes the first where they are one field, met
// twice because a struct around its own is embedded twice. This is the only
// difference from encoding/json in what is written for text that keeps the rules.
func fieldsOf(t reflect.Type) ([]field, error) {
	var (
		fields []field
		seen   = map[reflect.Type]bool{}
		taken  = map[string]bool{}
		clash  *clashError
	)
	for level := []*embedded{{typ: t}}; len(level) > 0; {
		var next []*embedded
		found := map[string][]field{}
		for _, e := range level {
			if seen[e.typ] {
				continue
			}
			seen[e.typ] = true
			for i := range e.typ.NumField() {
				sf := e.typ.Field(i)
				index := append(slices.Clone(e.index), i)
				if inner, ok := promotes(sf); ok {
					at := slices.IndexFunc(next, func(n *embedded) bool { return n.typ == inner })
					if at >= 0 {
						next[at].again = true
					} else {
						next = append(next, &embedded{typ: inner, index: index, again: e.again})
					}
					continue
				}
				f, ok := newField(sf, index)
				if !ok {
					continue
				}
				found[f.name] = append(found[f.name], f)
				if e.again {
					found[f.name] = append(found[f.name], f) // in conflict with itself
				}
			}
		}
		for name, candidates := range found {
			if taken[name] {
				continue
			}
			taken[name] = true
			if f, ok := dominant(candidates); ok {
				fields = append(fields, f)
			} else if clash == nil || name < clash.name {
				clash = &clashError{typ: t, name: name}
			}
		}
		if clash != nil {
			return nil, clash
		}
		level = next
	}
	slices.SortFunc(fields, func(a, b field) int { return slices.Compare(a.index, b.index) })
	return fields, nil
}

// clashError says that a struct type has two fields for one name.
type clashError struct {
	typ  reflect.Type
	name string
}

func (e *clashError) Error() string {
	return fmt.Sprintf("type %s has more than one field named %q in JSON", e.typ, e.name)
}

// dominant is the one field of a level that has the name: the only one, or
// the only one with a tag. False when there is none.
func dominant(candidates []field) (field, bool) {
	tagged := slices.DeleteFunc(slices.Clone(candidates), func(f field) bool { return !f.tagged })
	if len(tagged) > 0 {
		candidates = tagged
	}
	return candidates[0], len(candidates) == 1
}

// promotes is the struct that sf embeds without a name of its own.
func promotes(sf reflect.StructField) (reflect.Type, bool) {
	t := withoutPointer(sf.Type)
	tag := sf.Tag.Get("json")
	name, _ := splitTag(tag)
	return t, sf.Anonymous && t.Kind() == reflect.Struct && tag != "-" && name == ""
}

// newField is false for a field that is never written.
func newField(sf reflect.StructField, index []int) (field, bool) {
	t := withoutPointer(sf.Type)
	tag := sf.Tag.Get("json")
	if tag == "-" || !sf.IsExported() && !(sf.Anonymous && t.Kind() == reflect.Struct) {
		return field{}, false
	}
	name, options := splitTag(tag)
	f := field{
		index:     index,
		goName:    sf.Name,
		name:      name,
		tagged:    name != "",
		omitEmpty: slices.Contains(options, "omitempty"),
		quoted:    slices.Contains(options, "string") && isScalar(t.Kind(), reflect.String, reflect.Bool, reflect.Float64),
	}
	if !f.tagged {
		f.name = sf.Name
	}
	f.member = `"` + htmlEscaper.Replace(f.name) + `":`
	if slices.Contains(options, "omitzero") {
		f.isZero = zeroTest(sf.Type)
	}
	return f, true
}

// A name holds no other character that json.Marshal escapes.
var htmlEscaper = strings.NewReplacer("<", `\u003c`, ">", `\u003e`, "&", `\u0026`)

// splitTag is the name and the options of a json tag. A name with a character
// that encoding/json does not allow counts as none.
func splitTag(tag string) (name string, options []string) {
	name, rest, _ := strings.Cut(tag, ",")
	for _, c := range name {
		if !unicode.IsLetter(c) && !unicode.IsDigit(c) && !strings.ContainsRune("!#$%&()*+-./:;<=>?@[]^_{|}~ ", c) {
			return "", strings.Split(rest, ",")
		}
	}
	return name, strings.Split(rest, ",")
}

func withoutPointer(t reflect.Type) reflect.Type {
	if t.Name() == "" && t.Kind() == reflect.Pointer {
		return t.Elem()
	}
	return t
}

// isScalar reports whether k is the kind other or from first to last.
func isScalar(k, other, first, last reflect.Kind) bool {
	return k == other || k >= first && k <= last
}

// isEmpty is the test of ",omitempty".
func isEmpty(v reflect.Value) bool {
	switch v.Kind() {
	case reflect.Array, reflect.Map, reflect.Slice, reflect.String:
		return v.Len() == 0
	case reflect.Struct, reflect.Chan, reflect.Func, reflect.Complex64, reflect.Complex128, reflect.UnsafePointer:
		return false
	}
	return v.IsZero()
}

type isZeroer interface{ IsZero() bool }

var isZeroerType = reflect.TypeFor[isZeroer]()

// zeroTest is the test of ",omitzero" for a field of type t: its IsZero
// method, if it has one, which is not called on a nil pointer.
func zeroTest(t reflect.Type) func(reflect.Value) bool {
	call := func(v reflect.Value) bool { return v.Interface().(isZeroer).IsZero() }
	switch {
	case t.Implements(isZeroerType) && t.Kind() == reflect.Interface:
		return func(v reflect.Value) bool {
			return v.IsNil() || v.Elem().Kind() == reflect.Pointer && v.Elem().IsNil() || call(v)
		}
	case t.Implements(isZeroerType) && t.Kind() == reflect.Pointer:
		return func(v reflect.Value) bool { return v.IsNil() || call(v) }
	case t.Implements(isZeroerType):
		return call
	case reflect.PointerTo(t).Implements(isZeroerType):
		return func(v reflect.Value) bool {
			if !v.CanAddr() {
				copied := reflect.New(t).Elem()
				copied.Set(v)
				v = copied
			}
			return call(v.Addr())
		}
	}
	return reflect.Value.IsZero
}
