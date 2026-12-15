package rust

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/wagons/source"
)

func malformed(p source.Position, reason string) []diag.Diagnostic {
	return []diag.Diagnostic{source.Malformed(p, "Rust", reason)}
}

func TestMalformed(t *testing.T) {
	deep := func(n int) string { return strings.Repeat("(", n) + strings.Repeat(")", n) }
	check(t, []row{
		{name: "256 nested brackets are read", src: deep(256)},
		{name: "257 nested brackets are refused at the 257th", src: deep(257),
			finds: malformed(pos(1, 257), source.TooDeep)},
		{name: "a use tree nested 1100 deep is refused, never recursed",
			src:   "use " + strings.Repeat("{", 1100) + "a" + strings.Repeat("}", 1100) + ";\n",
			finds: malformed(pos(1, 261), source.TooDeep)},
		{name: "a use tree nested 255 deep binds",
			src:   "use caravan_rpc::" + strings.Repeat("{", 255) + "wagon" + strings.Repeat("}", 255) + ";\n" + trait,
			decls: []decl{declares("T", nil, pos(2, 1))}},
		{name: "a malformed file gives one finding and nothing else",
			src:   "use caravan_rpc::wagon;\n#[wagon]\npub trait A {}\n#[wagon]\nstruct S;\n}\n",
			finds: malformed(pos(6, 1), source.UnopenedBracket)},
		{name: "an unclosed string stands at its quote",
			src:   "const S: &str = r##\"x\"#;\n",
			finds: malformed(pos(1, 20), source.UnclosedString)},
		{name: "a unicode escape with no closing brace in a string that closes is no fault outside a marker",
			src: "const S: &str = \"\\u{41\";\n"},
		{name: "a unicode escape with no closing brace in a char",
			src:   "const C: char = '\\u{41;\n",
			finds: malformed(pos(1, 17), source.UnclosedString)},
		{name: "a bad hex escape in a marker is that marker's fault only",
			src:   use + "#[wagon(name = \"\\xZZ\")]\npub trait A {}\n#[wagon]\npub trait B {}\n",
			decls: []decl{declares("B", nil, pos(4, 1))},
			finds: []diag.Diagnostic{source.BadEscape(pos(2, 1), "name")}},
	})
}

// TestTrackedSources reads every tracked Rust source of the SDK and the
// conformance kit outside a target directory, whole, cut in half, and with
// its thirds swapped. Each whole file is read without a malformed finding;
// every input ends with a bounded result.
func TestTrackedSources(t *testing.T) {
	var files []string
	for _, root := range []string{"../../../rpc/rust", "../../../conformance"} {
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			switch {
			case err != nil:
				return err
			case d.IsDir() && d.Name() == "target":
				return filepath.SkipDir
			case !d.IsDir() && strings.HasSuffix(p, ".rs"):
				files = append(files, p)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(files) < 20 {
		t.Fatalf("found %d Rust sources", len(files))
	}
	t.Logf("%d Rust sources", len(files))
	for _, p := range files {
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		whole := recognize(data)
		for _, f := range whole.Findings {
			if f.Code == diag.WagonsSourceMalformed.String() {
				t.Errorf("%s: %s at %d:%d", p, f.Message, f.Line, f.Column)
			}
		}
		n := len(data)
		swapped := append(append(append([]byte{}, data[2*n/3:]...), data[n/3:2*n/3]...), data[:n/3]...)
		for _, in := range [][]byte{data, data[:n/2], swapped} {
			bounded(t, p, in, recognize(in))
		}
	}
}

// bounded checks a result that any input may give: a malformed finding is
// alone, there are no more results than bytes, and every position is in the
// file.
func bounded(t *testing.T, name string, data []byte, f source.File) {
	t.Helper()
	lines := strings.Count(string(data), "\n") + 1
	for _, x := range f.Findings {
		if x.Code == diag.WagonsSourceMalformed.String() && len(f.Findings)+len(f.Declarations) != 1 {
			t.Errorf("%s: a malformed finding is not alone", name)
		}
		if x.Line < 1 || x.Line > lines || x.Column < 1 {
			t.Errorf("%s: a finding at %d:%d", name, x.Line, x.Column)
		}
	}
	for _, d := range f.Declarations {
		if len(d.Markers) == 0 || d.Markers[0].Offset >= len(data) {
			t.Errorf("%s: a declaration at %+v", name, d.Markers)
		}
	}
	if len(f.Findings)+len(f.Declarations) > len(data)+1 {
		t.Errorf("%s: %d results from %d bytes", name, len(f.Findings)+len(f.Declarations), len(data))
	}
}

// TestLongPaths: a path is read once whatever follows it, also one that does
// not end in an identifier, so the work grows with the file and not with its
// square; and a marker after it is still found. Reading an identifier
// allocates, so allocations count the reads without a clock.
func TestLongPaths(t *testing.T) {
	for _, r := range []struct{ name, head, tail string }{
		{"an ordinary call", "fn f() { ", "zzzz(); }\n"},
		{"a generic call", "fn f() { ", "<T>(); }\n"},
		{"an incomplete path", "fn f() { ", "; }\n"},
		{"a macro body's variable", "macro_rules! m { () => { ", "$b } }\n"},
		{"an incomplete path among items", "", "<T>;\n"},
	} {
		t.Run(r.name, func(t *testing.T) {
			src := func(n int) []byte {
				return []byte(r.head + strings.Repeat("aaaa::", n) + r.tail + "#[caravan_rpc::wagon]\npub trait After {}\n")
			}
			small, large := src(1000), src(4000)
			if got := recognize(large); len(got.Declarations) != 1 || got.Declarations[0].Name != "After" || len(got.Findings) != 0 {
				t.Fatalf("the marker after the path: %s", show(got))
			}
			a := testing.AllocsPerRun(1, func() { recognize(small) })
			b := testing.AllocsPerRun(1, func() { recognize(large) })
			if b > 5*a {
				t.Errorf("4 times the path allocates %.0f times, not %.0f or so", b, 4*a)
			}
		})
	}
	check(t, []row{
		{name: "a marker inside the generic arguments after a path",
			src:   "fn f() { a::b::<{ caravan_rpc::include_interface!(\"a.interface.json\"); 1 }>(); }\n",
			finds: []diag.Diagnostic{source.InBlock(pos(1, 19))}},
		{name: "a marker that is the whole path after an incomplete one",
			src:   "fn f() { a::b:: ; caravan_rpc::include_interface!(\"a.interface.json\"); }\n",
			finds: []diag.Diagnostic{source.InBlock(pos(1, 19))}},
	})
}
