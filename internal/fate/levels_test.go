package fate

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/schema"
)

// TestLevels holds the keys of each level to those of the schema, so that a key that the
// format gains is not reported as unknown.
func TestLevels(t *testing.T) {
	var document map[string]any
	if err := json.Unmarshal(schema.Definition(), &document); err != nil {
		t.Fatal(err)
	}
	for _, l := range levels {
		if l.free {
			continue
		}
		keys := map[string]bool{}
		for _, node := range below(document, document, strings.Split(l.at, "/")[1:]) {
			for key := range mapOf(node["properties"]) {
				keys[key] = true
			}
		}
		if got := slices.Sorted(maps.Keys(keys)); !slices.Equal(got, l.keeps) {
			t.Errorf("%q has the keys %q in the schema, and %q here", l.at, got, l.keeps)
		}
	}
}

// below returns the parts of a schema that describe what is at a place under a node.
func below(document, node map[string]any, tokens []string) []map[string]any {
	if ref := textOf(node["$ref"]); ref != "" {
		target := any(document)
		for _, token := range strings.Split(strings.TrimPrefix(ref, "#/"), "/") {
			target = mapOf(target)[token]
		}
		return below(document, mapOf(target), tokens)
	}
	var out []map[string]any
	for _, branch := range listOf(node["oneOf"]) {
		out = append(out, below(document, mapOf(branch), tokens)...)
	}
	if len(tokens) == 0 || tokens[0] == "" {
		return append(out, node)
	}
	if tokens[0] != "*" {
		if member := mapOf(mapOf(node["properties"])[tokens[0]]); member != nil {
			out = append(out, below(document, member, tokens[1:])...)
		}
		return out
	}
	for _, member := range mapOf(node["patternProperties"]) {
		out = append(out, below(document, mapOf(member), tokens[1:])...)
	}
	if items := mapOf(node["items"]); items != nil {
		out = append(out, below(document, items, tokens[1:])...)
	}
	return out
}
