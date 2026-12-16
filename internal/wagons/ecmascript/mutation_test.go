package ecmascript

import (
	"bytes"
	"math/rand/v2"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/paulxiep/caravan/internal/wagons/source"
)

// TestMutatedHeads feeds both recognizers generated modules that are cut,
// spliced and damaged byte by byte, from a fixed seed. Whatever the bytes,
// a file gives either one declaration or findings, every position lies in
// the file, and the same bytes give the same answer. A panic or a loop
// fails the test.
func TestMutatedHeads(t *testing.T) {
	seeds := []string{
		provider,
		module("caller", fiveArguments),
		"\xef\xbb\xbf#!/usr/bin/env node\n/* h */\n\"use strict\";\n'use client'\n" + provider,
		"import * as $ from 'caravan-rpc/generated'\nconst $pin = $.wagon(\n  'ts',\n  'a.interface.json', // c\n  'A', `x`, f(1, [2]),\n)\nexport {}\n",
		"// \"caravan-rpc/generated\"\nconst x = require(\"caravan-rpc/generated\");\n" + provider,
		"/* \"caravan-rpc/generated\" */ " + strings.ReplaceAll(provider, `"ts"`, `"js"`),
		module("wagon", `"ts", "aA\x41\u{41}.interface.json", "A", "1", "d"`),
	}
	pieces := []string{"\"", "'", "`", "/*", "*/", "//", "\n", "\r", "\\", "(", ")", "[", "{", "}", ",", ";", "$", " ", "\xef\xbb\xbf", "\xff", "\x00", "caravan-rpc/generated", "import", "const", "wagon"}
	rng := rand.New(rand.NewPCG(20261216, 7))
	langs := []source.Language{TypeScript(), JavaScript()}
	start := time.Now()
	for n := 0; n < 40000; n++ {
		b := []byte(seeds[rng.IntN(len(seeds))])
		for range 1 + rng.IntN(4) {
			if len(b) == 0 {
				break
			}
			i := rng.IntN(len(b))
			switch rng.IntN(5) {
			case 0: // a byte replaced
				b[i] = byte(rng.IntN(256))
			case 1: // a piece inserted
				p := pieces[rng.IntN(len(pieces))]
				b = append(b[:i], append([]byte(p), b[i:]...)...)
			case 2: // a run deleted
				j := min(len(b), i+1+rng.IntN(6))
				b = append(b[:i], b[j:]...)
			case 3: // cut short
				b = b[:i]
			case 4: // a run repeated
				j := min(len(b), i+1+rng.IntN(20))
				b = append(b[:j], append(bytes.Clone(b[i:j]), b[j:]...)...)
			}
		}
		for _, lang := range langs {
			f := lang.Recognize(b)
			if len(f.Declarations)+len(f.Findings) > 1 {
				t.Fatalf("%s: %d declarations and %d findings for %q", lang.Name, len(f.Declarations), len(f.Findings), b)
			}
			for _, d := range f.Declarations {
				m := d.Markers[0]
				if len(d.Markers) != 1 || m.Offset < 0 || m.Offset >= len(b) || m.Line < 1 || m.Column < 1 ||
					!bytes.HasPrefix(b[m.Offset:], []byte("const")) || d.Description == nil || d.Generated == nil || d.Unnamed {
					t.Fatalf("%s: a declaration %+v for %q", lang.Name, d, b)
				}
			}
			for _, x := range f.Findings {
				if x.Line < 1 || x.Column < 1 || x.File != "" || x.Line > 1+bytes.Count(b, []byte("\n")) {
					t.Fatalf("%s: a finding %+v for %q", lang.Name, x, b)
				}
			}
			if !bytes.Contains(b, []byte("caravan-rpc/generated")) && !reflect.DeepEqual(f, source.File{}) {
				t.Fatalf("%s: a file without the package's name gave %+v: %q", lang.Name, f, b)
			}
			if g := lang.Recognize(b); !reflect.DeepEqual(f, g) {
				t.Fatalf("%s: two answers for %q", lang.Name, b)
			}
		}
	}
	if d := time.Since(start); d > 30*time.Second {
		t.Errorf("40000 files took %v", d)
	}
}

// TestLargeFiles: a file the size limit allows costs a bounded number of
// passes, whatever it holds.
func TestLargeFiles(t *testing.T) {
	size := 4 << 20
	near := strings.Repeat(`x"caravan-rpc/generated`, size/24) // the name, never between equal marks
	bundle := "// \"caravan-rpc/generated\"\n" + strings.Repeat("function f(){return 1}\n", size/24)
	brackets := importStatement + "const $pin = $.wagon(" + strings.Repeat("a,", size/2-100)
	for _, tc := range []struct {
		name, src string
		findings  int
	}{
		{"the name over and over, never quoted", near, 0},
		{"a bundle that names the package once", bundle, 1},
		{"an argument list of a million items", brackets, 1},
		{"a comment that is not closed to the end", importStatement + "/*" + strings.Repeat(" ", size-100), 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, lang := range []source.Language{TypeScript(), JavaScript()} {
				if f := lang.Recognize([]byte(tc.src)); len(f.Findings) != tc.findings || len(f.Declarations) != 0 {
					t.Errorf("%s: %s", lang.Name, show(f))
				}
			}
		})
	}
}
