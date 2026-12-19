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
			switch reader {
			case "caller line":
				return strings.Replace(start, `"event":"e",`, "", 1) + value + "}"
			case "driver outcome":
				return strings.Replace(start, `"event":"e",`, `"id":"a",`, 1) + value + "}"
			default:
				return start + value + "}"
			}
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
	bad := map[string]string{
		"wrong case and extra": `{"id":"a","Outcome":"ok","outcome":"error","CATEGORY":"remote","details":null,"extra":1}`,
		"duplicate outcome":    `{"id":"a","outcome":"ok","outcome":"error","result":null}`,
		"ok missing result":    `{"id":"a","outcome":"ok"}`,
		"ok extra key":         `{"id":"a","outcome":"ok","result":null,"code":""}`,
		"error missing code":   `{"id":"a","outcome":"error","category":"auth","status":401,"message":"denied"}`,
		"error null code":      `{"id":"a","outcome":"error","category":"auth","status":401,"code":null,"message":"denied"}`,
		"error null message":   `{"id":"a","outcome":"error","category":"auth","status":401,"code":"","message":null}`,
		"error missing status": `{"id":"a","outcome":"error","category":"transport","code":"","message":"timeout"}`,
		"error null status":    `{"id":"a","outcome":"error","category":"transport","status":null,"code":"","message":"timeout"}`,
		"error wrong case":     `{"id":"a","outcome":"error","category":"auth","status":401,"Code":"","message":"denied"}`,
		"non-remote declared":  `{"id":"a","outcome":"error","category":"auth","status":401,"code":"","message":"denied","declared":false}`,
		"non-remote details":   `{"id":"a","outcome":"error","category":"contract","status":400,"code":"bad-request","message":"x","details":{"k":1}}`,
	}
	for name, line := range bad {
		if _, err := parseDriverOutcomes([]byte(line)); err == nil {
			t.Errorf("%s: accepted invalid driver outcome line %s", name, line)
		}
	}
	good := []string{
		`{"id":"a","outcome":"ok","result":null}`,
		`{"id":"b","outcome":"error","category":"auth","status":401,"code":"","message":""}`,
		`{"id":"c","outcome":"error","category":"transport","status":0,"code":"","message":"timeout","details":null}`,
		`{"id":"d","outcome":"error","category":"remote","status":200,"code":"Declined","message":"no","details":{"k":1},"declared":true}`,
	}
	for _, line := range good {
		if _, err := parseDriverOutcomes([]byte(line)); err != nil {
			t.Errorf("rejected valid driver outcome line %s: %v", line, err)
		}
	}
}
