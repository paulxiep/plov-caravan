package main

import (
	"strings"
	"testing"
)

func TestCheckMessage(t *testing.T) {
	levels := func(n int) string { return strings.Repeat("[", n) + strings.Repeat("]", n) }
	for _, text := range []string{
		`null`, `[]`, `{"a":{"a":1},"b":[{"a":1},{"a":1}]}`, `{"k":1,"K":2}`, `{"a":"b","b" : "a"}`,
		`"@ud83d@ude00"`, `"@ufffd"`, `"\\ud800"`, `"\\\\@u0041\""`, `"[[{{"`, `[1.5e3,-0]`, levels(256),
	} {
		if err := checkMessage([]byte(strings.ReplaceAll(text, "@", `\`))); err != nil {
			t.Errorf("refused %.40s: %v", text, err)
		}
	}
	for _, text := range []string{
		``, `{`, `{} {}`, `{"a":1,"a":1}`, `{"a":1,"@u0061" :1}`, `[{"a":[],"b":{"a":1},"a":1}]`,
		`"\ud800"`, `"\udc00"`, `"\ud800x"`, `"\udc00\ud800"`, `"@ud800@ud800@udc00"`, `"\ud800\n"`, `{"\uD800":1}`,
		"\"\xff\"", `[1e999]`, levels(257),
	} {
		if err := checkMessage([]byte(strings.ReplaceAll(text, "@", `\`))); err == nil {
			t.Errorf("accepted %.40s", text)
		}
	}
}
