package codegen

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

type goHeadVector struct {
	Name   string `json:"name"`
	Source string `json:"source"`
	Expect struct {
		Kind      HeadKind `json:"kind"`
		Form      string   `json:"form"`
		File      string   `json:"file"`
		Interface string   `json:"interface"`
		Version   string   `json:"version"`
		Digest    string   `json:"digest"`
		Line      int      `json:"line"`
		Column    int      `json:"column"`
	} `json:"expect"`
}

func TestParseGoHeadVectors(t *testing.T) {
	path := filepath.Join("..", "..", "..", "..", "testdata", "wagons", "go-heads.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var vectors []goHeadVector
	if err := json.Unmarshal(raw, &vectors); err != nil {
		t.Fatalf("unmarshal %s: %v", path, err)
	}
	if len(vectors) == 0 {
		t.Fatalf("no vectors in %s", path)
	}
	for _, tc := range vectors {
		t.Run(tc.Name, func(t *testing.T) {
			got := ParseGoHead([]byte(tc.Source))
			if got.Kind != tc.Expect.Kind {
				t.Fatalf("Kind = %q, want %q (got=%+v)", got.Kind, tc.Expect.Kind, got)
			}
			if got.Form != tc.Expect.Form {
				t.Errorf("Form = %q, want %q", got.Form, tc.Expect.Form)
			}
			if got.File != tc.Expect.File {
				t.Errorf("File = %q, want %q", got.File, tc.Expect.File)
			}
			if got.Interface != tc.Expect.Interface {
				t.Errorf("Interface = %q, want %q", got.Interface, tc.Expect.Interface)
			}
			if got.Version != tc.Expect.Version {
				t.Errorf("Version = %q, want %q", got.Version, tc.Expect.Version)
			}
			if got.Digest != tc.Expect.Digest {
				t.Errorf("Digest = %q, want %q", got.Digest, tc.Expect.Digest)
			}
			if got.Line != tc.Expect.Line || got.Column != tc.Expect.Column {
				t.Errorf("pos = (%d,%d), want (%d,%d)", got.Line, got.Column, tc.Expect.Line, tc.Expect.Column)
			}
		})
	}
}

func TestParseGoHeadEdgeCases(t *testing.T) {
	t.Run("newline-after-keywords", func(t *testing.T) {
		src := "package\np\nimport\n_caravan \"github.com/paulxiep/caravan/rpc/go/generated\"\nvar\n_ = _caravan.MarkWagon(\"go\", \"a.interface.json\", \"A\", \"1.0.0\", \"sha256:00\")\n"
		got := ParseGoHead([]byte(src))
		if got.Kind != HeadWagon || got.Interface != "A" {
			t.Fatalf("got %+v, want wagon A", got)
		}
	})

	t.Run("empty-semicolon-before-import-not-listed", func(t *testing.T) {
		src := "package p;; import _caravan \"github.com/paulxiep/caravan/rpc/go/generated\"\nvar _ = _caravan.MarkWagon(\"go\", \"a.interface.json\", \"A\", \"1.0.0\", \"sha256:00\")\n"
		got := ParseGoHead([]byte(src))
		if got.Kind != HeadMarkerNotListed {
			t.Fatalf("got %+v, want marker-not-listed", got)
		}
	})

	t.Run("empty-semicolon-inside-import-group-not-listed", func(t *testing.T) {
		src := "package p\nimport (;\n\t_caravan \"github.com/paulxiep/caravan/rpc/go/generated\"\n)\nvar _ = _caravan.MarkWagon(\"go\", \"a.interface.json\", \"A\", \"1.0.0\", \"sha256:00\")\n"
		got := ParseGoHead([]byte(src))
		if got.Kind != HeadMarkerNotListed {
			t.Fatalf("got %+v, want marker-not-listed", got)
		}
	})

	t.Run("cr-in-raw-backtick-import-stripped", func(t *testing.T) {
		src := "package p\nimport _caravan `github.com/paulxiep/caravan/rpc/go/generated`\nvar _ = _caravan.MarkWagon(\"go\", \"a.interface.json\", \"A\", \"1.0.0\", \"sha256:00\")\n"
		// Also test another raw import containing \r in a grouped import.
		src2 := "package p\nimport (\n\t_ `fmt\r`\n\t_caravan `github.com/paulxiep/caravan/rpc/go/generated`\n)\nvar _ = _caravan.MarkWagon(\"go\", \"a.interface.json\", \"A\", \"1.0.0\", \"sha256:00\")\n"
		if got := ParseGoHead([]byte(src)); got.Kind != HeadWagon {
			t.Fatalf("src: got %+v, want wagon", got)
		}
		if got := ParseGoHead([]byte(src2)); got.Kind != HeadWagon {
			t.Fatalf("src2: got %+v, want wagon", got)
		}
	})

	t.Run("backslash-newline-in-string-is-source-malformed", func(t *testing.T) {
		src := "package p\nimport _caravan \"github.com/paulxiep/caravan/rpc/go/generated\"\nvar _ = _caravan.MarkWagon(\"go\", \"bad\\\n\", \"A\", \"1.0.0\", \"sha256:00\")\n"
		got := ParseGoHead([]byte(src))
		if got.Kind != HeadSourceMalformed || got.Line != 3 {
			t.Fatalf("got %+v, want source-malformed on line 3", got)
		}
	})

	t.Run("newline-after-arg-is-marker-malformed", func(t *testing.T) {
		src := "package p\nimport _caravan \"github.com/paulxiep/caravan/rpc/go/generated\"\nvar _ = _caravan.MarkWagon(\"go\"\n, \"a.interface.json\", \"A\", \"1.0.0\", \"sha256:00\")\n"
		got := ParseGoHead([]byte(src))
		if got.Kind != HeadMarkerMalformed || got.Line != 3 {
			t.Fatalf("got %+v, want marker-malformed on line 3", got)
		}
	})
}
