package resolve

import (
	"reflect"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/paulxiep/caravan/definition"
	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/measure"
)

// A definition can be small in memory and very large once it is written out. A map or a
// text can be used many times and is written for each use, one byte of a text can become
// six, and the name of a wagon stands in the pointer of everything below it. So what a
// definition comes to is counted before anything writes it, its digest included, and one
// that is past a limit is refused as it is.

// extent is what a definition comes to when it is written out.
type extent struct {
	written  int // the bytes of its JSON, as encoding/json writes it
	values   int // how many values that JSON has
	pointers int // the bytes of the JSON Pointers of all of them
}

// largest is the most that a definition may come to. The values and the pointers have
// the limits of a text. The bytes have a little more: a text may write 1e9 for a number,
// which the types spell out in ten digits, and none has more. So each number can grow by
// seven bytes, and a definition from a text that was accepted is never past a limit.
var largest = extent{written: measure.MaxWritten + 1<<20, values: measure.MaxValues, pointers: measure.MaxPointers}

// sizing is one walk of a definition. It pays for each look before it looks, and stops
// where the work runs out or a limit is passed.
type sizing struct {
	work    *work
	most    extent
	of      extent
	longest int  // of the keys and the texts, in bytes
	over    bool // a limit is passed
	garbled bool // a key or a text is not UTF-8
}

// sizeOf counts what a definition comes to. The positions are no part of what a
// definition says. When the walk stopped, the counts are those up to there: then the
// size is over a limit, or the work is exhausted.
func sizeOf(d *definition.Definition, most extent, w *work) sizing {
	s := sizing{work: w, most: most}
	s.value(reflect.ValueOf(d), 0)
	return s
}

// value counts a value that stands under a pointer of a length, and says whether the walk
// may go on.
func (s *sizing) value(v reflect.Value, pointer int) bool {
	for v.Kind() == reflect.Pointer && !v.IsNil() {
		v = v.Elem()
	}
	other := "" // the name of a member beside those of v
	if name, ok := unions[v.Type()]; ok {
		switch id, detail := v.Field(0), v.Field(1); {
		case detail.IsNil():
			v = id
		case id.Len() == 0:
			v = detail.Elem()
		default:
			other = name
		}
	}
	if !s.add(extent{values: 1, pointers: pointer}) {
		return false
	}
	switch v.Kind() {
	case reflect.Pointer: // which is nil
		return s.write(len("null"))
	case reflect.String:
		return s.text(v.String())
	case reflect.Bool:
		return s.write(len(strconv.FormatBool(v.Bool())))
	case reflect.Int:
		return s.write(digits(v.Int()))
	case reflect.Struct:
		if !s.write(len("{}")) {
			return false
		}
		if other == "" {
			return s.members(v, pointer, false)
		}
		return s.write(measure.Key(other, false)) && s.value(v.Field(0), pointer+measure.Token(other)) &&
			s.members(v.Field(1).Elem(), pointer, true)
	case reflect.Slice:
		return s.list(v, pointer)
	case reflect.Map:
		return s.names(v, pointer)
	}
	s.over = true // no member of a definition is of another kind, and what is not counted is not written
	return false
}

// members counts the members of a struct that are written. With comma there is another
// before them.
func (s *sizing) members(v reflect.Value, pointer int, comma bool) bool {
	for _, m := range membersOf[v.Type()] {
		member := v.Field(m.index)
		if m.omitted && member.IsZero() {
			continue
		}
		if comma && !s.write(len(",")) {
			return false
		}
		comma = true
		if !s.write(m.key) || !s.value(member, pointer+m.token) {
			return false
		}
	}
	return true
}

func (s *sizing) list(v reflect.Value, pointer int) bool {
	if v.IsNil() {
		return s.write(len("null"))
	}
	if !s.write(len("[]")+max(v.Len()-1, 0)) || !s.items(v.Len()) {
		return false
	}
	for i := range v.Len() {
		if !s.value(v.Index(i), pointer+len("/")+digits(int64(i))) {
			return false
		}
	}
	return true
}

func (s *sizing) names(v reflect.Value, pointer int) bool {
	if v.IsNil() {
		return s.write(len("null"))
	}
	if !s.write(len("{}")+max(v.Len()-1, 0)) || !s.items(v.Len()) {
		return false
	}
	for m := v.MapRange(); m.Next(); {
		name := m.Key().String()
		if !s.text(name) || !s.write(len(":")) || !s.value(m.Value(), pointer+measure.Token(name)) {
			return false
		}
	}
	return true
}

// items says whether the walk may look at each of some items. Each is a value at least,
// so too many of them are too many before the first is looked at.
func (s *sizing) items(n int) bool {
	if s.of.values+n > s.most.values {
		s.over = true
		return false
	}
	return s.work.pay(n)
}

// text counts a key or a text, which takes no fewer bytes than it has.
func (s *sizing) text(text string) bool {
	if s.of.written+len(text) > s.most.written {
		s.over = true
		return false
	}
	if !s.work.pay(stepsOf(len(text))) {
		return false
	}
	s.longest = max(s.longest, len(text))
	s.garbled = s.garbled || !utf8.ValidString(text)
	return s.write(len(`""`) + measure.Text(text))
}

func (s *sizing) write(bytes int) bool { return s.add(extent{written: bytes}) }

func (s *sizing) add(more extent) bool {
	s.of.written += more.written
	s.of.values += more.values
	s.of.pointers += more.pointers
	s.over = s.over || s.of.written > s.most.written || s.of.values > s.most.values || s.of.pointers > s.most.pointers
	return !s.over
}

// digits returns how many bytes a number takes in JSON.
func digits(n int64) int {
	var b [20]byte
	return len(strconv.AppendInt(b[:0], n, 10))
}

// unions are the types with two forms: a text, which is the first field, or an object,
// which is the second. One with both is written as an object that has the text as a
// member of this name.
var unions = map[reflect.Type]string{
	reflect.TypeFor[definition.Use]():                 "id",
	reflect.TypeFor[definition.CompositionOverride](): "composition",
}

// member is a field of a struct as JSON has it.
type member struct {
	index   int
	key     int  // the bytes of its key, with the quotes and the colon
	token   int  // what the key adds to a pointer
	omitted bool // it is left out when it is not stated
}

// membersOf has the members of each struct that a definition can hold. It goes by the
// types, so a member that is added to them is counted without a change here. It is not
// changed once made.
var membersOf = membersBelow(reflect.TypeFor[definition.Definition](), map[reflect.Type][]member{})

func membersBelow(t reflect.Type, of map[reflect.Type][]member) map[reflect.Type][]member {
	switch t.Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Map:
		return membersBelow(t.Elem(), of)
	case reflect.Struct:
	default:
		return of
	}
	if _, ok := of[t]; ok {
		return of
	}
	of[t] = nil
	for i := range t.NumField() {
		field := t.Field(i)
		tag, named := field.Tag.Lookup("json")
		if tag == "-" {
			continue
		}
		if named {
			name, options, _ := strings.Cut(tag, ",")
			of[t] = append(of[t], member{index: i, key: measure.Key(name, false), token: measure.Token(name), omitted: options == "omitzero"})
		}
		membersBelow(field.Type, of)
	}
	return of
}

// overLimit is the result of a call that is given a definition past a limit: one finding,
// with no facts. No text that was accepted makes such a definition, so one that has
// positions was changed since they were made, and they are not told.
func (c *check) overLimit() Result {
	c.findings, c.work = nil, &work{left: workOfFinding}
	c.raise(diag.DefinitionTooLarge, "", Subject{Kind: OfDefinition}, value(""),
		"the definition is too large: it holds more than 100,000 values, or it comes to more than 9 MiB written out as JSON, or its keys, each counted once for every value below it, come to more than 32 MiB",
		advice{whole: true, rule: "define fewer things, or shorten the long names and texts; what is used in several places counts again in each of them"})
	return Result{Findings: c.findings, Diagnostics: public(c.findings)}
}
