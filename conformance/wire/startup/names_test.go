package startup

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

type startupVectors struct {
	Casing []struct {
		Interface string `json:"interface"`
		Suffix    string `json:"suffix"`
	} `json:"casing"`
}

func TestSettingSuffixVectors(t *testing.T) {
	path := filepath.Join("..", "..", "vectors", "startup.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var vec startupVectors
	if err := json.Unmarshal(raw, &vec); err != nil {
		t.Fatalf("unmarshal %s: %v", path, err)
	}
	if len(vec.Casing) != 16 {
		t.Fatalf("expected 16 casing vectors, got %d", len(vec.Casing))
	}
	for _, tc := range vec.Casing {
		got := SettingSuffix(tc.Interface)
		if got != tc.Suffix {
			t.Errorf("SettingSuffix(%q) = %q, want %q", tc.Interface, got, tc.Suffix)
		}
	}
}
