package load

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
)

// TestPositions holds the places of one file, line for line, to
// testdata/load/positions.txt: the pointer, Key, and Value where it differs.
func TestPositions(t *testing.T) {
	golden, err := os.ReadFile(filepath.Join(fixtureDir, "positions.txt"))
	if err != nil {
		t.Fatal(err)
	}
	want := string(golden)
	data := fixtures(t)["accept/positions.yaml"]
	for _, form := range []struct {
		name string
		data []byte
	}{
		{"line feeds", data},
		{"line ends of Windows", bytes.ReplaceAll(data, []byte("\n"), []byte("\r\n"))},
		{"a byte-order mark", append([]byte(byteOrderMark), data...)},
	} {
		res, found := Read("", form.data)
		if len(found) > 0 {
			t.Errorf("%s: %v", form.name, found)
			continue
		}
		var got strings.Builder
		for pointer, place := range res.Places.All() {
			fmt.Fprintf(&got, "%q %d:%d", pointer, place.Key.Line, place.Key.Column)
			if place.Value != place.Key {
				fmt.Fprintf(&got, " value %d:%d", place.Value.Line, place.Value.Column)
			}
			got.WriteByte('\n')
			if at, ok := res.Places.At(pointer); !ok || at != place {
				t.Errorf("At(%q) is %v, %v; All has %v", pointer, at, ok, place)
			}
		}
		if got.String() != want {
			t.Errorf("%s:\n%s\nwant:\n%s", form.name, got.String(), want)
		}
	}
}

func TestPlacesOfNothing(t *testing.T) {
	res, _ := Read("", []byte(`{"a": [1]}`))
	for _, pointer := range []string{"a", "/b", "/a/1", "/a/-1", "/a/00", "/a/x", "/a/0/0", "/a/"} {
		if at, ok := res.Places.At(pointer); ok {
			t.Errorf("At(%q) is %v", pointer, at)
		}
	}
	if _, ok := (Places{}).At(""); ok {
		t.Error("the zero Places has a root")
	}
}

// TestLimits reads a text at each limit and one past it, in both forms.
func TestLimits(t *testing.T) {
	t.Parallel()
	// The root is a map, one value and one level, with one long or deep member.
	list := func(items int) string { return `{"a":[` + strings.Repeat("0,", items-1) + "0]}" }
	nested := func(depth int) string {
		return `{"a":` + strings.Repeat("[", depth-1) + strings.Repeat("]", depth-1) + "}"
	}
	padded := func(size int) string { return `{"a": 1}` + strings.Repeat(" ", size-8) }
	yaml := func(s string) string { return "# not JSON\n" + s }
	for _, tc := range []struct {
		name, text string
		code       diag.Code // the zero Code when the text is read
		pointer    string
		at         Position
	}{
		{name: "100,000 values", text: list(maxValues - 2)},
		{name: "100,000 values in YAML", text: yaml(list(maxValues - 2))},
		{"100,001 values", list(maxValues - 1), diag.DefinitionTooLarge, "/a/99998", Position{1, 2*maxValues + 3}},
		{"100,001 values in YAML", yaml(list(maxValues - 1)), diag.DefinitionTooLarge, "/a/99998", Position{2, 2*maxValues + 3}},
		{name: "64 levels", text: nested(maxDepth)},
		{name: "64 levels in YAML", text: yaml(nested(maxDepth))},
		{"65 levels", nested(maxDepth + 1), diag.DefinitionTooDeep, "/a" + strings.Repeat("/0", maxDepth-1), Position{1, maxDepth + 5}},
		{"65 levels in YAML", yaml(nested(maxDepth + 1)), diag.DefinitionTooDeep, "/a" + strings.Repeat("/0", maxDepth-1), Position{2, maxDepth + 5}},
		{"more levels than either library takes", nested(20_000), diag.DefinitionTooDeep, "", Position{1, 10_005}},
		{name: "4 MiB", text: padded(maxBytes)},
		{"4 MiB and a byte", padded(maxBytes + 1), diag.DefinitionTooLarge, "", Position{}},
		{name: "1,000 digits", text: `{"a":0.` + strings.Repeat("1", maxDigits-2) + "}"},
		{"1,001 digits", `{"a":0.` + strings.Repeat("1", maxDigits-1) + "}", diag.DefinitionUnsupportedValue, "/a", Position{1, 2}},
	} {
		res, found := Read("", []byte(tc.text))
		check(t, []byte(tc.text), res, found)
		if tc.code == (diag.Code{}) {
			if len(found) > 0 {
				t.Errorf("%s: %v", tc.name, found)
			}
			continue
		}
		if len(found) != 1 || found[0].Code != tc.code.String() || found[0].Pointer != tc.pointer || (Position{found[0].Line, found[0].Column}) != tc.at {
			t.Errorf("%s: %+v", tc.name, found)
		}
	}
}

// TestMergesWithoutEnd reads maps that merge the one before nine times over. The
// value would stay small and the work would not.
func TestMergesWithoutEnd(t *testing.T) {
	var b strings.Builder
	b.WriteString("m0: &m0 {}\n")
	for i := 1; i <= 12; i++ {
		alias := fmt.Sprintf("*m%d", i-1)
		fmt.Fprintf(&b, "m%d: &m%d { <<: [%s] }\n", i, i, strings.Join([]string{alias, alias, alias, alias, alias, alias, alias, alias, alias}, ", "))
	}
	_, found := Read("", []byte(b.String()))
	if len(found) != 1 || found[0].Code != diag.DefinitionTooLarge.String() {
		t.Errorf("%+v", found)
	}
}

// TestFindingsStop: a value at fault that is used without end gives no more than
// a fixed number of findings. A hundred are all returned. With one more, reading
// stops, and a notice says so in place of the last. It has no number, since what
// was not read was not counted.
func TestFindingsStop(t *testing.T) {
	notices := func(found diag.Diagnostics) (out []diag.Diagnostic) {
		for _, d := range found {
			if d.Code == diag.DefinitionFindingsCut.String() {
				out = append(out, d)
			}
		}
		return out
	}
	for uses, want := range map[int]struct{ all, notices int }{98: {99, 0}, 99: {100, 0}, 100: {100, 1}, 1000: {100, 1}} {
		text := []byte("bad: &bad 010\nuses: [" + strings.Repeat("*bad, ", uses) + "]\n")
		for name, read := range map[string]func() diag.Diagnostics{
			"Read":       func() diag.Diagnostics { _, found := Read("f", text); return found },
			"Definition": func() diag.Diagnostics { _, found := Definition("f", text); return found },
		} {
			found := read()
			said := notices(found)
			if len(found) != want.all || len(said) != want.notices || !found.HasErrors() {
				t.Errorf("%s, %d uses: %d findings, %+v", name, uses, len(found), said)
			}
			for _, d := range said {
				if d != found[0] || d.Severity != diag.SeverityWarning || d.File != "f" || d.Pointer != "" || d.Line != 0 || d.Column != 0 || strings.ContainsAny(d.Message, "0123456789") {
					t.Errorf("%s, %d uses: the notice is %+v", name, uses, d)
				}
			}
		}
	}
}

// TestLongLine: a column far into a line of characters of several bytes.
func TestLongLine(t *testing.T) {
	const items = 5000
	res, found := Read("", []byte("a: ["+strings.Repeat("é, ", items)+"]"))
	if len(found) > 0 {
		t.Fatal(found)
	}
	for i := range items {
		want := Position{1, 5 + 4*i}
		if at, ok := res.Places.At(fmt.Sprintf("/a/%d", i)); !ok || at.Key != want {
			t.Fatalf("item %d at %v, want %v", i, at.Key, want)
		}
	}
}

// TestNumbers holds each form of a number, in a map of its own, to its text in
// the tree or to a refusal.
func TestNumbers(t *testing.T) {
	for text, want := range map[string]string{
		"0": "0", "00": "", "-0": "-0", "-010": "", "08": "", "0_7": "", "08.5": "8.5", "01e2": "1e2", "0.": "0.0",
		"1__0_": "10", "0X_1f": "31", "-0b11": "-3", "+0o7": "7", "0xFFFFFFFFFFFFFFFF": "18446744073709551615",
		"1.e3": "1.0e3", "-.5": "-0.5", "0e999999999": "0e999999999", "1e-400": "", "-1e400": "", "1_0e40_0": "",
		".inf": "", "+.inf": "", ".NaN": "", "!!int 1": "", "!!float 1": "", "9" + strings.Repeat("0", 400): "",
	} {
		res, found := Read("", []byte("a: "+text+"\n"))
		if want == "" {
			if len(found) != 1 || found[0].Code != diag.DefinitionUnsupportedValue.String() || found[0].Pointer != "/a" || found[0].Line != 1 || found[0].Column != 1 {
				t.Errorf("%s: %+v", text, found)
			}
			continue
		}
		if got := fmt.Sprintf("%v", res.Tree); len(found) > 0 || got != "map[a:"+want+"]" {
			t.Errorf("%s: %s, want %s; %v", text, got, want, found)
		}
	}
}

func TestLoneSurrogate(t *testing.T) {
	for text, want := range map[string]int{
		`"a"`: -1, `"\\ud83d"`: -1, `"\\\ud83d"`: 3, `"\ud83d\ude00"`: -1, `"\ud83d\ud83d\ude00"`: 1,
		`"\ud83dx"`: 1, `"\ud83d\n"`: 1, `"\udE00"`: 1, `"\u00e9\uD83D"`: 7,
	} {
		if got := loneSurrogate([]byte(text)); got != want {
			t.Errorf("%s: %d, want %d", text, got, want)
		}
	}
}

// TestNothingKept: a result does not change with the bytes it was read from.
func TestNothingKept(t *testing.T) {
	for _, text := range []string{`{"a": ["b", 12]}`, "a: [b, 12]\n"} {
		data := []byte(text)
		res, _ := Read("", data)
		for i := range data {
			data[i] = '#'
		}
		if again, _ := Read("", []byte(text)); !reflect.DeepEqual(res, again) {
			t.Errorf("%q: %v", text, res.Tree)
		}
	}
}
