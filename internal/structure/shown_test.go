package structure

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/display"
)

// TestShown looks at the findings of one definition as a value built in Go, where the
// place alone decides, and as a text of which some parts are not their place's own.
func TestShown(t *testing.T) {
	schema, err := Definition()
	if err != nil {
		t.Fatal(err)
	}
	definition := func(member string) any {
		var v any
		decoder := json.NewDecoder(strings.NewReader(`{"caravan": "0.1", "name": "shop", ` + member + `, "targets": {"local": {"runtime": "docker-compose"}}}`))
		decoder.UseNumber()
		if err := decoder.Decode(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	const (
		api     = `"entries": {"api": {}}, `
		resKeys = `the keys here are "composition"`
	)
	long := strings.Repeat("a", 64)
	for name, c := range map[string]struct {
		member string
		// notOwn has the pointers of the parts whose text is shared, with "key " before
		// one of a key.
		notOwn []string
		// built is the finding where all may be shown, and text the one with notOwn.
		built, text [3]string
	}{
		"an unknown key": {api + `"resources": {"db": {"type": "kv", "extra": 1}}`, []string{"key /resources/db/extra"},
			[3]string{"/resources/db/extra", `unknown key "extra" in the resource "db"`, "remove it: " + resKeys},
			[3]string{"/resources/db", `unknown key in the resource "db"`, "remove it: " + resKeys}},
		"the name above it": {api + `"resources": {"db": {"type": "kv", "extra": 1}}`, []string{"key /resources/db"},
			[3]string{"/resources/db/extra", `unknown key "extra" in the resource "db"`, "remove it"},
			[3]string{"/resources", `unknown key "extra" in a resource`, "remove it"}},
		"a name": {`"entries": {"Api": {}}`, []string{"key /entries/Api"},
			[3]string{"/entries/Api", `"Api" cannot be the name of an entry: `, `write "api"`},
			[3]string{"/entries", `this key cannot be the name of an entry: `, "write "}},
		"a name that is too long": {`"entries": {"` + long + `": {}}`, []string{"key /entries/" + long},
			[3]string{"/entries/" + long, `" cannot be the name of an entry: it has 64 characters, and at most `, "shorten it"},
			[3]string{"/entries", `this key cannot be the name of an entry: it has too many characters: at most `, "shorten it"}},
		"a value that is too long": {api + `"default_target": "` + long + `"`, []string{"/default_target"},
			[3]string{"/default_target", `"default_target" has 64 characters, and at most `, "shorten it"},
			[3]string{"/default_target", `"default_target" has too many characters: at most `, "shorten it"}},
		"a form": {api + `"default_target": "Local"`, []string{"/default_target"},
			[3]string{"/default_target", `"default_target" cannot be "Local": `, `write "local"`},
			[3]string{"/default_target", `"default_target" does not take the value it has: `, "write "}},
		"a number for a text": {api + `"default_target": 7`, []string{"/default_target"},
			[3]string{"/default_target", `"default_target" must be a name, not the number 7`, `write a name such as "web"`},
			[3]string{"/default_target", `"default_target" must be a name, not a number`, `write a name such as "web"`}},
		"a truth value for a text": {api + `"compose": true`, []string{"/compose"},
			[3]string{"/compose", `"compose" must be a path, not true`, `put it in quotes: "true"`},
			[3]string{"/compose", `"compose" must be a path, not a truth value`, `put it in quotes`}},
		"a text for a number": {`"entries": {"api": {"triggers": [{"http": {"port": "8080"}}]}}`, []string{"/entries/api/triggers/0/http/port"},
			[3]string{"/entries/api/triggers/0/http/port", `"http.port" of trigger 1 of the entry "api" must be a whole number from 1 to 65535, not the text "8080"`, `write 8080 without the quotes`},
			[3]string{"/entries/api/triggers/0/http/port", `"http.port" of trigger 1 of the entry "api" must be a whole number from 1 to 65535, not a text`, `write it without the quotes`}},
		"a number out of range": {`"entries": {"api": {"triggers": [{"http": {"port": 70000}}]}}`, []string{"/entries/api/triggers/0/http/port", "key /entries/api"},
			[3]string{"/entries/api/triggers/0/http/port", `"http.port" of trigger 1 of the entry "api" cannot be 70000: `, "write 65535 or less"},
			[3]string{"/entries", `"http.port" of trigger 1 of an entry does not take the value it has: `, "write 65535 or less"}},
		"a text for a list": {`"entries": {"api": {"uses": "db"}}`, []string{"/entries/api/uses"},
			[3]string{"/entries/api/uses", `"uses" of the entry "api" must be a list`, `write it as a list: ["db"]`},
			[3]string{"/entries/api/uses", `"uses" of the entry "api" must be a list`, `write it as the one item of a list`}},
	} {
		t.Run(name, func(t *testing.T) {
			value := definition(c.member)
			diagnose := func(given Given) finding {
				r := schema.Diagnose(value, given)
				if r.Len() != 1 {
					t.Fatalf("%d findings", r.Len())
				}
				return r.advise(0)
			}
			holds := func(f finding, want [3]string) {
				t.Helper()
				if f.Pointer != want[0] || !strings.Contains(f.Message, want[1]) || !strings.HasPrefix(f.Hint, want[2]) {
					t.Errorf("got\n%q %q %q\nwant\n%q", f.Pointer, f.Message, f.Hint, want)
				}
			}
			built := diagnose(Given{View: display.Built()})
			holds(built, c.built)
			text := diagnose(Given{View: display.Written(func(pointer string, onKey bool) bool {
				if onKey {
					pointer = "key " + pointer
				}
				return !slices.Contains(c.notOwn, pointer)
			})})
			holds(text, c.text)
			if text.Exact != built.Exact || built.Exact != built.Pointer || text.OnKey != built.OnKey {
				t.Errorf("the exact pointers are %q and %q", text.Exact, built.Exact)
			}
			if all := diagnose(Given{View: display.Written(func(string, bool) bool { return true })}); all.Finding != built.Finding {
				t.Errorf("with everything its own\n%+v\nand built\n%+v", all.Finding, built.Finding)
			}
		})
	}
}

// TestFindingsStayApart: findings that differ only in what is withheld are as many, in
// the same order, as where it is shown.
func TestFindingsStayApart(t *testing.T) {
	schema, err := Definition()
	if err != nil {
		t.Fatal(err)
	}
	value := map[string]any{
		"caravan": "0.1", "name": "shop", "entries": map[string]any{"api": map[string]any{}},
		"targets": map[string]any{"local": map[string]any{"runtime": "docker-compose"}},
		"secrets": map[string]any{"stripe": map[string]any{"b": "1", "a": "1", "c": "1"}},
	}
	r := schema.Diagnose(value, Given{View: display.Built()})
	if r.Len() != 3 {
		t.Fatalf("%d findings", r.Len())
	}
	for i, want := range []string{"/secrets/stripe/a", "/secrets/stripe/b", "/secrets/stripe/c"} {
		if f := r.Advise(i); f.Exact != want || f.Pointer != "/secrets/stripe" || f.Message != `unknown key in the secret "stripe"` || !f.OnKey {
			t.Errorf("%+v", f)
		}
	}
}

// TestChangedView: of a loaded value that was changed since, no written text is shown and
// a pointer keeps no written key. The advice that repeats nothing is still there, and so
// are the exact pointers. The same value built in Go shows what the place may show.
func TestChangedView(t *testing.T) {
	schema, err := Definition()
	if err != nil {
		t.Fatal(err)
	}
	port := map[string]any{"triggers": []any{map[string]any{"http": map[string]any{"port": "zq8080"}}}}
	value := map[string]any{
		"caravan": "0.1", "name": "Zqshop", "entries": map[string]any{"Zqapi": map[string]any{}, "zqweb": port},
		"resources": map[string]any{"zqdb": map[string]any{"type": "db.sqk", "zqextra": "zqvalue"}},
		"secrets":   map[string]any{"zqstripe": map[string]any{"id": json.Number("90210")}},
		"targets":   map[string]any{"zqlocal": map[string]any{"runtime": "docker-compose"}},
		"zqunknown": "zqvalue",
	}
	type said struct{ exact, pointer, message, hint string }
	of := func(view display.View) map[string]said {
		out := map[string]said{}
		r := schema.Diagnose(value, Given{View: view})
		for i := range r.Len() {
			f := r.Advise(i)
			out[f.Exact] = said{f.Exact, f.Pointer, f.Message, f.Hint}
		}
		return out
	}
	written := func(s said) bool {
		all := strings.ToLower(s.pointer + "\n" + s.message + "\n" + s.hint)
		return strings.Contains(all, "zq") || strings.Contains(all, "90210") || strings.Contains(all, "sqk")
	}
	built, changed, zero := of(display.Built()), of(display.Changed()), of(display.View{})
	pointers := map[string]string{
		"/name": "/name", "/entries/Zqapi": "/entries", "/entries/zqweb/triggers/0/http/port": "/entries",
		"/resources/zqdb/type": "/resources", "/resources/zqdb/zqextra": "/resources", "/secrets/zqstripe/id": "/secrets", "/zqunknown": "",
	}
	if len(built) != len(pointers) || len(changed) != len(pointers) {
		t.Fatalf("%d findings, and %d of the changed value: %+v", len(built), len(changed), built)
	}
	for exact, pointer := range pointers {
		c, ok := changed[exact]
		if !ok || c.pointer != pointer || written(c) || c.hint == "" || c.message == "" {
			t.Errorf("changed: %+v, want the pointer %q", c, pointer)
		}
		if zero[exact] != c {
			t.Errorf("the zero View gives %+v, and a changed value %+v", zero[exact], c)
		}
		if b := built[exact]; b.pointer != exact || !written(b) {
			t.Errorf("built: %+v", b)
		}
	}
	if got := changed["/resources/zqdb/type"].hint; got != `did you mean "db.sql"?` {
		t.Errorf("the advice that repeats nothing is %q", got)
	}
}

// TestItemsAndDigits: a part is named by the number of an item only in a list. A key that
// looks like one, of a map where a list belongs, is named as a key or not at all.
func TestItemsAndDigits(t *testing.T) {
	inside := map[string]any{"4711": "x"}
	tree := func(v any) any {
		return map[string]any{"entries": map[string]any{"web": map[string]any{"triggers": v, "uses": v}}}
	}
	for _, c := range []struct {
		value any
		place []string
		own   bool
		want  string
	}{
		{[]any{"a", "b"}, []string{"triggers", "1"}, true, `trigger 2 of the entry "web"`},
		{[]any{"a", "b"}, []string{"uses", "1"}, true, `item 2 of "uses" of the entry "web"`},
		{inside, []string{"triggers", "4711"}, true, `"triggers.4711" of the entry "web"`},
		{inside, []string{"triggers", "4711"}, false, `a value in "triggers" of an entry`},
		{inside, []string{"uses", "4711"}, false, `a value in "uses" of an entry`},
	} {
		s := shows{view: display.Written(func(string, bool) bool { return c.own })}
		if got := s.subject(tree(c.value), append([]string{"entries", "web"}, c.place...)); got != c.want {
			t.Errorf("%q, its own %t: %q, want %q", c.place, c.own, got, c.want)
		}
	}
}
