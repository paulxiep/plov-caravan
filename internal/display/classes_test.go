package display

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/schema"
)

type object = map[string]any

// placesOf returns every place a schema describes, each once, in the form the rows
// of classes have.
func placesOf(t *testing.T, doc object) []string {
	t.Helper()
	places := map[string]bool{}
	var walk func(n object, at string)
	walk = func(n object, at string) {
		if len(at) > 200 {
			t.Fatalf("the schema has no end at %s", at)
		}
		places[at] = true
		if ref, ok := n["$ref"].(string); ok {
			target := any(doc)
			for _, token := range strings.Split(strings.TrimPrefix(ref, "#/"), "/") {
				target = target.(object)[token]
			}
			walk(target.(object), at)
		}
		named, _ := n["properties"].(object)
		for key, x := range named {
			walk(x.(object), at+"/"+key)
		}
		patterns, _ := n["patternProperties"].(object)
		for _, x := range patterns {
			walk(x.(object), at+"/*")
		}
		if x, ok := n["items"].(object); ok {
			walk(x, at+"/#")
		}
		branches, _ := n["oneOf"].([]any)
		for _, x := range branches {
			walk(x.(object), at)
		}
	}
	walk(doc, "")
	var out []string
	for at := range places {
		out = append(out, at)
	}
	slices.Sort(out)
	return out
}

func definitionSchema(t *testing.T) object {
	t.Helper()
	var doc object
	if err := json.Unmarshal(schema.Definition(), &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

// unclassed says which places have no class or several, and which rows name no place.
func unclassed(places, rows []string) []string {
	var out []string
	for _, at := range places {
		n := 0
		for _, row := range rows {
			if row == at {
				n++
			}
		}
		if n != 1 {
			out = append(out, fmt.Sprintf("%q has %d classes", at, n))
		}
	}
	for _, row := range rows {
		if !slices.Contains(places, row) {
			out = append(out, fmt.Sprintf("%q is no place of the schema", row))
		}
	}
	return out
}

func rows() []string {
	var out []string
	for _, row := range classes {
		out = append(out, row.place)
	}
	return out
}

// TestEveryPlaceHasOneClass holds the rows to the published schema.
func TestEveryPlaceHasOneClass(t *testing.T) {
	places := placesOf(t, definitionSchema(t))
	for _, problem := range unclassed(places, rows()) {
		t.Error(problem)
	}
	for _, row := range classes {
		if row.class < open || row.class > closed {
			t.Errorf("%q has the class %d", row.place, row.class)
		}
		if under := row.place == "/secrets" || strings.HasPrefix(row.place, "/secrets/"); under != (row.class != open) {
			t.Errorf("%q has the class %d", row.place, row.class)
		}
	}
	t.Logf("%d places", len(places))
	if len(places) < 60 {
		t.Error("too few for the schema")
	}
}

// TestEveryPlaceHasOneClassControls changes the schema and the rows, and requires
// that each change is noticed.
func TestEveryPlaceHasOneClassControls(t *testing.T) {
	want := func(what string, got []string, problem string) {
		if !slices.Equal(got, []string{problem}) {
			t.Errorf("%s: %q, want %q", what, got, problem)
		}
	}
	for def, at := range map[string]string{"entry": "/entries/*/added", "secret": "/secrets/*/added", "backend": "/targets/*/backend/added"} {
		doc := definitionSchema(t)
		doc["$defs"].(object)[def].(object)["properties"].(object)["added"] = object{"type": "string"}
		want("a place added to "+def, unclassed(placesOf(t, doc), rows()), fmt.Sprintf("%q has 0 classes", at))
	}
	places := placesOf(t, definitionSchema(t))
	want("a row left out", unclassed(places, rows()[1:]), `"" has 0 classes`)
	want("a row twice", unclassed(places, append(rows(), "/name")), `"/name" has 2 classes`)
	want("a row too many", unclassed(places, append(rows(), "/nothing")), `"/nothing" is no place of the schema`)
}

// TestItemsBelowNames: every list of the format is below a name that the author chose. So
// a pointer that keeps no written key ends before the number of any item, and loses
// nothing by it that numbers are not told from keys.
func TestItemsBelowNames(t *testing.T) {
	items := 0
	for _, place := range rows() {
		if before, _, ok := strings.Cut(place, "/#"); ok {
			if items++; !strings.Contains(before, "/*") {
				t.Errorf("%s is below no name", place)
			}
		}
	}
	if items == 0 {
		t.Error("the format has no lists")
	}
}
