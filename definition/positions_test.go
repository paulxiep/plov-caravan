package definition

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestPositions(t *testing.T) {
	value, key := Position{File: "caravan.yaml", Line: 2, Column: 9}, Position{File: "caravan.yaml", Line: 2, Column: 1}
	table := map[string]Part{"/name": {Value: value, Key: key, KeyPlain: true, ValueOwn: true}, "": {Value: key, Key: key}}
	p := NewPositions("sha256:00", table)
	table["/name"] = Part{KeyOwn: true, ValuePlain: true}
	table["/entries"] = Part{Value: value, KeyPlain: true, KeyOwn: true}
	delete(table, "")

	// What was done to the table afterwards changes no answer.
	if got, ok := p.At("/name"); !ok || got != value {
		t.Errorf("At gives %+v, %t; want %+v", got, ok, value)
	}
	if got, ok := p.KeyAt("/name"); !ok || got != key {
		t.Errorf("KeyAt gives %+v, %t; want %+v", got, ok, key)
	}
	if got, ok := p.KeyAt(""); !ok || got != key {
		t.Errorf("KeyAt gives %+v, %t for the whole definition", got, ok)
	}
	if p.Empty() || p.Digest() != "sha256:00" {
		t.Errorf("Empty gives %t and Digest %q", p.Empty(), p.Digest())
	}
}

// TestPositionsAnswers: each of the four answers is that of its own field.
func TestPositionsAnswers(t *testing.T) {
	for i := range 16 {
		part := Part{KeyPlain: i&1 > 0, ValuePlain: i&2 > 0, KeyOwn: i&4 > 0, ValueOwn: i&8 > 0}
		p := NewPositions("", map[string]Part{"/name": part})
		got := Part{KeyPlain: p.Plain("/name", true), ValuePlain: p.Plain("/name", false), KeyOwn: p.Own("/name", true), ValueOwn: p.Own("/name", false)}
		if got != part {
			t.Errorf("got %+v, want %+v", got, part)
		}
	}
}

// TestPositionsOfNothing: for a pointer that names no part every answer is no, however
// near it is to one that does, and so it is for the zero value.
func TestPositionsOfNothing(t *testing.T) {
	all := Part{Value: Position{Line: 1, Column: 1}, Key: Position{Line: 1, Column: 1}, KeyPlain: true, ValuePlain: true, KeyOwn: true, ValueOwn: true}
	full := NewPositions("sha256:00", map[string]Part{"/name": all})
	for _, p := range []Positions{full, {}, NewPositions("", nil)} {
		for _, pointer := range []string{"", "/", "name", "/entries", "/name/", "/name/0", "/Name"} {
			at, ok := p.At(pointer)
			keyAt, keyOK := p.KeyAt(pointer)
			if ok || keyOK || at != (Position{}) || keyAt != (Position{}) {
				t.Errorf("%q stands at %+v, and its key at %+v", pointer, at, keyAt)
			}
			for _, onKey := range []bool{false, true} {
				if p.Plain(pointer, onKey) || p.Own(pointer, onKey) {
					t.Errorf("%q, %t: plain or its own", pointer, onKey)
				}
			}
		}
	}
	if none := (Positions{}); !none.Empty() || none.Digest() != "" || !NewPositions("", nil).Empty() {
		t.Error("the zero value holds something")
	}
}

func TestPositionsAreNotWritten(t *testing.T) {
	d := smallest()
	want := encode(t, d)
	d.Positions = NewPositions("sha256:00", map[string]Part{"/name": {Value: Position{Line: 2, Column: 1}}})
	if got := encode(t, d); !bytes.Equal(got, want) {
		t.Errorf("with positions the definition is written as\n%s\nand without as\n%s", got, want)
	}
	if err := json.Unmarshal(want, &d); err != nil || !d.Positions.Empty() {
		t.Errorf("decoding keeps the positions of the value before: %v", err)
	}
}
