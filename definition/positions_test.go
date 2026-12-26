package definition

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestPositions(t *testing.T) {
	name := Position{File: "caravan.yaml", Line: 2, Column: 1}
	table := map[string]Position{"/name": name}
	p := NewPositions("sha256:00", table)
	table["/name"] = Position{}

	if got, ok := p.At("/name"); !ok || got != name {
		t.Errorf("At gives %+v, %t; want %+v", got, ok, name)
	}
	if got, ok := p.At("/entries"); ok || got != (Position{}) {
		t.Errorf("At gives %+v, %t for a pointer the table does not hold", got, ok)
	}
	if p.Empty() || p.Digest() != "sha256:00" {
		t.Errorf("Empty gives %t and Digest %q", p.Empty(), p.Digest())
	}

	var none Positions
	if _, ok := none.At(""); ok || !none.Empty() || none.Digest() != "" {
		t.Error("the zero value holds something")
	}
}

func TestPositionsAreNotWritten(t *testing.T) {
	d := smallest()
	want := encode(t, d)
	d.Positions = NewPositions("sha256:00", map[string]Position{"/name": {Line: 2, Column: 1}})
	if got := encode(t, d); !bytes.Equal(got, want) {
		t.Errorf("with positions the definition is written as\n%s\nand without as\n%s", got, want)
	}
	if err := json.Unmarshal(want, &d); err != nil || !d.Positions.Empty() {
		t.Errorf("decoding keeps the positions of the value before: %v", err)
	}
}
