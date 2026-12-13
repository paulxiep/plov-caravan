package description

import (
	"bytes"
)

// This file is step 3: the structure that schema/interface.json states,
// written as code (the module embeds no schema), with the version grammar in
// full. It builds the Description and keeps the positions step 4 reports.

const (
	formatIdentity = "build.caravanserai.interface"
	formatVersion  = "0.1.0"

	typeNamePattern   = "^[A-Z][A-Za-z0-9]*$"
	memberNamePattern = "^[a-z][a-z0-9_]*$"
	refPrefix         = "#/$defs/"
)

func isTypeName(s string) bool {
	if s == "" || s[0] < 'A' || s[0] > 'Z' {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

func isMemberName(s string) bool {
	if s == "" || s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}

// methodInfo and structInfo keep what step 4 needs beyond the Description.
type methodInfo struct {
	nameAt    int
	paramName []int
	defaults  []*node // nil for a required parameter
	errorAt   []int
}

type requiredEntry struct {
	name string
	at   int
}

type built struct {
	d        *Description
	methods  []methodInfo
	required map[string][]requiredEntry // per struct, its "required" entries
}

type builder struct {
	data []byte
	b    built
}

func (s *builder) diag(at int, rule, expected, message string) *Diagnostic {
	return newDiag(s.data, at, rule, expected, message)
}

func jsonTypeName(n *node) string {
	switch n.kind {
	case kObject:
		return "an object"
	case kArray:
		return "a list"
	case kString:
		return "a string"
	case kNumber:
		return "a number"
	case kTrue, kFalse:
		return "a boolean"
	}
	return "null"
}

func (s *builder) wantKind(n *node, k kind, what string) *Diagnostic {
	if n.kind == k {
		return nil
	}
	want := map[kind]string{kObject: "an object", kArray: "a list", kString: "a string"}[k]
	return s.diag(n.start, RuleMemberType, want, what+" must be "+want+", not "+jsonTypeName(n))
}

// members checks an object's keys against the allowed ones and that the
// required ones are present.
func (s *builder) members(n *node, what string, allowed []string, required []string) *Diagnostic {
	for _, r := range required {
		if n.get(r) == nil {
			return s.diag(n.start, RuleMissingMember, canonString(r),
				what+" must have the member "+canonString(r)+"; add it")
		}
	}
	for _, m := range n.members {
		if !contains(allowed, m.key.str) {
			return s.diag(m.key.start, RuleUnknownMember, "no "+canonString(m.key.str),
				what+" has no member "+canonString(m.key.str)+" in this format; remove it")
		}
	}
	return nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func (s *builder) typeName(n *node, what string) *Diagnostic {
	if d := s.wantKind(n, kString, what); d != nil {
		return d
	}
	if !isTypeName(n.str) {
		return s.diag(n.start, RuleNamePattern, typeNamePattern, what+" must match "+typeNamePattern)
	}
	return nil
}

func (s *builder) memberName(n *node, what string) *Diagnostic {
	if d := s.wantKind(n, kString, what); d != nil {
		return d
	}
	if !isMemberName(n.str) {
		return s.diag(n.start, RuleNamePattern, memberNamePattern, what+" must match "+memberNamePattern)
	}
	return nil
}

// structure runs step 3 on a canonical value.
func structure(data []byte, root *node) (*built, *Diagnostic) {
	s := &builder{data: data}
	s.b.d = &Description{}
	s.b.required = map[string][]requiredEntry{}
	if d := s.root(root); d != nil {
		return nil, d
	}
	return &s.b, nil
}

func (s *builder) root(n *node) *Diagnostic {
	if d := s.wantKind(n, kObject, "a description"); d != nil {
		return d
	}
	if d := s.members(n, "a description",
		[]string{"$defs", "errors", "format", "methods", "name", "schemaVersion", "version"},
		[]string{"format", "methods", "name", "schemaVersion", "version"}); d != nil {
		return d
	}
	for _, m := range n.members {
		v := m.value
		var d *Diagnostic
		switch m.key.str {
		case "$defs":
			d = s.defs(v)
		case "errors":
			d = s.errors(v)
		case "format":
			if v.kind != kString || v.str != formatIdentity {
				d = s.diag(v.start, RuleFormatValue, canonString(formatIdentity),
					`"format" must be `+canonString(formatIdentity))
			}
		case "methods":
			d = s.methods(v)
		case "name":
			if d = s.typeName(v, "the interface name"); d == nil {
				s.b.d.Name = v.str
			}
		case "schemaVersion":
			if v.kind != kString || v.str != formatVersion {
				d = s.diag(v.start, RuleFormatValue, canonString(formatVersion),
					`"schemaVersion" must be `+canonString(formatVersion)+", the version of this format")
			}
		case "version":
			if d = s.wantKind(v, kString, `"version"`); d == nil {
				ver, err := ParseVersion(v.str)
				if err != nil {
					d = s.diag(v.start, RuleVersionGrammar, "M.n.p",
						`"version" must be M.n.p in ASCII digits, no leading zero, each component at most 9007199254740991: `+err.Error())
				} else {
					s.b.d.Version = ver
				}
			}
		}
		if d != nil {
			return d
		}
	}
	return nil
}

func (s *builder) defs(n *node) *Diagnostic {
	if d := s.wantKind(n, kObject, `"$defs"`); d != nil {
		return d
	}
	for _, m := range n.members {
		if !isTypeName(m.key.str) {
			return s.diag(m.key.start, RuleNamePattern, typeNamePattern, "a named type's name must match "+typeNamePattern)
		}
		t, d := s.namedType(m)
		if d != nil {
			return d
		}
		s.b.d.Types = append(s.b.d.Types, t)
	}
	return nil
}

func (s *builder) namedType(m *member) (NamedType, *Diagnostic) {
	n := m.value
	t := NamedType{Name: m.key.str, at: m.key.start}
	shape := func(at int, why string) (NamedType, *Diagnostic) {
		return t, s.diag(at, RuleNamedTypeShape, "a closed struct or a string enum",
			"the named type "+canonString(t.Name)+" must be a closed struct or a string enum: "+why)
	}
	if n.kind != kObject {
		return shape(n.start, "it is "+jsonTypeName(n))
	}
	typ := n.get("type")
	if n.get("enum") != nil || (typ != nil && typ.kind == kString && typ.str == "string") {
		t.Kind = Enum
		if d := s.members(n, "an enum", []string{"enum", "type"}, []string{"enum", "type"}); d != nil {
			return t, d
		}
		if typ.kind != kString || typ.str != "string" {
			return shape(typ.start, `an enum's "type" is "string"`)
		}
		vals := n.get("enum")
		if d := s.wantKind(vals, kArray, `"enum"`); d != nil {
			return t, d
		}
		if len(vals.elems) == 0 {
			return shape(vals.start, `"enum" must be a list of at least one string`)
		}
		for _, v := range vals.elems {
			if v.kind != kString {
				return shape(v.start, "an enum value must be a string")
			}
			t.Values = append(t.Values, v.str)
		}
		return t, nil
	}
	// An entry is a struct once it says so: "properties",
	// "additionalProperties" or "type": "object". An object with none of
	// these, and none of an enum's marks above, identifies neither kind, so
	// no member can be called missing from it.
	if n.get("properties") == nil && n.get("additionalProperties") == nil &&
		(typ == nil || typ.kind != kString || typ.str != "object") {
		return shape(n.start, "it holds neither an enum's \"enum\" nor a struct's \"properties\", \"additionalProperties\" or \"type\": \"object\"")
	}
	t.Kind = Struct
	if typ != nil && (typ.kind != kString || typ.str != "object") {
		return shape(typ.start, `a struct's "type" is "object"`)
	}
	if d := s.members(n, "a struct", []string{"additionalProperties", "properties", "required", "type"},
		[]string{"additionalProperties", "properties", "type"}); d != nil {
		return t, d
	}
	if ap := n.get("additionalProperties"); ap.kind != kFalse {
		return shape(ap.start, `a struct is closed and says so: "additionalProperties": false`)
	}
	required := map[string]bool{}
	if req := n.get("required"); req != nil {
		if d := s.wantKind(req, kArray, `"required"`); d != nil {
			return t, d
		}
		for _, e := range req.elems {
			if d := s.memberName(e, "a required field's name"); d != nil {
				return t, d
			}
			required[e.str] = true
			s.b.required[t.Name] = append(s.b.required[t.Name], requiredEntry{e.str, e.start})
		}
	}
	props := n.get("properties")
	if d := s.wantKind(props, kObject, `"properties"`); d != nil {
		return t, d
	}
	for _, f := range props.members {
		if !isMemberName(f.key.str) {
			return t, s.diag(f.key.start, RuleNamePattern, memberNamePattern, "a field's name must match "+memberNamePattern)
		}
		ft, d := s.typ(f.value)
		if d != nil {
			return t, d
		}
		t.Fields = append(t.Fields, Field{Name: f.key.str, Type: ft, Required: required[f.key.str], at: f.key.start})
	}
	return t, nil
}

func (s *builder) errors(n *node) *Diagnostic {
	if d := s.wantKind(n, kObject, `"errors"`); d != nil {
		return d
	}
	for _, m := range n.members {
		if !isTypeName(m.key.str) {
			return s.diag(m.key.start, RuleNamePattern, typeNamePattern, "a declared error's name must match "+typeNamePattern)
		}
		e := DeclaredError{Name: m.key.str, at: m.key.start}
		if d := s.wantKind(m.value, kObject, "a declared error"); d != nil {
			return d
		}
		if d := s.members(m.value, "a declared error", []string{"details"}, nil); d != nil {
			return d
		}
		if det := m.value.get("details"); det != nil {
			t, d := s.typ(det)
			if d != nil {
				return d
			}
			if t.Nullable {
				return s.diag(det.start, RuleNullableDetails, "a details type that is not nullable",
					"details absent and details null are the same thing, so the details type of "+
						canonString(e.Name)+" is not nullable; remove the null")
			}
			e.Details = &t
		}
		s.b.d.Errors = append(s.b.d.Errors, e)
	}
	return nil
}

func (s *builder) methods(n *node) *Diagnostic {
	if d := s.wantKind(n, kArray, `"methods"`); d != nil {
		return d
	}
	for _, mn := range n.elems {
		if d := s.wantKind(mn, kObject, "a method"); d != nil {
			return d
		}
		if d := s.members(mn, "a method", []string{"errors", "name", "params", "result"}, []string{"name", "params"}); d != nil {
			return d
		}
		var m Method
		var info methodInfo
		for _, mm := range mn.members {
			v := mm.value
			switch mm.key.str {
			case "errors":
				if d := s.wantKind(v, kArray, `a method's "errors"`); d != nil {
					return d
				}
				for _, e := range v.elems {
					if d := s.typeName(e, "an error's name"); d != nil {
						return d
					}
					m.Errors = append(m.Errors, e.str)
					info.errorAt = append(info.errorAt, e.start)
				}
			case "name":
				if d := s.memberName(v, "a method's name"); d != nil {
					return d
				}
				m.Name = v.str
				info.nameAt = v.start
			case "params":
				if d := s.wantKind(v, kArray, `"params"`); d != nil {
					return d
				}
				for _, pn := range v.elems {
					p, nameAt, def, d := s.param(pn)
					if d != nil {
						return d
					}
					m.Params = append(m.Params, p)
					info.paramName = append(info.paramName, nameAt)
					info.defaults = append(info.defaults, def)
				}
			case "result":
				t, d := s.typ(v)
				if d != nil {
					return d
				}
				m.Result = &t
			}
		}
		s.b.d.Methods = append(s.b.d.Methods, m)
		s.b.methods = append(s.b.methods, info)
	}
	return nil
}

func (s *builder) param(n *node) (Param, int, *node, *Diagnostic) {
	var p Param
	if d := s.wantKind(n, kObject, "a parameter"); d != nil {
		return p, 0, nil, d
	}
	if d := s.members(n, "a parameter", []string{"default", "name", "schema"}, []string{"name", "schema"}); d != nil {
		return p, 0, nil, d
	}
	name := n.get("name")
	if d := s.memberName(name, "a parameter's name"); d != nil {
		return p, 0, nil, d
	}
	p.Name = name.str
	// Members in file order: "default" is checked by step 4, then "schema".
	t, d := s.typ(n.get("schema"))
	if d != nil {
		return p, 0, nil, d
	}
	p.Schema = t
	def := n.get("default")
	if def != nil {
		p.Default = compact(def)
	}
	return p, name.start, def, nil
}

// compact writes a value as compact RFC 8785 JSON (the node is canonical:
// keys already sorted).
func compact(n *node) []byte {
	var b bytes.Buffer
	var write func(n *node)
	write = func(n *node) {
		switch n.kind {
		case kObject:
			b.WriteByte('{')
			for i, m := range n.members {
				if i > 0 {
					b.WriteByte(',')
				}
				b.WriteString(canonString(m.key.str))
				b.WriteByte(':')
				write(m.value)
			}
			b.WriteByte('}')
		case kArray:
			b.WriteByte('[')
			for i, e := range n.elems {
				if i > 0 {
					b.WriteByte(',')
				}
				write(e)
			}
			b.WriteByte(']')
		default:
			b.WriteString(tokenText(n))
		}
	}
	write(n)
	return b.Bytes()
}

// typ reads one type (§4 of wire/interface.md).
func (s *builder) typ(n *node) (Type, *Diagnostic) {
	t := Type{at: n.start}
	bad := func(at int, why string) (Type, *Diagnostic) {
		return t, s.diag(at, RuleTypeShape, "a type of the format",
			"this is not a type of the format: "+why)
	}
	if n.kind != kObject {
		return bad(n.start, "a type is an object, not "+jsonTypeName(n))
	}
	if ref := n.getMember("$ref"); ref != nil {
		if len(n.members) != 1 {
			return bad(n.start, `a reference is exactly {"$ref": "#/$defs/<Name>"}`)
		}
		return s.ref(t, ref.value)
	}
	if pair := n.get("anyOf"); pair != nil {
		if len(n.members) != 1 || pair.kind != kArray || len(pair.elems) != 2 || !isNullType(pair.elems[1]) ||
			pair.elems[0].kind != kObject || len(pair.elems[0].members) != 1 || pair.elems[0].get("$ref") == nil {
			return bad(n.start, `anyOf appears only as {"anyOf": [{"$ref": "#/$defs/<Name>"}, {"type": "null"}]}`)
		}
		t, d := s.ref(t, pair.elems[0].get("$ref"))
		t.Nullable = true
		return t, d
	}
	typ := n.get("type")
	ap := n.get("additionalProperties")
	// "properties", "enum" and "additionalProperties": false each mark a
	// struct or an enum written in place: only a struct says it is closed
	// with false, so the marker is enough even when "type" is absent or is
	// not "object". A map's "additionalProperties" is a type; any other value
	// there (true included) is a malformed map, which the map branch below
	// reports as type-shape.
	if n.get("enum") != nil || n.get("properties") != nil || (ap != nil && ap.kind == kFalse) {
		return t, s.diag(n.start, RuleInlineNamed, `{"$ref": "#/$defs/<Name>"}`,
			"a struct or an enum is written in \"$defs\" and referred to by \"$ref\"; move it there")
	}
	if typ == nil {
		return bad(n.start, `a type has "type", "$ref" or "anyOf"`)
	}
	base := ""
	switch {
	case typ.kind == kString:
		base = typ.str
	case typ.kind == kArray && len(typ.elems) == 2 && typ.elems[0].kind == kString &&
		typ.elems[1].kind == kString && typ.elems[1].str == "null" && typ.elems[0].str != "null":
		base = typ.elems[0].str
		t.Nullable = true
	default:
		return bad(typ.start, `"type" is one type name, or a type name and "null"`)
	}
	var allowed []string
	switch base {
	case "boolean", "integer", "number":
		t.Kind = map[string]Kind{"boolean": Boolean, "integer": Integer, "number": Number}[base]
		allowed = []string{"type"}
	case "string":
		t.Kind = String
		allowed = []string{"contentEncoding", "type"}
		if enc := n.get("contentEncoding"); enc != nil {
			if enc.kind != kString || enc.str != "base64" {
				return bad(enc.start, `the only encoding is "base64"`)
			}
			t.Kind = Bytes
		}
	case "array":
		t.Kind = List
		allowed = []string{"items", "type"}
		if n.get("items") == nil {
			return bad(n.start, `a list has "items"`)
		}
	case "object":
		t.Kind = Map
		allowed = []string{"additionalProperties", "type"}
		if ap == nil {
			return bad(n.start, `a map has "additionalProperties", the type of its values`)
		}
		if ap.kind != kObject {
			return bad(ap.start, `a map's "additionalProperties" is the type of its values, an object, not `+jsonTypeName(ap))
		}
	default:
		return bad(typ.start, canonString(base)+" is not a type of the format")
	}
	for _, m := range n.members {
		if !contains(allowed, m.key.str) {
			return bad(m.key.start, "the keyword "+canonString(m.key.str)+" is not allowed here")
		}
		if m.key.str == "items" || m.key.str == "additionalProperties" {
			e, d := s.typ(m.value)
			if d != nil {
				return t, d
			}
			t.Elem = &e
		}
	}
	return t, nil
}

func (s *builder) ref(t Type, v *node) (Type, *Diagnostic) {
	if d := s.wantKind(v, kString, `"$ref"`); d != nil {
		return t, d
	}
	if len(v.str) <= len(refPrefix) || v.str[:len(refPrefix)] != refPrefix || !isTypeName(v.str[len(refPrefix):]) {
		return t, s.diag(v.start, RuleNamePattern, "#/$defs/<Name>",
			`a reference is "#/$defs/<Name>", the name matching `+typeNamePattern)
	}
	t.Kind = Ref
	t.Ref = v.str[len(refPrefix):]
	t.refAt = v.start
	return t, nil
}
