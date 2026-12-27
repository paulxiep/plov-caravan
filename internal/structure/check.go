package structure

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
)

// Failure is one thing wrong with a value.
type Failure struct {
	// Pointer is the JSON Pointer of the place in the value. For an unknown or
	// a missing member it is that of the object, and Member names the member.
	Pointer string
	// Keyword is the schema keyword that failed, for example "pattern". It is
	// empty only where the schema refuses every value.
	Keyword string
	// Location is where the keyword stands in the schema, as a fragment, for
	// example "#/$defs/id/pattern". For a failure of a choice between
	// alternatives it is the location of the choice, whatever the keyword.
	Location string
	// Member is the unknown or the missing member. It is empty otherwise.
	Member string
	// Want is what the keyword expected: the types, the listed values, the
	// pattern or the bound. For a failure of a choice between objects it is the
	// members of which exactly one must be present. A listed value that is not
	// a string is given as its JSON. It is nil where Member says it all. Failures
	// share it, so it must not be changed.
	Want []string
}

// Check returns what is wrong with value, or nil when the schema accepts it.
//
// The value is JSON as encoding/json decodes it into an any with
// json.Decoder.UseNumber, so that each number is a json.Number, or one built
// from maps, lists and Go integers. A float64 has lost digits before the schema
// sees it: a number such as 1.00000000000000000000001 would pass as an integer.
//
// The caller must already have refused a number too large for a float64. The
// validator writes a number out in full, so one with a large exponent, such as
// 1e999999, is slow to judge.
func (s *Schema) Check(value any) []Failure {
	err := s.compiled.Validate(value)
	if err == nil {
		return nil
	}
	var out []Failure
	var ve *jsonschema.ValidationError
	if errors.As(err, &ve) {
		c := conversion{locations: map[[2]string]string{}, wants: map[string][]string{}}
		c.leaves(ve)
		out = slices.Concat(c.out...)
	}
	if len(out) == 0 {
		// A refusal must never read as an acceptance, so one that gives no
		// detail is still a failure, of the whole value.
		return []Failure{{Location: "#"}}
	}
	slices.SortFunc(out, compare)
	return slices.CompactFunc(out, func(a, b Failure) bool { return compare(a, b) == 0 })
}

func compare(a, b Failure) int {
	return cmp.Or(
		cmp.Compare(a.Pointer, b.Pointer),
		cmp.Compare(a.Keyword, b.Keyword),
		cmp.Compare(a.Member, b.Member),
		cmp.Compare(a.Location, b.Location),
	)
}

// conversion turns the validator's tree of errors into failures. A value can
// have very many of them, with a few causes in the schema, so what repeats is
// made once, and each part of the tree is let go when it is done with.
type conversion struct {
	// The failures so far, in lists of a bounded size: one list that grows would be
	// copied again and again, and be there twice while the tree still is.
	out       [][]Failure
	locations map[[2]string]string // by the URL of a schema object and the keyword
	wants     map[string][]string  // by location, or for a choice by what they are
	last      []string             // the place the last pointer was made for
	pointer   string
}

// add takes one more failure.
func (c *conversion) add(f Failure) {
	last := len(c.out) - 1
	if last < 0 || len(c.out[last]) == cap(c.out[last]) {
		size := 4
		if last >= 0 {
			size = min(4*cap(c.out[last]), 1024)
		}
		c.out, last = append(c.out, make([]Failure, 0, size)), last+1
	}
	c.out[last] = append(c.out[last], f)
}

func (c *conversion) at(e *jsonschema.ValidationError) string {
	if c.last == nil || !slices.Equal(c.last, e.InstanceLocation) {
		c.last, c.pointer = e.InstanceLocation, pointer(e.InstanceLocation)
	}
	return c.pointer
}

func (c *conversion) location(e *jsonschema.ValidationError, keyword string) string {
	key := [2]string{e.SchemaURL, keyword}
	known, ok := c.locations[key]
	if !ok {
		known = location(e, keyword)
		c.locations[key] = known
	}
	return known
}

// leaves reduces a tree to its failures. Nothing of the tree is left after it.
func (c *conversion) leaves(e *jsonschema.ValidationError) {
	switch k := e.ErrorKind.(type) {
	case *kind.Schema, *kind.Group, *kind.Reference, *kind.AllOf:
		for i, x := range e.Causes {
			c.leaves(x)
			e.Causes[i] = nil
		}
	case *kind.OneOf:
		c.choice(e)
		e.Causes = nil
	case *kind.AdditionalProperties:
		c.members(e, "additionalProperties", "additionalProperties", k.Properties, nil)
	case *kind.Required:
		c.members(e, "required", "required", k.Missing, nil)
	case *kind.InvalidJsonValue:
		c.add(Failure{Pointer: c.at(e), Keyword: "type", Location: c.location(e, "type")})
	default:
		f := Failure{Pointer: c.at(e)}
		if path := k.KeywordPath(); len(path) > 0 {
			f.Keyword = path[0]
		}
		f.Location = c.location(e, f.Keyword)
		// One keyword of the schema expects the same of every value.
		expected, ok := c.wants[f.Location]
		if !ok {
			expected = want(k)
			c.wants[f.Location] = expected
		}
		f.Want = expected
		c.add(f)
	}
}

// same returns one slice for all that are equal.
func (c *conversion) same(want []string) []string {
	if len(want) == 0 {
		return want
	}
	key := fmt.Sprintf("%q", want)
	if known, ok := c.wants[key]; ok {
		return known
	}
	c.wants[key] = want
	return want
}

// members adds a failure for each of some names. The location is that of the
// keyword at, which is not always the one that failed.
func (c *conversion) members(e *jsonschema.ValidationError, keyword, at string, names, want []string) {
	if len(names) == 0 {
		return
	}
	pointer, loc := c.at(e), c.location(e, at)
	for _, n := range names {
		c.add(Failure{Pointer: pointer, Keyword: keyword, Location: loc, Member: n, Want: want})
	}
}

// alternative is one branch of a failed oneOf, with what it says of the value
// itself, as against the places below it.
type alternative struct {
	err     *jsonschema.ValidationError
	types   []string // the types it wanted, when the value has another
	missing []string
	unknown []string
}

// inspect collects what e says of the value depth tokens below the root.
func (a *alternative) inspect(e *jsonschema.ValidationError, depth int) {
	if len(e.InstanceLocation) != depth {
		return
	}
	switch k := e.ErrorKind.(type) {
	case *kind.Group, *kind.Reference, *kind.AllOf:
		for _, c := range e.Causes {
			a.inspect(c, depth)
		}
	case *kind.Type:
		a.types = append(a.types, k.Want...)
	case *kind.Required:
		a.missing = append(a.missing, k.Missing...)
	case *kind.AdditionalProperties:
		a.unknown = append(a.unknown, k.Properties...)
	}
}

// choice adds the failures of a oneOf, as the package comment states them.
func (c *conversion) choice(e *jsonschema.ValidationError) {
	failed := Failure{Pointer: c.at(e), Keyword: "oneOf", Location: c.location(e, "oneOf")}

	var fit []alternative // those of the value's JSON type
	var types []string
	for _, x := range e.Causes {
		a := alternative{err: x}
		a.inspect(x, len(e.InstanceLocation))
		if len(a.types) > 0 {
			types = append(types, a.types...)
			continue
		}
		fit = append(fit, a)
	}
	switch {
	case len(e.Causes) == 0: // the value matches more than one alternative
		c.add(failed)
		return
	case len(fit) == 0:
		failed.Keyword, failed.Want = "type", c.same(set(types))
		c.add(failed)
		return
	case len(fit) == 1:
		c.leaves(fit[0].err)
		return
	}

	var present []alternative // those whose required members are there
	var names []string
	unknown := slices.Clone(fit[0].unknown)
	for _, a := range fit {
		if len(a.missing) == 0 {
			present = append(present, a)
		}
		// A member another alternative requires is unknown to this one.
		names = append(append(names, a.missing...), a.unknown...)
		here := setOf(a.unknown)
		unknown = slices.DeleteFunc(unknown, func(n string) bool { return !here[n] })
	}
	if len(present) == 1 {
		c.leaves(present[0].err)
		return
	}
	nowhere := setOf(unknown)
	names = slices.DeleteFunc(names, func(n string) bool { return nowhere[n] })
	failed.Want = c.same(set(names))
	c.members(e, "additionalProperties", "oneOf", unknown, failed.Want)
	if len(present) > 1 || len(unknown) == 0 {
		c.add(failed)
	}
}

func setOf(names []string) map[string]bool {
	out := map[string]bool{}
	for _, n := range names {
		out[n] = true
	}
	return out
}

func set(names []string) []string {
	names = slices.Clone(names)
	slices.Sort(names)
	return slices.Compact(names)
}

// want returns what a keyword expected, where the validator says.
func want(k jsonschema.ErrorKind) []string {
	switch k := k.(type) {
	case *kind.Type:
		return k.Want
	case *kind.Enum:
		var out []string
		for _, v := range k.Want {
			out = append(out, text(v))
		}
		return out
	case *kind.Const:
		return []string{text(k.Want)}
	case *kind.Pattern:
		return []string{k.Want}
	case *kind.Minimum:
		return []string{k.Want.RatString()}
	case *kind.Maximum:
		return []string{k.Want.RatString()}
	case *kind.MinProperties:
		return []string{text(k.Want)}
	case *kind.MaxLength:
		return []string{text(k.Want)}
	}
	return nil
}

func text(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}

// location returns the fragment of the schema at which a keyword of e stands.
func location(e *jsonschema.ValidationError, keyword string) string {
	_, fragment, _ := strings.Cut(e.SchemaURL, "#")
	if keyword == "" {
		return "#" + fragment
	}
	return "#" + fragment + "/" + keyword
}

var pointerEscapes = strings.NewReplacer("~", "~0", "/", "~1")

func pointer(tokens []string) string {
	size := 0
	for _, t := range tokens {
		size += 1 + len(t)
	}
	var b strings.Builder
	b.Grow(size)
	for _, t := range tokens {
		b.WriteByte('/')
		b.WriteString(pointerEscapes.Replace(t))
	}
	return b.String()
}
