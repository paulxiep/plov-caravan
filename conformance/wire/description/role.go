package description

// role says what a value is by its position in the file, which a reader
// knows before it checks structure: which lists are sorted, which members
// are left out when empty and where the two fixed pairs are.
type role uint8

const (
	roleOther        role = iota // a position this format does not define
	roleRoot                     // the top-level object
	roleMethods                  // the top-level "methods"
	roleMethod                   // one method
	roleMethodErrors             // a method's "errors"
	roleParams                   // a method's "params"
	roleParam                    // one parameter
	roleDefault                  // a parameter's "default" and everything in it
	roleDefs                     // the top-level "$defs"
	roleDef                      // one "$defs" entry
	roleDefRequired              // "required" in a "$defs" entry
	roleDefEnum                  // "enum" in a "$defs" entry
	roleErrors                   // the top-level "errors"
	roleError                    // one declared error
	roleType                     // a type: a parameter's schema, a result, details, items, a map's values, a field
	roleProperties               // a struct's "properties", keyed by field name
	roleTypeKeyword              // a "type" member of a type or a "$defs" entry
	roleAnyOf                    // the "anyOf" member of a type
)

func (r role) member(key string) role {
	switch r {
	case roleRoot:
		switch key {
		case "methods":
			return roleMethods
		case "$defs":
			return roleDefs
		case "errors":
			return roleErrors
		}
	case roleMethod:
		switch key {
		case "errors":
			return roleMethodErrors
		case "params":
			return roleParams
		case "result":
			return roleType
		}
	case roleParam:
		switch key {
		case "default":
			return roleDefault
		case "schema":
			return roleType
		}
	case roleDefault:
		return roleDefault
	case roleDefs:
		return roleDef
	case roleDef:
		switch key {
		case "required":
			return roleDefRequired
		case "enum":
			return roleDefEnum
		case "properties":
			return roleProperties
		case "type":
			return roleTypeKeyword
		}
	case roleErrors:
		return roleError
	case roleError:
		if key == "details" {
			return roleType
		}
	case roleProperties:
		return roleType
	case roleType:
		switch key {
		case "items", "additionalProperties":
			return roleType
		case "anyOf":
			return roleAnyOf
		case "properties":
			return roleProperties
		case "type":
			return roleTypeKeyword
		}
	}
	return roleOther
}

func (r role) elem() role {
	switch r {
	case roleMethods:
		return roleMethod
	case roleParams:
		return roleParam
	case roleAnyOf:
		return roleType
	case roleDefault:
		return roleDefault
	}
	return roleOther
}

// sortedStrings reports whether a list at this position is a sorted list of
// strings in which two equal entries are refused.
func (r role) sortedStrings() bool {
	return r == roleMethodErrors || r == roleDefRequired || r == roleDefEnum
}

// omittedWhenEmpty reports whether the member key of an object at this
// position is left out when its value is empty.
func (r role) omittedWhenEmpty(key string, v *node) bool {
	switch {
	case r == roleRoot && (key == "errors" || key == "$defs"):
		return v.kind == kObject && len(v.members) == 0
	case r == roleMethod && key == "errors", r == roleDef && key == "required":
		return v.kind == kArray && len(v.elems) == 0
	}
	return false
}

// voidResult reports whether the member key of an object at this position is
// a method's result written as {"type": "null"}.
func (r role) voidResult(key string, v *node) bool {
	if r != roleMethod || key != "result" || v.kind != kObject || len(v.members) != 1 {
		return false
	}
	m := v.members[0]
	return m.key.str == "type" && m.value.kind == kString && m.value.str == "null"
}

// isNullType reports whether n is the {"type": "null"} entry of a nullable reference.
func isNullType(n *node) bool {
	return n.kind == kObject && len(n.members) == 1 && n.members[0].key.str == "type" &&
		n.members[0].value.kind == kString && n.members[0].value.str == "null"
}

// pairSwapped reports whether a list at this position is one of the two
// fixed pairs written with its null entry first.
func (r role) pairSwapped(n *node) bool {
	if n.kind != kArray || len(n.elems) != 2 {
		return false
	}
	a, b := n.elems[0], n.elems[1]
	switch r {
	case roleTypeKeyword:
		return a.kind == kString && a.str == "null" && !(b.kind == kString && b.str == "null")
	case roleAnyOf:
		return isNullType(a) && !isNullType(b)
	}
	return false
}
