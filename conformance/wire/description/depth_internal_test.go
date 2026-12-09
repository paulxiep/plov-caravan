package description

import (
	"strings"
	"testing"
)

// nest wraps a scalar in depth containers: "a" for arrays, "o" for objects,
// "m" for alternating object and array. It returns the text and the offset
// of the innermost container's opening byte.
func nest(kind string, depth int) (string, int) {
	var open, close strings.Builder
	innermost := 0
	for i := 0; i < depth; i++ {
		arr := kind == "a" || (kind == "m" && i%2 == 1)
		innermost = open.Len()
		if arr {
			open.WriteString("[")
			close.WriteString("]")
		} else {
			open.WriteString(`{"k":`)
			close.WriteString("}")
		}
	}
	c := close.String()
	return open.String() + `"leaf"` + reverse(c), innermost
}

func reverse(s string) string {
	b := []byte(s)
	for i, j := 0, len(b)-1; i < j; i, j = i+1, j-1 {
		b[i], b[j] = b[j], b[i]
	}
	return string(b)
}

// TestNestingLimit: arrays and objects nest at most 256 deep; one that
// would open at depth 257 is json-syntax at its opening byte. Scalars do not
// count.
func TestNestingLimit(t *testing.T) {
	for _, kind := range []string{"a", "o", "m"} {
		ok, _ := nest(kind, maxDepth)
		if _, _, d := readText([]byte(ok), false); d != nil {
			t.Errorf("%s at depth 256: %v", kind, d)
		}
		deep, at := nest(kind, maxDepth+1)
		_, _, d := readText([]byte(deep), false)
		if d == nil || d.Rule != RuleJSONSyntax || d.Offset != at || d.Expected != "JSON" {
			t.Errorf("%s at depth 257: %v, want json-syntax at offset %d", kind, d, at)
		}
	}
	// The limit is a step-1 syntax fault, found before a duplicate key that
	// comes earlier in the file.
	deep, at := nest("a", maxDepth)
	in := `{"k": 1, "k": ` + deep + `}`
	if _, _, d := readText([]byte(in), false); d == nil || d.Rule != RuleJSONSyntax || d.Offset != at+len(`{"k": 1, "k": `) {
		t.Errorf("duplicate key before depth 257: %v, want json-syntax", d)
	}
}
