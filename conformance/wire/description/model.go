package description

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
)

// Description is an accepted interface description.
type Description struct {
	// Name is the interface name.
	Name string
	// Version is the interface's own version.
	Version Version
	// Digest is "sha256:" and the 64 lowercase hexadecimal digits of the
	// SHA-256 of the file's bytes.
	Digest string
	// Methods are sorted by name.
	Methods []Method
	// Errors are the declared errors, sorted by name.
	Errors []DeclaredError
	// Types are the named types of "$defs", sorted by name.
	Types []NamedType
}

// Identity is "<Name>@<Version>", the value a caller built from the
// description sends in X-Caravan-Rpc-Interface and the token a described
// provider names when it refuses a caller.
func (d *Description) Identity() string {
	return d.Name + "@" + d.Version.String()
}

// Method returns the method with the given name.
func (d *Description) Method(name string) (Method, bool) {
	for _, m := range d.Methods {
		if m.Name == name {
			return m, true
		}
	}
	return Method{}, false
}

// Error returns the declared error with the given name.
func (d *Description) Error(name string) (DeclaredError, bool) {
	for _, e := range d.Errors {
		if e.Name == name {
			return e, true
		}
	}
	return DeclaredError{}, false
}

// Type returns the named type with the given name.
func (d *Description) Type(name string) (NamedType, bool) {
	for _, t := range d.Types {
		if t.Name == name {
			return t, true
		}
	}
	return NamedType{}, false
}

// Method is one method of an interface.
type Method struct {
	Name string
	// Params keep the order the method declares them.
	Params []Param
	// Result is nil for a method that returns nothing (its wire result is null).
	Result *Type
	// Errors names the declared errors the method may answer with, sorted.
	Errors []string
}

// Param is one parameter of a method.
type Param struct {
	Name   string
	Schema Type
	// Default is nil for a required parameter. For an optional one it is the
	// default value as compact RFC 8785 JSON; a caller leaves the argument
	// out and the provider applies it.
	Default json.RawMessage
}

// Optional reports whether the parameter has a default.
func (p Param) Optional() bool { return p.Default != nil }

// Kind is the wire type of a Type.
type Kind uint8

const (
	Boolean Kind = iota + 1
	Integer
	Number
	String
	Bytes
	List
	Map
	Ref // a named struct or enum, by name
)

// String names the kind as wire/interface.md does.
func (k Kind) String() string {
	switch k {
	case Boolean:
		return "boolean"
	case Integer:
		return "integer"
	case Number:
		return "number"
	case String:
		return "string"
	case Bytes:
		return "bytes"
	case List:
		return "list"
	case Map:
		return "map"
	case Ref:
		return "reference"
	}
	return "unknown"
}

// Type is the type of a parameter, a result, a field, a list element, a map
// value or an error's details. A reference is kept by name, never expanded.
type Type struct {
	Kind     Kind
	Nullable bool
	// Elem is a list's element type or a map's value type.
	Elem *Type
	// Ref is the named type's name, for Kind Ref.
	Ref string

	at    int // offset of the type in the file
	refAt int // offset of the "$ref" string
}

// NamedKind says whether a named type is a struct or an enum.
type NamedKind uint8

const (
	Struct NamedKind = iota + 1
	Enum
)

// NamedType is an entry of "$defs": a closed struct or a string enum.
type NamedType struct {
	Name string
	Kind NamedKind
	// Fields of a struct, sorted by name.
	Fields []Field
	// Values of an enum, sorted, the wire values.
	Values []string

	at int // offset of the "$defs" key
}

// Field is one field of a struct. A field that is not Required is omittable,
// and its type is nullable: absent and null are the same on the wire.
type Field struct {
	Name     string
	Type     Type
	Required bool

	at int // offset of the field's key
}

// DeclaredError is an entry of the top-level "errors".
type DeclaredError struct {
	Name string
	// Details is nil for an error declared without a details type.
	Details *Type

	at int // offset of the "errors" key
}

// Digest returns "sha256:" and the lowercase hexadecimal SHA-256 of data.
func Digest(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}
