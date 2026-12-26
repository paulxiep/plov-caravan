package structure

import (
	"cmp"
	"encoding/json"
	"errors"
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
	// a string is given as its JSON. It is nil where Member says it all.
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
		out = leaves(ve)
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

// leaves reduces the validator's tree of errors to its failures.
func leaves(e *jsonschema.ValidationError) []Failure {
	at := pointer(e.InstanceLocation)
	switch k := e.ErrorKind.(type) {
	case *kind.Schema, *kind.Group, *kind.Reference, *kind.AllOf:
		var out []Failure
		for _, c := range e.Causes {
			out = append(out, leaves(c)...)
		}
		return out
	case *kind.OneOf:
		return choice(e)
	case *kind.AdditionalProperties:
		return members(at, "additionalProperties", location(e, "additionalProperties"), k.Properties, nil)
	case *kind.Required:
		return members(at, "required", location(e, "required"), k.Missing, nil)
	case *kind.InvalidJsonValue:
		return []Failure{{Pointer: at, Keyword: "type", Location: location(e, "type")}}
	}
	f := Failure{Pointer: at, Want: want(e.ErrorKind)}
	if path := e.ErrorKind.KeywordPath(); len(path) > 0 {
		f.Keyword = path[0]
	}
	f.Location = location(e, f.Keyword)
	return []Failure{f}
}

func members(at, keyword, loc string, names, want []string) []Failure {
	var out []Failure
	for _, n := range names {
		out = append(out, Failure{Pointer: at, Keyword: keyword, Location: loc, Member: n, Want: want})
	}
	return out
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

// choice returns the failures of a oneOf, as the package comment states them.
func choice(e *jsonschema.ValidationError) []Failure {
	at, loc := pointer(e.InstanceLocation), location(e, "oneOf")
	failed := Failure{Pointer: at, Keyword: "oneOf", Location: loc}

	var fit []alternative // those of the value's JSON type
	var types []string
	for _, c := range e.Causes {
		a := alternative{err: c}
		a.inspect(c, len(e.InstanceLocation))
		if len(a.types) > 0 {
			types = append(types, a.types...)
			continue
		}
		fit = append(fit, a)
	}
	switch {
	case len(e.Causes) == 0: // the value matches more than one alternative
		return []Failure{failed}
	case len(fit) == 0:
		return []Failure{{Pointer: at, Keyword: "type", Location: loc, Want: set(types)}}
	case len(fit) == 1:
		return leaves(fit[0].err)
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
		unknown = slices.DeleteFunc(unknown, func(n string) bool { return !slices.Contains(a.unknown, n) })
	}
	if len(present) == 1 {
		return leaves(present[0].err)
	}
	names = slices.DeleteFunc(names, func(n string) bool { return slices.Contains(unknown, n) })
	failed.Want = set(names)
	out := members(at, "additionalProperties", loc, unknown, failed.Want)
	if len(present) > 1 || len(out) == 0 {
		out = append(out, failed)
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
	var b strings.Builder
	for _, t := range tokens {
		b.WriteByte('/')
		b.WriteString(pointerEscapes.Replace(t))
	}
	return b.String()
}
