package golang

import (
	"bytes"
	"math/rand/v2"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/paulxiep/caravan/internal/wagons/source"
)

const (
	standardProvider = "package orders\n\nimport _caravan \"github.com/paulxiep/caravan/rpc/go/generated\"\n\nvar _ = _caravan.MarkWagon(\"go\", \"billing.interface.json\", \"Billing\", \"2.0.0\", \"sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef\")\n"
	standardCaller   = "package orders\n\nimport (\n\t\"context\"\n\t_caravan \"github.com/paulxiep/caravan/rpc/go/generated\"\n)\n\nvar _ = _caravan.MarkCaller(\"go\", \"audit.interface.json\", \"Audit\", \"1.0.0\", \"sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\")\n"
)

// TestMutatedHeads feeds the Go recognizer generated heads that are cut,
// spliced and damaged byte by byte, from a fixed seed. Whatever the bytes,
// a file gives at most one declaration or finding, every position lies in the
// file, and the same bytes give the same answer.
func TestMutatedHeads(t *testing.T) {
	seeds := []string{
		standardProvider,
		standardCaller,
		"\xef\xbb\xbf//go:build windows\n/* h */\npackage p\nimport (\n\t_ \"fmt\"\n\t. \"strings\"\n\t_caravan `github.com/paulxiep/caravan/rpc/go/generated`\n)\nvar _ = _caravan.MarkWagon(\"go\", \"a.interface.json\", \"A\", \"1.0.0\", \"sha256:00\",)\n",
		"package p\nimport _caravan \"github.com/paulxiep/caravan/rpc/go/generated\"\nvar _ = _caravan.MarkWagon(\"g\\x6f\", \"a\\u002eb.interface.json\", \"\\101\", \"\\U00000031.0.0\", \"sha256:00\")\n",
		"// \"github.com/paulxiep/caravan/rpc/go/generated\"\n" + standardProvider,
		"/* \"github.com/paulxiep/caravan/rpc/go/generated\" */ " + standardProvider,
	}
	pieces := []string{
		"\"", "`", "/*", "*/", "//", "\n", "\r", "\\", "(", ")", "[", "{", "}", ",", ";", ".", "=", "_",
		"\xef\xbb\xbf", "\xff", "\x00",
		"github.com/paulxiep/caravan/rpc/go/generated",
		"package", "import", "var", "_caravan", "MarkWagon", "MarkCaller",
	}
	rng := rand.New(rand.NewPCG(20261218, 11))
	lang := Language()
	start := time.Now()
	for n := 0; n < 40000; n++ {
		b := []byte(seeds[rng.IntN(len(seeds))])
		for range 1 + rng.IntN(4) {
			if len(b) == 0 {
				break
			}
			i := rng.IntN(len(b))
			switch rng.IntN(5) {
			case 0:
				b[i] = byte(rng.IntN(256))
			case 1:
				p := pieces[rng.IntN(len(pieces))]
				b = append(b[:i], append([]byte(p), b[i:]...)...)
			case 2:
				j := min(len(b), i+1+rng.IntN(6))
				b = append(b[:i], b[j:]...)
			case 3:
				b = b[:i]
			case 4:
				j := min(len(b), i+1+rng.IntN(20))
				b = append(b[:j], append(bytes.Clone(b[i:j]), b[j:]...)...)
			}
		}
		f := lang.Recognize(b)
		if len(f.Declarations)+len(f.Findings) > 1 {
			t.Fatalf("%d declarations and %d findings for %q", len(f.Declarations), len(f.Findings), b)
		}
		for _, d := range f.Declarations {
			m := d.Markers[0]
			if len(d.Markers) != 1 || m.Offset < 0 || m.Offset >= len(b) || m.Line < 1 || m.Column < 1 ||
				!bytes.HasPrefix(b[m.Offset:], []byte("var")) || d.Description == nil || d.Generated == nil || d.Unnamed {
				t.Fatalf("bad declaration %+v for %q", d, b)
			}
		}
		for _, x := range f.Findings {
			if x.Line < 1 || x.Column < 1 || x.File != "" || x.Line > 1+bytes.Count(b, []byte("\n")) {
				t.Fatalf("bad finding %+v for %q", x, b)
			}
		}
		if !bytes.Contains(b, []byte(generatedPackage)) && !reflect.DeepEqual(f, source.File{}) {
			t.Fatalf("file without package mention gave %+v: %q", f, b)
		}
		if g := lang.Recognize(b); !reflect.DeepEqual(f, g) {
			t.Fatalf("non-deterministic result for %q", b)
		}
	}
	if d := time.Since(start); d > 30*time.Second {
		t.Errorf("40000 files took %v", d)
	}
}

// TestLargeFiles checks that 4 MiB adversarial inputs finish quickly with bounded
// work and at most one finding.
func TestLargeFiles(t *testing.T) {
	size := 4 << 20
	prefix := "package p\nimport _caravan \"" + generatedPackage + "\"\n"
	near := strings.Repeat(`x"`+generatedPackage, size/(len(generatedPackage)+2))
	huge := "// \"" + generatedPackage + "\"\n" + strings.Repeat("func f() int { return 1 }\n", size/26)
	manyArgs := prefix + "var _ = _caravan.MarkWagon(" + strings.Repeat("a,", size/2-100)
	unclosed := prefix + "/*" + strings.Repeat(" ", size-100)
	lang := Language()
	for _, tc := range []struct {
		name, src string
		findings  int
	}{
		{"near-miss mentions without closing quote", near, 0},
		{"large file with comment mention", huge, 1},
		{"huge argument list", manyArgs, 1},
		{"unclosed block comment to EOF", unclosed, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			start := time.Now()
			f := lang.Recognize([]byte(tc.src))
			if len(f.Findings) != tc.findings || len(f.Declarations) != 0 {
				t.Errorf("got %d declarations, %d findings; want 0, %d", len(f.Declarations), len(f.Findings), tc.findings)
			}
			if d := time.Since(start); d > 5*time.Second {
				t.Errorf("took %v on 4 MiB input", d)
			}
		})
	}
}
