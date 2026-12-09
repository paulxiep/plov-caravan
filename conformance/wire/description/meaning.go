package description

import (
	"encoding/base64"
	"math"
	"strings"
)

// This file is step 4: what a description means. References are resolved by
// name and never expanded, and each named type is visited once. Every fault
// found is a candidate; the one earliest in the file is reported.

type checker struct {
	data  []byte
	b     *built
	types map[string]*NamedType
	errs  map[string]*DeclaredError
	found []*Diagnostic
}

func (c *checker) add(at int, rule, expected, message string) {
	c.found = append(c.found, newDiag(c.data, at, rule, expected, message))
}

func meaning(data []byte, b *built) *Diagnostic {
	c := &checker{data: data, b: b, types: map[string]*NamedType{}, errs: map[string]*DeclaredError{}}
	d := b.d
	for i := range d.Types {
		c.types[d.Types[i].Name] = &d.Types[i]
	}
	for i := range d.Errors {
		c.errs[d.Errors[i].Name] = &d.Errors[i]
	}
	c.names()
	c.references()
	c.fields()
	c.cycles()
	c.unused()
	c.defaults()
	var first *Diagnostic
	for _, f := range c.found {
		if first == nil || f.Offset < first.Offset {
			first = f
		}
	}
	return first
}

// camelCase splits a name at every '_', drops empty parts, keeps the first
// part, upper-cases the first character of each following part and joins them.
func camelCase(name string) string {
	var b strings.Builder
	first := true
	for _, part := range strings.Split(name, "_") {
		if part == "" {
			continue
		}
		if first {
			b.WriteString(part)
			first = false
			continue
		}
		b.WriteString(strings.ToUpper(part[:1]))
		b.WriteString(part[1:])
	}
	return b.String()
}

// scope checks one scope's names for equal names and equal camelCase forms.
type scope struct {
	c     *checker
	what  string
	exact bool // equal names are possible (not keys of one object)
	names map[string]bool
	camel map[string]string
}

func (c *checker) scope(what string, exact bool) *scope {
	return &scope{c: c, what: what, exact: exact, names: map[string]bool{}, camel: map[string]string{}}
}

func (s *scope) see(name string, at int) {
	if s.exact && s.names[name] {
		s.c.add(at, RuleDuplicateName, "no second "+canonString(name),
			s.what+" "+canonString(name)+" is declared twice; rename or remove one")
		return
	}
	s.names[name] = true
	form := camelCase(name)
	if other, ok := s.camel[form]; ok {
		s.c.add(at, RuleCamelCollision, "a name whose camelCase form is not "+canonString(form),
			s.what+" "+canonString(name)+" and "+canonString(other)+" have one camelCase form, "+
				canonString(form)+"; rename one")
		return
	}
	s.camel[form] = name
}

func (c *checker) names() {
	d := c.b.d
	methods := c.scope("the method", true)
	for i, m := range d.Methods {
		info := c.b.methods[i]
		methods.see(m.Name, info.nameAt)
		params := c.scope("the parameter", true)
		for j, p := range m.Params {
			params.see(p.Name, info.paramName[j])
		}
	}
	for _, t := range d.Types {
		fields := c.scope("the field", false)
		for _, f := range t.Fields {
			fields.see(f.Name, f.at)
		}
	}
	for _, e := range d.Errors {
		if _, ok := c.types[e.Name]; ok {
			c.add(e.at, RuleDuplicateName, "no second "+canonString(e.Name),
				"the error "+canonString(e.Name)+" has the name of a named type; rename one")
		}
	}
}

// eachType calls fn for t and every type inside it (list elements, map values).
func eachType(t *Type, fn func(*Type)) {
	for ; t != nil; t = t.Elem {
		fn(t)
	}
}

// allTypes calls fn for every type the description writes.
func (c *checker) allTypes(fn func(*Type)) {
	d := c.b.d
	for i := range d.Types {
		for j := range d.Types[i].Fields {
			eachType(&d.Types[i].Fields[j].Type, fn)
		}
	}
	for i := range d.Errors {
		eachType(d.Errors[i].Details, fn)
	}
	for i := range d.Methods {
		for j := range d.Methods[i].Params {
			eachType(&d.Methods[i].Params[j].Schema, fn)
		}
		eachType(d.Methods[i].Result, fn)
	}
}

func (c *checker) references() {
	c.allTypes(func(t *Type) {
		if t.Kind == Ref && c.types[t.Ref] == nil {
			c.add(t.refAt, RuleDanglingReference, `a name in "$defs"`,
				"the reference names "+canonString(t.Ref)+", which \"$defs\" does not declare; declare it or correct the name")
		}
	})
	for i, m := range c.b.d.Methods {
		for j, e := range m.Errors {
			if c.errs[e] == nil {
				c.add(c.b.methods[i].errorAt[j], RuleDanglingError, `a name in "errors"`,
					"the method lists "+canonString(e)+", which \"errors\" does not declare; declare it or correct the name")
			}
		}
	}
}

func (c *checker) fields() {
	for _, t := range c.b.d.Types {
		if t.Kind != Struct {
			continue
		}
		has := map[string]bool{}
		for _, f := range t.Fields {
			has[f.Name] = true
			if !f.Required && !f.Type.Nullable {
				c.add(f.at, RuleOmittableNullable, "a nullable type, or "+canonString(f.Name)+` in "required"`,
					"the field "+canonString(f.Name)+" may be left out, so its type must be nullable (absent means null); make the type nullable or list the field in \"required\"")
			}
		}
		for _, r := range c.b.required[t.Name] {
			if !has[r.name] {
				c.add(r.at, RuleUnknownRequired, "no "+canonString(r.name),
					"\"required\" lists "+canonString(r.name)+", which \"properties\" does not have; remove it or add the field")
			}
		}
	}
}

// cycles finds a cycle of required, non-null struct fields: such a struct
// has no finite value. Tarjan's algorithm, each named type visited once.
func (c *checker) cycles() {
	type edge struct {
		to   string
		at   int
		from string
		name string
	}
	edges := map[string][]edge{}
	for _, t := range c.b.d.Types {
		for _, f := range t.Fields {
			if f.Required && f.Type.Kind == Ref && !f.Type.Nullable {
				if target := c.types[f.Type.Ref]; target != nil && target.Kind == Struct {
					edges[t.Name] = append(edges[t.Name], edge{f.Type.Ref, f.Type.refAt, t.Name, f.Name})
				}
			}
		}
	}
	index := map[string]int{}
	low := map[string]int{}
	comp := map[string]int{}
	onStack := map[string]bool{}
	var stack []string
	next, comps := 0, 0
	var visit func(v string)
	visit = func(v string) {
		index[v], low[v] = next, next
		next++
		stack = append(stack, v)
		onStack[v] = true
		for _, e := range edges[v] {
			if _, seen := index[e.to]; !seen {
				visit(e.to)
				low[v] = min(low[v], low[e.to])
			} else if onStack[e.to] {
				low[v] = min(low[v], index[e.to])
			}
		}
		if low[v] == index[v] {
			for {
				w := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				onStack[w] = false
				comp[w] = comps
				if w == v {
					break
				}
			}
			comps++
		}
	}
	for _, t := range c.b.d.Types {
		if _, seen := index[t.Name]; !seen {
			visit(t.Name)
		}
	}
	for _, t := range c.b.d.Types {
		for _, e := range edges[t.Name] {
			if comp[e.from] == comp[e.to] {
				c.add(e.at, RuleRequiredCycle, "a list, a map or a nullable reference",
					"the required, non-null field "+e.from+"."+e.name+" refers to "+e.to+
						", which leads back to "+e.from+" through required, non-null fields, so no finite value exists; make one field on the cycle a list, a map or a nullable reference")
			}
		}
	}
}

func (c *checker) unused() {
	d := c.b.d
	reached := map[string]bool{}
	var queue []string
	visit := func(t *Type) {
		eachType(t, func(t *Type) {
			if t.Kind == Ref && !reached[t.Ref] && c.types[t.Ref] != nil {
				reached[t.Ref] = true
				queue = append(queue, t.Ref)
			}
		})
	}
	for i := range d.Methods {
		for j := range d.Methods[i].Params {
			visit(&d.Methods[i].Params[j].Schema)
		}
		visit(d.Methods[i].Result)
	}
	for i := range d.Errors {
		visit(d.Errors[i].Details)
	}
	for len(queue) > 0 {
		t := c.types[queue[0]]
		queue = queue[1:]
		for i := range t.Fields {
			visit(&t.Fields[i].Type)
		}
	}
	for _, t := range d.Types {
		if !reached[t.Name] {
			c.add(t.at, RuleUnusedType, "no "+canonString(t.Name),
				"the named type "+canonString(t.Name)+" is reached from no method or declared error; remove it")
		}
	}
	listed := map[string]bool{}
	for _, m := range d.Methods {
		for _, e := range m.Errors {
			listed[e] = true
		}
	}
	for _, e := range d.Errors {
		if !listed[e.Name] {
			c.add(e.at, RuleUnusedError, "no "+canonString(e.Name),
				"the error "+canonString(e.Name)+" is listed by no method; remove it or list it")
		}
	}
}

func (c *checker) defaults() {
	for i, m := range c.b.d.Methods {
		info := c.b.methods[i]
		for j, p := range m.Params {
			def := info.defaults[j]
			if def == nil {
				continue
			}
			if bad, why := c.valid(def, p.Schema); bad != nil {
				want := "a value of type " + c.describe(p.Schema)
				c.add(bad.start, RuleDefaultInvalid, want,
					"the default of "+canonString(p.Name)+" is not a value of its type: "+why+"; write "+want)
			}
		}
	}
}

func (c *checker) describe(t Type) string {
	var s string
	switch t.Kind {
	case List:
		s = "list of " + c.describe(*t.Elem)
	case Map:
		s = "map of " + c.describe(*t.Elem)
	case Ref:
		s = t.Ref
	default:
		s = t.Kind.String()
	}
	if t.Nullable {
		s = "nullable " + s
	}
	return s
}

const maxSafeInteger = 1<<53 - 1

// valid checks a default against its type and returns the first value that
// is not valid, with the reason.
func (c *checker) valid(v *node, t Type) (*node, string) {
	if v.kind == kNull {
		if t.Nullable {
			return nil, ""
		}
		return v, "null, for a type that is not nullable"
	}
	switch t.Kind {
	case Boolean:
		if v.kind != kTrue && v.kind != kFalse {
			return v, jsonTypeName(v) + " where a boolean belongs"
		}
	case Integer:
		if v.kind != kNumber {
			return v, jsonTypeName(v) + " where an integer belongs"
		}
		if v.num != math.Trunc(v.num) {
			return v, "a number that is not an integer"
		}
		if math.Abs(v.num) > maxSafeInteger {
			return v, "an integer outside ±(2^53−1)"
		}
	case Number:
		if v.kind != kNumber {
			return v, jsonTypeName(v) + " where a number belongs"
		}
	case String:
		if v.kind != kString {
			return v, jsonTypeName(v) + " where a string belongs"
		}
	case Bytes:
		if v.kind != kString {
			return v, jsonTypeName(v) + " where bytes (a base64 string) belong"
		}
		if strings.ContainsAny(v.str, "\r\n") {
			return v, "bytes that are not padded standard base64"
		}
		if _, err := base64.StdEncoding.Strict().DecodeString(v.str); err != nil {
			return v, "bytes that are not padded standard base64"
		}
	case List:
		if v.kind != kArray {
			return v, jsonTypeName(v) + " where a list belongs"
		}
		for _, e := range v.elems {
			if bad, why := c.valid(e, *t.Elem); bad != nil {
				return bad, why
			}
		}
	case Map:
		if v.kind != kObject {
			return v, jsonTypeName(v) + " where a map belongs"
		}
		for _, m := range v.members {
			if bad, why := c.valid(m.value, *t.Elem); bad != nil {
				return bad, why
			}
		}
	case Ref:
		nt := c.types[t.Ref]
		if nt == nil {
			return nil, "" // a dangling reference, reported as such
		}
		if nt.Kind == Enum {
			if v.kind != kString {
				return v, jsonTypeName(v) + " where a value of the enum " + nt.Name + " belongs"
			}
			for _, x := range nt.Values {
				if x == v.str {
					return nil, ""
				}
			}
			return v, canonString(v.str) + " is not a value of the enum " + nt.Name
		}
		if v.kind != kObject {
			return v, jsonTypeName(v) + " where the struct " + nt.Name + " belongs"
		}
		for _, m := range v.members {
			var field *Field
			for i := range nt.Fields {
				if nt.Fields[i].Name == m.key.str {
					field = &nt.Fields[i]
				}
			}
			if field == nil {
				return m.key, "the struct " + nt.Name + " has no field " + canonString(m.key.str)
			}
			if bad, why := c.valid(m.value, field.Type); bad != nil {
				return bad, why
			}
		}
		for _, f := range nt.Fields {
			if f.Required && v.get(f.Name) == nil {
				return v, "the struct " + nt.Name + " requires the field " + canonString(f.Name)
			}
		}
	}
	return nil, ""
}
