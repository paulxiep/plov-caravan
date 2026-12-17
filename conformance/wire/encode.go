package wire

import (
	"bytes"
	"encoding"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/paulxiep/caravan/conformance/wire/internal/jsontext"
)

// encodeMessage writes one whole message: the bytes json.Marshal would write,
// or an error where they would break the rules of wire/wire-v2.md §3, "JSON
// text". json.Marshal itself puts U+FFFD where text is not valid UTF-8 and says
// nothing, so text is checked here as it is written. Two more things are errors
// here: a type with two fields for one name (fieldsOf), of which
// json.Marshal loses one or both, and a nil interface as a map key, where it
// panics.
//
// names is how many levels of the message, from the outside, are maps whose
// keys are names of the envelope or of arguments. An error may print those;
// any other map key is data.
func encodeMessage(message map[string]any, names int) ([]byte, error) {
	w := writer{names: names}
	if err := w.value(reflect.ValueOf(message), false); err != nil {
		return nil, err
	}
	raw := w.out.Bytes()
	// What is left to find: whatever JSON an author's method wrote, two map keys
	// that have the same text, and a json.Number such as 1e999.
	if err := checkMessage(raw).first(); err != nil {
		return nil, err
	}
	return raw, nil
}

// writer goes through a value once, as json.Marshal does, and calls each
// MarshalJSON, MarshalText and IsZero where json.Marshal would, once.
type writer struct {
	out   bytes.Buffer
	depth int // arrays and objects open
	names int // as encodeMessage has it
}

var (
	errBrokenText = errors.New("text is not valid UTF-8")
	errTooDeep    = errors.New("arrays and objects nested deeper than 256")
)

// value writes v. Pointers and interfaces are followed in a loop, so that a
// chain of them needs no stack and one that leads back into itself ends.
func (w *writer) value(v reflect.Value, quoted bool) error {
	var (
		mark        reflect.Value // a pointer met earlier in the chain
		hops, until = 0, 1        // until mark moves on
	)
	for {
		t := typeInfoOf(v.Type())
		switch {
		case t.jsonByPointer && v.CanAddr():
			return w.ownJSON(v.Addr())
		case t.json:
			return w.ownJSON(v)
		case t.textByPointer && v.CanAddr():
			return w.ownText(v.Addr())
		case t.text:
			return w.ownText(v)
		}
		if v.Kind() != reflect.Pointer && v.Kind() != reflect.Interface {
			return w.plain(v, t, quoted)
		}
		if v.IsNil() {
			w.null()
			return nil
		}
		if v.Kind() == reflect.Pointer {
			if mark.IsValid() && mark.Type() == v.Type() && mark.Pointer() == v.Pointer() {
				return errors.New("a pointer leads back to itself")
			}
			if hops++; hops == until {
				mark, hops, until = v, 0, 2*until
			}
		}
		v = v.Elem()
	}
}

// plain writes a value that is no pointer or interface and has no method to
// write it. quoted is the ",string" option of a struct field.
func (w *writer) plain(v reflect.Value, t *typeInfo, quoted bool) error {
	var number [32]byte
	switch v.Kind() {
	case reflect.Bool:
		w.scalar(strconv.AppendBool(number[:0], v.Bool()), quoted)
		return nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		w.scalar(strconv.AppendInt(number[:0], v.Int(), 10), quoted)
		return nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		w.scalar(strconv.AppendUint(number[:0], v.Uint(), 10), quoted)
		return nil
	case reflect.Float32, reflect.Float64:
		return w.float(v.Float(), v.Type().Bits(), quoted)
	case reflect.String:
		if v.Type() == numberType {
			return w.jsonNumber(v.String(), quoted)
		}
		return w.text(v.String(), quoted)
	case reflect.Slice:
		if v.IsNil() {
			w.null()
			return nil
		}
		if t.base64 {
			w.out.WriteByte('"')
			w.out.Write(base64.StdEncoding.AppendEncode(w.out.AvailableBuffer(), v.Bytes()))
			w.out.WriteByte('"')
			return nil
		}
		return w.list(v)
	case reflect.Array:
		return w.list(v)
	case reflect.Map:
		if t.writableKey {
			return w.mapping(v)
		}
	case reflect.Struct:
		return w.structure(v, t)
	}
	return fmt.Errorf("json: unsupported type: %s", v.Type())
}

func (w *writer) null() { w.out.WriteString("null") }

// scalar writes the text of a number or boolean.
func (w *writer) scalar(text []byte, quoted bool) {
	if quoted {
		w.out.WriteByte('"')
	}
	w.out.Write(text)
	if quoted {
		w.out.WriteByte('"')
	}
}

func (w *writer) float(f float64, bits int, quoted bool) error {
	if math.IsInf(f, 0) || math.IsNaN(f) {
		return errors.New("json: unsupported value: a number that is not finite")
	}
	// encoding/json has an exponent form of its own below 1e-6 and from 1e21,
	// as float32 or as float64. Whatever comes near is left to it.
	if abs := math.Abs(f); abs != 0 && (abs < 1e-5 || abs >= 1e20) {
		if bits == 32 {
			return w.leaf(float32(f), quoted)
		}
		return w.leaf(f, quoted)
	}
	var number [32]byte
	w.scalar(strconv.AppendFloat(number[:0], f, 'f', -1, bits), quoted)
	return nil
}

var numberType = reflect.TypeFor[json.Number]()

func (w *writer) jsonNumber(s string, quoted bool) error {
	if err := w.leaf(json.Number(s), quoted); err != nil {
		// The error of encoding/json quotes the text.
		return errors.New("json: a json.Number that holds no number")
	}
	return nil
}

// leaf leaves one scalar to json.Marshal.
func (w *writer) leaf(scalar any, quoted bool) error {
	raw, err := json.Marshal(scalar)
	if err != nil {
		return err
	}
	w.scalar(raw, quoted)
	return nil
}

func (w *writer) text(s string, quoted bool) error {
	if !utf8.ValidString(s) {
		return errBrokenText
	}
	if quoted {
		raw, err := json.Marshal(s)
		if err != nil {
			return err
		}
		return w.text(string(raw), false)
	}
	if needsEscape(s) {
		return w.leaf(s, false)
	}
	w.out.WriteByte('"')
	w.out.WriteString(s)
	w.out.WriteByte('"')
	return nil
}

// needsEscape reports whether json.Marshal writes any of valid text s as an
// escape: what JSON demands, and what is special in HTML or JavaScript.
func needsEscape(s string) bool {
	for i := range len(s) {
		switch c := s[i]; {
		case c < 0x20, c == '"', c == '\\', c == '<', c == '>', c == '&':
			return true
		case c == 0xE2 && (strings.HasPrefix(s[i:], "\u2028") || strings.HasPrefix(s[i:], "\u2029")):
			return true
		}
	}
	return false
}

// ownJSON writes what v's MarshalJSON returns. That is text of the author's:
// it is checked to be one JSON value here, and for the rest of the rules with
// the whole message. What the method did to its data before is not visible.
func (w *writer) ownJSON(v reflect.Value) error {
	m, ok := methodOf[json.Marshaler](v)
	if !ok {
		w.null()
		return nil
	}
	raw, err := m.MarshalJSON()
	if err == nil {
		err = w.compact(raw)
	}
	if err != nil {
		return fmt.Errorf("json: error calling MarshalJSON for type %s: %w", v.Type(), err)
	}
	return nil
}

// compact writes raw as json.Marshal does: without its white space, and with
// what is special in HTML or JavaScript escaped.
func (w *writer) compact(raw []byte) error {
	start := w.out.Len()
	if err := json.Compact(&w.out, raw); err != nil {
		return err
	}
	written := w.out.Bytes()[start:]
	if bytes.ContainsAny(written, "<>&\u2028\u2029") {
		written = bytes.Clone(written)
		w.out.Truncate(start)
		json.HTMLEscape(&w.out, written)
	}
	return nil
}

func (w *writer) ownText(v reflect.Value) error {
	m, ok := methodOf[encoding.TextMarshaler](v)
	if !ok {
		w.null()
		return nil
	}
	text, err := marshalText(m, v.Type())
	if err != nil {
		return err
	}
	return w.text(text, false)
}

func marshalText(m encoding.TextMarshaler, t reflect.Type) (string, error) {
	text, err := m.MarshalText()
	if err != nil {
		return "", fmt.Errorf("json: error calling MarshalText for type %s: %w", t, err)
	}
	return string(text), nil
}

// methodOf is v as an M; false for a nil pointer or interface, which
// json.Marshal writes as null without a call. A nil pointer inside an
// interface that demands M is not one of those.
func methodOf[M any](v reflect.Value) (M, bool) {
	if v.Kind() == reflect.Pointer && v.IsNil() {
		var none M
		return none, false
	}
	return reflect.TypeAssert[M](v)
}

func (w *writer) open(bracket byte) error {
	if w.depth == jsontext.MaxDepth {
		return errTooDeep
	}
	w.depth++
	w.out.WriteByte(bracket)
	return nil
}

func (w *writer) close(bracket byte) {
	w.depth--
	w.out.WriteByte(bracket)
}

func (w *writer) list(v reflect.Value) error {
	if err := w.open('['); err != nil {
		return err
	}
	for i := range v.Len() {
		if i > 0 {
			w.out.WriteByte(',')
		}
		if err := w.value(v.Index(i), false); err != nil {
			return within(err, "["+strconv.Itoa(i)+"]")
		}
	}
	w.close(']')
	return nil
}

// mapKeyStep stands for a map key, which is data and not printed.
const mapKeyStep = " (a map key)"

type mapEntry struct {
	key   string
	value reflect.Value
}

func (w *writer) mapping(v reflect.Value) error {
	if v.IsNil() {
		w.null()
		return nil
	}
	if err := w.open('{'); err != nil {
		return err
	}
	named := w.depth <= w.names
	entries := make([]mapEntry, 0, v.Len())
	for entry := v.MapRange(); entry.Next(); {
		key, err := mapKey(entry.Key())
		if err != nil {
			return within(err, mapKeyStep)
		}
		entries = append(entries, mapEntry{key, entry.Value()})
	}
	slices.SortFunc(entries, func(a, b mapEntry) int { return strings.Compare(a.key, b.key) })
	for i, entry := range entries {
		if i > 0 {
			w.out.WriteByte(',')
		}
		if err := w.text(entry.key, false); err != nil {
			return within(err, mapKeyStep)
		}
		w.out.WriteByte(':')
		if err := w.value(entry.value, false); err != nil {
			step := "[]"
			if named {
				step = "." + entry.key
			}
			return within(err, step)
		}
	}
	w.close('}')
	return nil
}

// mapKey is the text of a map key. A key of string kind is its own text,
// whatever methods its type has.
func mapKey(key reflect.Value) (string, error) {
	if key.Kind() == reflect.String {
		return key.String(), nil
	}
	if m, ok := reflect.TypeAssert[encoding.TextMarshaler](key); ok {
		if key.Kind() == reflect.Pointer && key.IsNil() {
			return "", nil
		}
		return marshalText(m, key.Type())
	}
	switch {
	case key.CanInt():
		return strconv.FormatInt(key.Int(), 10), nil
	case key.CanUint():
		return strconv.FormatUint(key.Uint(), 10), nil
	}
	return "", errors.New("json: unsupported value: a nil map key") // a nil interface
}

func (w *writer) structure(v reflect.Value, t *typeInfo) error {
	if t.clash != nil {
		return t.clash
	}
	if err := w.open('{'); err != nil {
		return err
	}
	first := true
	for i := range t.fields {
		f := &t.fields[i]
		field, reached := f.of(v)
		if !reached || f.omitEmpty && isEmpty(field) || f.isZero != nil && f.isZero(field) {
			continue
		}
		if !first {
			w.out.WriteByte(',')
		}
		first = false
		w.out.WriteString(f.member)
		if err := w.value(field, f.quoted); err != nil {
			return within(err, "."+f.goName)
		}
	}
	w.close('}')
	return nil
}

// refusal is an error and the way to the place in the Go value it is about.
type refusal struct {
	err   error
	steps []string // innermost first
}

// within adds the outer step on the way to the place of err.
func within(err error, step string) error {
	r, ok := err.(*refusal)
	if !ok {
		r = &refusal{err: err}
	}
	r.steps = append(r.steps, step)
	return r
}

// maxSteps is how many steps of a long way are printed.
const maxSteps = 10

func (r *refusal) Error() string {
	var way strings.Builder
	for i := range r.steps {
		if i == maxSteps {
			way.WriteString("...")
			break
		}
		way.WriteString(r.steps[len(r.steps)-1-i])
	}
	return strings.TrimPrefix(way.String(), ".") + ": " + r.err.Error()
}

func (r *refusal) Unwrap() error { return r.err }
