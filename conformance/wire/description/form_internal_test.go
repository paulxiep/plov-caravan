package description

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// TestSemanticFixturesInByteForm: a semantic fixture refused for its
// structure or meaning is otherwise in the accepted byte form, so the rule
// it names is the only thing wrong with it.
func TestSemanticFixturesInByteForm(t *testing.T) {
	const dir = "../../../testdata/interface/semantic"
	raw, err := os.ReadFile(filepath.Join(dir, "expect.json"))
	if err != nil {
		t.Fatalf("read expect.json: %v", err)
	}
	var expect map[string]struct{ Verdict, Rule string }
	if err := json.Unmarshal(raw, &expect); err != nil {
		t.Fatalf("decode expect.json: %v", err)
	}
	for name, want := range expect {
		switch want.Rule {
		case RuleDuplicateKey, RuleVoidResult:
			continue // a step 1 or step 2 fault by design
		}
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		root, toks, diag := readText(data, false)
		if diag != nil {
			t.Errorf("%s: %v", name, diag)
			continue
		}
		if diag := checkForm(data, toks, root); diag != nil {
			t.Errorf("%s: %v", name, diag)
			continue
		}
		if string(render(canonical(root, roleRoot))) != string(data) {
			t.Errorf("%s is not in the accepted byte form", name)
		}
	}
}
