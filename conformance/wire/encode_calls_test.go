package wire_test

import (
	"bytes"
	"encoding"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/paulxiep/caravan/conformance/wire"
)

type lyingKey string

func (k lyingKey) MarshalText() ([]byte, error) { return []byte("ok"), nil }

func TestEncodeNamedStringMapKeyUsesItsBytes(t *testing.T) {
	v := map[lyingKey]int{lyingKey("\xff"): 2}
	s := newService(t)
	err := s.call("answer", map[string]any{"v": v}, nil)
	var ce *wire.ContractError
	if !errors.As(err, &ce) || ce.Status != 0 || ce.Code != wire.CodeBadArgument || s.requests.Load() != 0 {
		t.Errorf("client: err=%v, requests=%d, provider=%d", err, s.requests.Load(), s.calls.Load())
	}
	s.result = v
	var raw json.RawMessage
	err = s.call("answer", nil, &raw)
	t.Logf("result=%s err=%v", raw, err)
	s.wantInternal(t, err)
}

type countedJSON struct{ calls int }

func (v *countedJSON) MarshalJSON() ([]byte, error) { v.calls++; return []byte("42"), nil }

func TestEncodeGenuineReplacementDoesNotRepeatMarshaler(t *testing.T) {
	v := new(countedJSON)
	s := newService(t)
	err := s.call("answer", map[string]any{"n": v, "label": "\ufffd"}, nil)
	if err != nil || v.calls != 1 {
		t.Errorf("err=%v, marshal calls=%d, want one", err, v.calls)
	}
}

type Shadowed struct{ Label string }
type shadowing struct {
	Shadowed
	Label string
}

func TestEncodeShadowedFieldIsNotSent(t *testing.T) {
	v := shadowing{Shadowed{"\xff"}, "\ufffd"}
	raw, _ := json.Marshal(v)
	s := newService(t)
	if err := s.call("answer", map[string]any{"n": v}, nil); err != nil {
		t.Errorf("json=%s err=%v", raw, err)
	}
}

// A text encoder that consumes the next piece of data on each call.
type changingText struct{ calls int }

func (v *changingText) MarshalText() ([]byte, error) {
	v.calls++
	if v.calls == 1 {
		return []byte{0xff}, nil
	}
	return []byte("ok"), nil
}

func TestEncodeChecksTheTextThatIsWritten(t *testing.T) {
	v := new(changingText)
	s := newService(t)
	err := s.call("answer", map[string]any{"v": v}, nil)
	var ce *wire.ContractError
	if !errors.As(err, &ce) || ce.Status != 0 || ce.Code != wire.CodeBadArgument || s.requests.Load() != 0 || v.calls != 1 {
		t.Errorf("client: err=%v, text calls=%d, requests=%d", err, v.calls, s.requests.Load())
	}
	s.result = new(changingText)
	var got json.RawMessage
	err = s.call("answer", nil, &got)
	t.Logf("result=%s err=%v", got, err)
	s.wantInternal(t, err)
}

// calls is what the methods below were called for, in order.
type calls struct{ made []string }

func (c *calls) add(what string) { c.made = append(c.made, what) }

// Each type names its methods and their receiver: T or *T. The fields that
// are written hold nothing, so that only the methods matter.
type (
	JSONOnT        struct{ c *calls }
	JSONOnPointer  struct{ c *calls }
	TextOnT        struct{ c *calls }
	TextOnPointer  struct{ c *calls }
	BothOnT        struct{ c *calls }
	JSONPtrTextT   struct{ c *calls }
	ZeroOnT        struct{ c *calls }
	ZeroOnPointer  struct{ c *calls }
	ZeroAndJSONOnT struct{ c *calls }
)

func (x JSONOnT) MarshalJSON() ([]byte, error) { x.c.add("json T"); return []byte(`"\uFFFD"`), nil }
func (x *JSONOnPointer) MarshalJSON() ([]byte, error) {
	x.c.add("json *T")
	return []byte(`"\uFFFD"`), nil
}
func (x TextOnT) MarshalText() ([]byte, error) { x.c.add("text T"); return []byte("\uFFFD"), nil }
func (x *TextOnPointer) MarshalText() ([]byte, error) {
	x.c.add("text *T")
	return []byte("\uFFFD"), nil
}
func (x BothOnT) MarshalJSON() ([]byte, error)        { x.c.add("json T"); return []byte(`1`), nil }
func (x BothOnT) MarshalText() ([]byte, error)        { x.c.add("text T"); return []byte("\uFFFD"), nil }
func (x *JSONPtrTextT) MarshalJSON() ([]byte, error)  { x.c.add("json *T"); return []byte(`1`), nil }
func (x JSONPtrTextT) MarshalText() ([]byte, error)   { x.c.add("text T"); return []byte("\uFFFD"), nil }
func (x ZeroOnT) IsZero() bool                        { x.c.add("zero T"); return false }
func (x *ZeroOnPointer) IsZero() bool                 { x.c.add("zero *T"); return true }
func (x ZeroAndJSONOnT) IsZero() bool                 { x.c.add("zero T"); return false }
func (x ZeroAndJSONOnT) MarshalJSON() ([]byte, error) { x.c.add("json T"); return []byte(`1`), nil }

// positions puts x everywhere a value can stand.
func positions[T comparable](name string, x T, all map[string]any) {
	type field struct{ F T }
	type pointerField struct{ F *T }
	type options struct {
		Empty  T  `json:",omitempty"`
		Zero   T  `json:"z,omitzero"`
		ZeroP  *T `json:",omitzero"`
		Quoted T  `json:",string"`
		Any    any
		NilAny any `json:",omitzero"`
	}
	for position, value := range map[string]any{
		"value": x, "pointer": &x, "nil pointer": (*T)(nil), "pointer to a pointer": ptr(&x),
		"element": []T{x, x}, "pointer element": []*T{&x, nil}, "array": [1]T{x}, "array by pointer": &[1]T{x},
		"interface": []any{x, &x}, "pointer to an interface": ptr(any(x)),
		"map value": map[string]T{"k": x}, "map pointer value": map[int]*T{1: &x},
		"field": field{x}, "field by pointer": &field{x}, "pointer field": pointerField{&x}, "nil field": pointerField{},
		"options": options{x, x, &x, x, x, nil}, "options by pointer": &options{x, x, &x, x, &x, nil},
		"nested": []any{map[string]any{"k": []field{{x}, {x}}}},
	} {
		all[name+", "+position] = value
	}
}

func ptr[T any](x T) *T { return &x }

type jsoner interface{ json.Marshaler }

func TestEncodeCallsMethodsAsJSONMarshalDoes(t *testing.T) {
	c := new(calls)
	values := map[string]any{}
	positions("JSONOnT", JSONOnT{c}, values)
	positions("JSONOnPointer", JSONOnPointer{c}, values)
	positions("TextOnT", TextOnT{c}, values)
	positions("TextOnPointer", TextOnPointer{c}, values)
	positions("BothOnT", BothOnT{c}, values)
	positions("JSONPtrTextT", JSONPtrTextT{c}, values)
	positions("ZeroOnT", ZeroOnT{c}, values)
	positions("ZeroOnPointer", ZeroOnPointer{c}, values)
	positions("ZeroAndJSONOnT", ZeroAndJSONOnT{c}, values)
	for name, value := range map[string]any{
		"key on T":                   map[TextOnT]int{{c}: 1},
		"pointer key":                map[*TextOnPointer]int{{c}: 1},
		"nil pointer key":            map[*TextOnPointer]int{nil: 1},
		"interface key":              map[encoding.TextMarshaler]int{TextOnT{c}: 1},
		"key with both":              map[BothOnT]BothOnT{{c}: {c}},
		"interface with the method":  []jsoner{JSONOnT{c}, &JSONOnPointer{c}, nil},
		"embedded":                   struct{ JSONOnT }{JSONOnT{c}},
		"embedded on *T":             struct{ JSONOnPointer }{JSONOnPointer{c}},
		"embedded on *T, by pointer": &struct{ JSONOnPointer }{JSONOnPointer{c}},
		"embedded pointer":           struct{ *TextOnPointer }{&TextOnPointer{c}},
		"embedded twice, so no method": struct {
			JSONOnT
			BothOnT
		}{JSONOnT{c}, BothOnT{c}},
		"embedded with a name": struct {
			JSONOnT `json:"n"`
			BothOnT
		}{JSONOnT{c}, BothOnT{c}},
		"embedded test for zero": struct {
			F struct{ ZeroOnT } `json:",omitzero"`
		}{struct{ ZeroOnT }{ZeroOnT{c}}},
		"empty, so not tested": struct {
			F []ZeroOnT `json:",omitempty,omitzero"`
		}{},
	} {
		values[name] = value
	}
	for name, value := range values {
		t.Run(name, func(t *testing.T) {
			c.made = nil
			want, err := json.Marshal(value)
			if err != nil {
				t.Fatal(err)
			}
			made := slices.Clone(c.made)

			s := newService(t)
			var got json.RawMessage
			c.made = nil
			if err := s.call("echo", map[string]any{"v": value}, &got); err != nil || !bytes.Equal(got, want) {
				t.Errorf("argument: got %s, %v, want %s", got, err, want)
			}
			if !slices.Equal(c.made, made) {
				t.Errorf("argument: calls %q, want %q", c.made, made)
			}

			s.result = value
			c.made = nil
			if err := s.call("answer", nil, &got); err != nil || !bytes.Equal(got, want) {
				t.Errorf("result: got %s, %v, want %s", got, err, want)
			}
			if !slices.Equal(c.made, made) {
				t.Errorf("result: calls %q, want %q", c.made, made)
			}
		})
	}
	if len(values) < 150 {
		t.Errorf("only %d values", len(values))
	}
}

// Types that hold one text, each in a place of its own.
type (
	named         string
	namedKey      string
	textByValue   struct{ s string }
	textByPointer struct{ s string }
	Holder        struct{ Text string }
	hidden        struct{ Text string }
)

func (namedKey) MarshalText() ([]byte, error)         { return []byte("other"), nil }
func (x textByValue) MarshalText() ([]byte, error)    { return []byte(x.s), nil }
func (x *textByPointer) MarshalText() ([]byte, error) { return []byte(x.s), nil }

func TestEncodeChecksTextInEveryPosition(t *testing.T) {
	for name, at := range map[string]func(s string) any{
		"string":                  func(s string) any { return s },
		"named string":            func(s string) any { return named(s) },
		"pointer":                 func(s string) any { return &s },
		"pointers and interfaces": func(s string) any { return ptr(any(ptr(any(&s)))) },
		"element":                 func(s string) any { return []string{"a", s} },
		"array":                   func(s string) any { return [2]string{"a", s} },
		"map value":               func(s string) any { return map[int]string{1: s} },
		"map key":                 func(s string) any { return map[string]any{"a": 1, s: 2} },
		"named map key":           func(s string) any { return map[named]int{named(s): 1} },
		"map key with a method":   func(s string) any { return map[namedKey]int{namedKey(s): 1} },
		"field":                   func(s string) any { return Holder{s} },
		"field with omitempty": func(s string) any {
			return struct {
				T string `json:"t,omitempty"`
			}{s}
		},
		"field written as a string": func(s string) any {
			return struct {
				T string `json:",string"`
			}{s}
		},
		"pointer field, as string": func(s string) any {
			return struct {
				T *string `json:",string"`
			}{&s}
		},
		"embedded":             func(s string) any { return struct{ Holder }{Holder{s}} },
		"embedded pointer":     func(s string) any { return struct{ *Holder }{&Holder{s}} },
		"embedded, unexported": func(s string) any { return struct{ hidden }{hidden{s}} },
		"outer of two names": func(s string) any {
			return struct {
				Holder
				Text string
			}{Holder{"a"}, s}
		},
		"own text":                  func(s string) any { return textByValue{s} },
		"own text of *T":            func(s string) any { return []textByPointer{{s}} },
		"own text in an interface":  func(s string) any { return []encoding.TextMarshaler{&textByPointer{s}} },
		"own text as a key":         func(s string) any { return map[textByValue]int{{s}: 1} },
		"own text of a pointer key": func(s string) any { return map[*textByPointer]int{{s}: 1} },
		"raw JSON":                  func(s string) any { return json.RawMessage(`["` + s + `"]`) },
		"own JSON":                  func(s string) any { return ownJSON(`{"` + s + `":1}`) },
		"error message":             func(s string) any { return wire.ErrorBody{Code: "C", Message: s} },
	} {
		t.Run(name, func(t *testing.T) {
			// Any wrong text, next to U+FFFD and alone, is refused in both roles.
			for _, broken := range []string{"\xff", "a\xc3", "\xed\xa0\x80", "\uFFFD\xfe"} {
				for _, value := range []any{at(broken), []any{"\uFFFD", at(broken), at("\uFFFD")}} {
					s := newService(t)
					var contract *wire.ContractError
					err := s.call("echo", map[string]any{"v": value}, nil)
					if !errors.As(err, &contract) || contract.Status != 0 || contract.Code != wire.CodeBadArgument || s.requests.Load() != 0 {
						t.Errorf("argument %q: got %v after %d requests", broken, err, s.requests.Load())
					}
					s.result = value
					s.wantInternal(t, s.call("answer", nil, nil))
				}
			}
			// The same place takes any whole text, as json.Marshal writes it.
			for _, whole := range []string{"", "\uFFFD", "<b>&\u2028\u00e9\U0001F600 \x7f"} {
				want, err := json.Marshal(at(whole))
				if err != nil {
					t.Fatal(err)
				}
				s := newService(t)
				s.result = at(whole)
				for _, method := range []string{"echo", "answer"} {
					var got json.RawMessage
					if err := s.call(method, map[string]any{"v": at(whole)}, &got); err != nil || !bytes.Equal(got, want) {
						t.Errorf("%s %q: got %s, %v, want %s", method, whole, got, err, want)
					}
				}
			}
		})
	}
}

// What a method did to its own data before it returned cannot be seen. Its
// text is then whole, whatever spelling U+FFFD has in it.
func TestEncodeTakesWhatAMethodReturned(t *testing.T) {
	for name, value := range map[string]any{
		"replaced":        repairing{text: []string{"ok", brokenText}},
		"replaced, by *T": []onPointer{{text: brokenText}},
	} {
		want, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		s := newService(t)
		s.result = value
		for _, method := range []string{"echo", "answer"} {
			var got json.RawMessage
			if err := s.call(method, map[string]any{"v": value}, &got); err != nil || !bytes.Equal(got, want) {
				t.Errorf("%s, %s: got %s, %v, want %s", name, method, got, err, want)
			}
		}
	}
}

// endless are values that json.Marshal refuses, or that end the process.
func endless() map[string]any {
	aMap := map[string]any{}
	aMap["self"] = aMap
	aSlice := make([]any, 1)
	aSlice[0] = aSlice
	aChain := &chain{}
	aChain.Next = aChain
	var anInterface any
	anInterface = &anInterface
	type pointer *pointer
	var aPointer pointer
	aPointer = &aPointer
	var first, second, third any
	first, second, third = &second, &third, &first
	lead := ptr(any(ptr(any(ptr(first)))))
	return map[string]any{
		"map": aMap, "slice": aSlice, "struct pointer": aChain,
		"interface": anInterface, "pointer": aPointer, "three interfaces": first, "a way into a ring": lead,
		"a million levels": newChain(1_000_000),
	}
}

func TestEncodeRefusesAnEndlessValue(t *testing.T) {
	for name, value := range endless() {
		t.Run(name, func(t *testing.T) {
			s := newService(t)
			var contract *wire.ContractError
			err := s.call("echo", map[string]any{"v": value}, nil)
			if !errors.As(err, &contract) || contract.Status != 0 || contract.Code != wire.CodeBadArgument || s.requests.Load() != 0 {
				t.Errorf("argument: got %v after %d requests", err, s.requests.Load())
			}
			if err != nil && len(err.Error()) > 300 {
				t.Errorf("argument: the message has %d bytes", len(err.Error()))
			}
			s.result = value
			s.wantInternal(t, s.call("answer", nil, nil))
		})
	}
}

// broad is a level of many fields and a large array.
type broad struct {
	A, B, C, D, E, F, G, H map[string]any
	Numbers                [512]int64
	Text                   [64]string
	Next                   []broad
}

// The deepest message of broad levels fits the stack that a goroutine starts
// with, as it grows, in both roles.
func TestEncodeBroadTypeAtTheLimit(t *testing.T) {
	value := broad{}
	for range 127 { // two levels each: an object and the list in it
		value = broad{Next: []broad{value}}
	}
	for _, tc := range []struct {
		value any
		fits  bool
	}{
		{value, false},         // 257 levels as a result, 258 as an argument
		{&value.Next[0], true}, // 255 and 256
	} {
		s := newService(t)
		s.result = tc.value
		for _, method := range []string{"size", "answer"} {
			done := make(chan error)
			go func() { done <- s.call(method, map[string]any{"v": tc.value}, nil) }()
			if err := <-done; (err == nil) != tc.fits {
				t.Errorf("%s, fits=%v: got %v", method, tc.fits, err)
			}
		}
	}
}
