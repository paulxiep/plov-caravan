package measure

import (
	"encoding/json"
	"strings"
	"testing"
)

// same holds the counts of a text to what encoding/json makes of it.
func same(t *testing.T, s string) {
	t.Helper()
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := Text(s), len(data)-len(`""`); got != want {
		t.Fatalf("%q: %d bytes, and JSON has %d", s, got, want)
	}
	if got, want := Key(s, false), len(data)+len(":"); got != want || Key(s, true) != want+1 {
		t.Fatalf("%q as a key: %d bytes, and JSON has %d", s, got, want)
	}
	var read string
	if err := json.Unmarshal(data, &read); err != nil {
		t.Fatal(err)
	}
	if got, want := Token(s), len("/"+strings.ReplaceAll(strings.ReplaceAll(read, "~", "~0"), "/", "~1")); got != want {
		t.Fatalf("%q in a pointer: %d bytes, want %d", s, got, want)
	}
}

// The length of a text is what encoding/json writes, for every character up to well past
// the last it treats in a way of its own, and for that character in the middle of a text.
func TestText(t *testing.T) {
	for c := rune(0); c < 0x11000; c++ {
		if c >= 0xd800 && c < 0xe000 {
			continue
		}
		same(t, string(c))
		same(t, "a"+string(c)+"\u20ac"+string(c))
	}
}

// The same for bytes that are not UTF-8: each byte alone and before each other, and
// characters that are cut short, too long, half of a pair or past the last one.
func TestTextNotUTF8(t *testing.T) {
	for a := range 256 {
		for b := range 256 {
			same(t, string([]byte{byte(a)})+string([]byte{byte(b)}))
		}
	}
	for _, s := range []string{
		"", "\xff", "a\xffb", "\xe2\x80", "\xe2\x80\xe2\x80\xa8", "\xf0\xe2\x80\xa8", "\xf0\x9f\x98", "\xc0\xaf", "\xe0\x80\xaf",
		"\xed\xa0\x80", "\xed\xa0\xbd\xed\xb8\x80", "\xf4\x90\x80\x80", "\xef\xbf\xbd", "\xef\xbf\xbd\xff", "~\xff/", "<\xe2\x80>\u2028",
	} {
		same(t, s)
	}
}
