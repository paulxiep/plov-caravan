package fate

import (
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/display"
	"github.com/paulxiep/caravan/internal/edit"
	"github.com/paulxiep/caravan/internal/load"
	"github.com/paulxiep/caravan/internal/structure"
)

func plainly(string, bool) bool { return true }

// TestHint asks about the parts of a file that states its version.
func TestHint(t *testing.T) {
	const text = `
caravan: "0.1"
entries: {api: {path: a, dockerfile: D, triggers: [{stream: {from: x}}]}, web: {path: w}}
seams: {Render: {path: a, image_target: fn}, Call: {image_target: fn}}
resources:
  db: {type: db.sql, dbname: marker, kind: postgres, composition: by-id}
  two: {type: db.sql, dbname: marker, database: other, kind: marker}
  q: {type: queue}
  s: {type: stream}
secrets:
  a: {from: env, path: API_KEY}
  b: {from: store, path: marker}
  c: {from: env, path: marker}
  d: {from: store, path: ""}
targets:
  prod: {runtime: aws, vpc: marker, seams: {Call: lambda}, entries: {api: lambda, web: container}, composition: {q: {mode: cloud-managed, kind: rabbitmq}}}
  dev: {runtime: docker-compose, entries: {api: batch}, seams: {Render: lambda}, default_composition: by-id, composition: {q: {kind: rabbitmq}, db: by-id}}
`
	for _, c := range []struct{ pointer, key, says string }{
		{"/entries/api/dockerfile", "", `"build.dockerfile"`},
		{"/entries/api/triggers/0/stream", "", "remove the trigger"},
		{"/entries/api/path", "", ""},
		{"/entries/api/nmae", "", ""},
		{"/seams/Render/path", "provider", `by "provider"`},
		{"/seams/Render/image_target", "", `remove "image_target"`},
		{"/seams/Call/image_target", "function_stage", `rename "image_target" to "function_stage"`},
		{"/resources/db/dbname", "database", `rename "dbname" to "database"`},
		{"/resources/db/kind", "variant", `rename "kind" to "variant"`},
		{"/resources/db/composition", "", "remove it"},
		{"/resources/two/dbname", "database", "decide which holds"},
		{"/resources/two/kind", "variant", `"variant" takes the name of an engine`},
		{"/resources/s/type", "", "nothing in its place"},
		{"/secrets/a/path", "name", `rename "path" to "name"`},
		{"/secrets/b/path", "id", `rename "path" to "id"`},
		{"/secrets/c/path", "name", "takes a setting name"},
		{"/secrets/d/path", "id", `state "id"`},
		{"/targets/prod/vpc", "", "a network"},
		{"/targets/prod/entries/api", "", "remove the entry from the map"},
		{"/targets/prod/entries/web", "", ""},
		{"/targets/prod/composition/q/kind", "", "had no effect"},
		{"/targets/dev/entries/api", "", `write "container"`},
		{"/targets/dev/seams/Render", "", `"inproc"`},
		{"/targets/dev/default_composition", "", "remove it"},
		{"/targets/dev/composition/db", "", "remove it"},
		{"/targets/dev/composition/q/kind", "variant", `rename "kind" to "variant"`},
		{"/nothing/here", "", ""}, {"", "", ""}, {"entries", "", ""}, {"/entries/api/triggers/7/stream", "", ""},
	} {
		tree := read(t, text).Tree
		hint, key := Hint(tree, c.pointer, true, plainly)
		if key != c.key || !strings.Contains(hint, c.says) || (hint == "") != (c.says == "") {
			t.Errorf("%s: %q for %q", c.pointer, hint, key)
		}
		described, same := Hint(tree, c.pointer, false, plainly)
		if same != key || (described == "") != (hint == "") {
			t.Errorf("%s: %q for %q where it only describes, and for %q where it advises", c.pointer, described, same, key)
		}
		if strings.Contains(described, display.EditReachesFurther) || strings.Contains(described, "rename") || strings.Contains(described, "remove") {
			t.Errorf("%s: more than the rule where no edit is to be told: %q", c.pointer, described)
		}
		if strings.Contains(hint+described, "marker") || strings.Contains(hint, `"api"`) {
			t.Errorf("%s: written text in %q", c.pointer, hint)
		}
		if bare, k := Hint(tree, c.pointer, true, nil); bare != hint || k != key {
			t.Errorf("%s: without an answer about its parts, %q", c.pointer, bare)
		}
	}
}

// TestHintAtSharedText: where one of the parts that a fix writes is not plain, the hint has
// the rule and no edit.
func TestHintAtSharedText(t *testing.T) {
	tree := read(t, "{resources: {db: {type: db.sql, dbname: a}}, seams: {R: {uses: [x]}}, entries: {api: {path: a}}}").Tree
	for pointer, shared := range map[string]string{
		"/resources/db/dbname": "/resources/db/dbname",
		"/seams/R/uses":        "/entries/api/uses", // where the fix adds
	} {
		asked := false
		hint, _ := Hint(tree, pointer, true, func(p string, onKey bool) bool {
			asked = asked || p == shared || strings.HasPrefix(shared, p)
			return !(p == shared || p != "" && strings.HasPrefix(shared, p+"/"))
		})
		if !asked || !strings.HasSuffix(hint, display.EditReachesFurther) {
			t.Errorf("%s: %q", pointer, hint)
		}
	}
}

// TestRenamesAreTaken: for every place that a rename or a set value writes in the cases,
// the schema takes the value there, as it does in a file that states its version.
func TestRenamesAreTaken(t *testing.T) {
	schema, err := structure.Definition()
	if err != nil {
		t.Fatal(err)
	}
	renames := 0
	for _, c := range cases {
		f := fileOf(t, c.text)
		for _, found := range f.findings() {
			if found.row.key == "" {
				continue
			}
			for _, o := range adviceOf(f, found.hit).offers {
				if !o.renames {
					continue
				}
				renames++
				tree := applied(t, f.tree, c.with(t, o))
				for _, failure := range schema.Check(tree) {
					if slices.ContainsFunc(o.edits[1:], func(e edit.Edit) bool { return failure.Pointer == e.Pointer }) {
						t.Errorf("%s: after %q the schema refuses %s", c.name, o.words, failure.Pointer)
					}
				}
			}
		}
	}
	if renames < 10 {
		t.Errorf("only %d renames were tried", renames)
	}
}

// TestSharedText: a file whose parts are written elsewhere gets the rules and no edit, and
// names nothing that is not its own.
func TestSharedText(t *testing.T) {
	for _, text := range []string{
		"resources:\n  a: &db {type: cache, kind: redis}\n  b: *db\n",
		"x: &k kind\nresources:\n  a: {type: cache, *k : redis}\n",
		"base: &b {kind: redis}\nresources:\n  a: {<<: *b, type: cache}\n",
	} {
		r := read(t, text)
		n := 0
		for _, d := range Check("caravan.yaml", r.Tree, r.Places) {
			if d.Code == "fate.renamed" {
				n++
				if !strings.HasSuffix(d.Hint, display.EditReachesFurther) || strings.Contains(d.Hint, "rename") {
					t.Errorf("%s: %s", d.Pointer, d.Hint)
				}
			}
		}
		if n == 0 {
			t.Errorf("nothing was renamed in\n%s", text)
		}
	}
	const uses = "seams: {R: {path: a}}\nentries:\n  &m marker: {path: a, dockerfile: *m}\n"
	r := read(t, uses)
	if r.Version != load.VersionAbsent {
		t.Fatal(r.Version)
	}
	for _, d := range Check("caravan.yaml", r.Tree, r.Places) {
		if strings.Contains(d.Pointer+d.Message+d.Hint, "marker") {
			t.Errorf("%+v", d)
		}
	}
}

// TestHintsOfOneValue: asked one after another, in either order, the parts of one value get
// the answers that each gets alone.
func TestHintsOfOneValue(t *testing.T) {
	asked := 0
	for _, c := range cases {
		tree := read(t, c.text).Tree
		var pointers []string
		var walk func(at string, v any)
		walk = func(holder string, v any) {
			for key, member := range mapOf(v) {
				pointers = append(pointers, holder+at(key))
				walk(holder+at(key), member)
			}
			for i, item := range listOf(v) {
				walk(holder+at(decimal(i)), item)
			}
		}
		walk("", tree)
		slices.Sort(pointers)
		for range 2 {
			together := HintsOf(tree, plainly)
			for _, pointer := range pointers {
				hint, key := Hint(tree, pointer, true, plainly)
				if h, k := together.Hint(pointer, true); h != hint || k != key {
					t.Errorf("%s: %s: %q for %q, and alone %q for %q", c.name, pointer, h, k, hint, key)
				}
				if hint != "" {
					asked++
				}
			}
			slices.Reverse(pointers)
		}
	}
	if asked < 50 {
		t.Errorf("only %d hints", asked)
	}
}

// TestHintPastTheBudget: where the findings of a value cannot all be held together, a hint
// is the rule of the format, and tells no edit.
func TestHintPastTheBudget(t *testing.T) {
	r := read(t, "{resources: {db: {type: cache, kind: redis}, two: {type: cache, kind: redis}}}")
	h := HintsOf(r.Tree, r.Places.Plain)
	whole, key := h.Hint("/resources/db/kind", true)
	rule, _ := h.Hint("/resources/db/kind", false)
	if whole == rule || key != "variant" {
		t.Fatalf("%q, %q", whole, key)
	}
	for budget := range 200 {
		h := HintsOf(r.Tree, r.Places.Plain)
		h.work = newWork(budget)
		if got, key := h.Hint("/resources/db/kind", true); key != "variant" || got != whole && got != rule || budget < 20 && got != rule {
			t.Fatalf("with %d steps: %q, %q", budget, got, key)
		}
	}
}
