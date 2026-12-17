package main

import (
	"strings"
	"testing"
)

// Every line a program under test writes is read under the rules of a message,
// so no fault in it can pass for the outcome it stands for.
func TestLinesOfProgramsAreReadStrictly(t *testing.T) {
	readers := map[string]func(line string) error{
		"driver outcome": func(line string) error { _, err := parseDriverOutcomes([]byte(line)); return err },
		"caller line":    func(line string) error { _, err := decodeCallerLine(line); return err },
		"fixture event":  func(line string) error { _, err := decodeFixtureEvent(line); return err },
	}
	// Each line holds what all three readers need; only the marked value varies.
	const start = `{"event":"e","outcome":"ok","result":`
	accepted := map[string]string{
		"names alike":    `{"k":1,"K":2}`,
		"brackets":       `"[[{{"`,
		"256 levels":     strings.Repeat("[", 255) + strings.Repeat("]", 255),
		"one name twice": `[{"k":1},{"k":1}]`,
	}
	refused := map[string]string{
		"nested name twice": `{"k":1,"k":1}`,
		"half of a pair":    `"\ud800"`,
		"half in a name":    `{"\udc00":1}`,
		"invalid UTF-8":     "\"\xff\"",
		"257 levels":        strings.Repeat("[", 256) + strings.Repeat("]", 256),
	}
	for reader, read := range readers {
		// A caller line names exactly its members; "event" is not one of them.
		line := func(value string) string {
			if reader == "caller line" {
				return strings.Replace(start, `"event":"e",`, "", 1) + value + "}"
			}
			return start + value + "}"
		}
		for name, value := range accepted {
			if err := read(line(value)); err != nil {
				t.Errorf("%s, %s: refused: %v", reader, name, err)
			}
		}
		for name, value := range refused {
			if err := read(line(value)); err == nil {
				t.Errorf("%s, %s: accepted", reader, name)
			}
		}
	}
}

func TestDriverOutcomeTakesExactNames(t *testing.T) {
	outcomes, err := parseDriverOutcomes([]byte(`{"id":"a","Outcome":"ok","outcome":"error","CATEGORY":"remote","details":null,"extra":1}`))
	if err != nil || len(outcomes) != 1 {
		t.Fatalf("got %d outcomes, %v", len(outcomes), err)
	}
	if o := outcomes[0]; o.ID != "a" || o.Outcome != "error" || o.Category != "" || string(o.Details) != "null" {
		t.Errorf("got %+v: a name in another letter case stood for a member", o)
	}
	if _, err := parseDriverOutcomes([]byte(`{"id":"a","outcome":"ok","outcome":"error"}`)); err == nil {
		t.Error("accepted a line with \"outcome\" twice")
	}
}
