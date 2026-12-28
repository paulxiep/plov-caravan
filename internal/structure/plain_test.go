package structure

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/display"
)

// eachBroken calls visit with each rejected file of the corpus, and with the
// files the schema accepts, each changed at one place: another kind of value, a
// key more, a key less or a key under a wrong name. Of the changes of one kind
// that give the same failures only the first is visited.
func eachBroken(t *testing.T, visit func(name string, v any)) {
	t.Helper()
	s := definition(t)
	c := checkCorpus(corpusDir, keysFile, s)
	for _, name := range c.in(rejectDir) {
		visit(name, c.values[name])
	}
	seen := map[string]bool{}
	try := func(kind, name string, v any) {
		id := kind
		for _, f := range s.Check(v) {
			id += " " + f.Keyword + f.Location + " " + strings.Join(f.Want, ",")
			if f.Keyword == "required" {
				id += f.Member
			}
		}
		if id != kind && !seen[id] {
			seen[id] = true
			visit(name+", "+kind, v)
		}
	}
	for _, dir := range []string{acceptDir, validDir} {
		for _, name := range c.in(dir) {
			v := c.values[name]
			for _, p := range pointers(v, "") {
				for _, x := range []any{nil, true, json.Number("0"), json.Number("8080"), "8080", "Api", "", []any{}, []any{"a"}, map[string]any{}, map[string]any{"x": "y"}} {
					try(fmt.Sprintf("%T %v", x, x), name, replace(copied(v), p, x))
				}
				holder, last := cutLast(p)
				if _, ok := at(v, holder).(map[string]any); ok {
					less := copied(v)
					delete(at(less, holder).(map[string]any), last)
					try("a key less", name, less)
					for _, k := range []string{last + "x", strings.ToUpper(last), "-"} {
						other := replace(copied(less), holder+"/"+pointerEscapes.Replace(k), at(v, p))
						try("another name", name, other)
					}
				}
				if _, ok := at(v, p).(map[string]any); ok {
					for _, k := range []string{"nothing", "Nam", "stream"} {
						more := copied(v)
						at(more, p).(map[string]any)[k] = "x"
						try("a key more, "+k, name, more)
					}
				}
			}
		}
	}
}

// pointers returns the pointer of every place below at, sorted.
func pointers(v any, at string) []string {
	var out []string
	switch v := v.(type) {
	case map[string]any:
		for k, x := range v {
			p := at + pointer([]string{k})
			out = append(append(out, p), pointers(x, p)...)
		}
	case []any:
		for i, x := range v {
			p := fmt.Sprint(at, "/", i)
			out = append(append(out, p), pointers(x, p)...)
		}
	}
	slices.Sort(out)
	return out
}

// stated returns the values, keys and numbers a schema object states, with those
// of all that it holds or refers to.
func stated(s *Schema, v any, seen map[string]bool, out map[string]bool) {
	switch v := v.(type) {
	case map[string]any:
		if ref, ok := v["$ref"].(string); ok && !seen[ref] {
			seen[ref] = true
			stated(s, valueAt(s.doc, tokensOf(ref)), seen, out)
		}
		if keys, ok := v["properties"].(map[string]any); ok {
			for k := range keys {
				out[quote(k)] = true
			}
		}
		listed, _ := v["enum"].([]any)
		if c, ok := v["const"]; ok {
			listed = append(slices.Clone(listed), c)
		}
		for _, x := range listed {
			out[quote(text(x))] = true
		}
		for _, k := range []string{"minimum", "maximum", "maxLength"} {
			if n, ok := v[k]; ok {
				out[plain(n)] = true
			}
		}
		for _, x := range v {
			stated(s, x, seen, out)
		}
	case []any:
		for _, x := range v {
			stated(s, x, seen, out)
		}
	}
}

var (
	quotedOrNumber = regexp.MustCompile(`"(?:[^"\\]|\\.)*"|[0-9]+`)
	suggests       = regexp.MustCompile(`such as|did you mean|closest|of that form|^(?:write|add|remove|put|give|shorten|choose)\b|, or (?:write|give|add)`)
)

// checkWithheld checks the hint of a finding whose part is not plain: how it was
// made, and that its text names nothing the schema does not state of the place.
func checkWithheld(t *testing.T, s *Schema, x Failure, f finding) {
	t.Helper()
	if !f.Withheld || f.source || f.limit == (constraint{}) || f.Hint != f.limit.text || f.Hint == "" || f.proposes != nil {
		t.Errorf("%s: not a constraint alone: %+v", f.Exact, f)
	}
	if m := suggests.FindString(f.Hint); m != "" {
		t.Errorf("%s: %q reads as advice: %q", f.Exact, m, f.Hint)
	}
	allowed := map[string]bool{}
	// What one alternative of a choice refuses is a matter of the whole choice.
	place := holder(x.Location)
	if i := slices.Index(place, "oneOf"); i >= 0 {
		place = place[:i]
	}
	stated(s, valueAt(s.doc, place), map[string]bool{}, allowed)
	rest := f.Hint
	// The rule of a form in words has the characters the form allows.
	held, _ := json.Marshal(s.nodeAt(holder(x.Location)))
	for _, form := range forms {
		pattern, _ := json.Marshal(form.pattern.String())
		if strings.Contains(string(held), string(pattern)) {
			rest = strings.ReplaceAll(rest, form.rule, "")
			rest = strings.ReplaceAll(rest, fmt.Sprintf("with at most %d characters", form.most), "")
		}
	}
	for _, m := range quotedOrNumber.FindAllString(rest, -1) {
		if !allowed[m] {
			t.Errorf("%s: the schema does not state %s of this place: %q", f.Exact, m, f.Hint)
		}
	}
}

// TestNotPlain has each finding of many wrong values at a part that is not plain,
// while the other parts are.
func TestNotPlain(t *testing.T) {
	t.Parallel()
	s := definition(t)
	values, withheld, kinds := 0, 0, map[string]bool{}
	eachBroken(t, func(name string, v any) {
		values++
		full := advise(s.Diagnose(v, Given{View: display.Built()}))
		for i, f := range full {
			var asked []string
			r := s.Diagnose(v, Given{View: display.Built(), Plain: func(p string, onKey bool) bool {
				asked = append(asked, fmt.Sprint(p, onKey))
				return p != f.Exact || onKey != f.OnKey
			}})
			if r.Len() != len(full) {
				t.Fatalf("%s: %d findings, and %d with every part plain", name, r.Len(), len(full))
			}
			before := r.checks
			got := r.advise(i)
			if r.checks != before {
				t.Errorf("%s: %s: the schema was asked %d times for a hint that tells no edit", name, f.Exact, r.checks-before)
			}
			if want := []string{fmt.Sprint(f.Exact, f.OnKey)}; !slices.Equal(asked, want) {
				t.Errorf("%s: asked whether %q are plain, want %q", name, asked, want)
			}
			checkWithheld(t, s, r.problems[i].Failure, got)
			withheld++
			kinds[r.problems[i].Keyword] = true
			got.Hint, got.Withheld = f.Hint, false
			if got.Finding != f.Finding {
				t.Errorf("%s: got %+v, and where it is plain %+v", name, got.Finding, f.Finding)
			}
			for j, other := range full {
				same := other.Exact == f.Exact && other.OnKey == f.OnKey
				if len(full) < 8 && !same && r.Advise(j) != other.Finding {
					t.Errorf("%s: the hint at %s changed with what is plain at %s", name, other.Exact, f.Exact)
				}
			}
		}
		if t.Failed() {
			t.FailNow()
		}
	})
	if len(kinds) != len(rules) {
		t.Errorf("only the keywords %q were seen", slices.Sorted(maps.Keys(kinds)))
	}
	t.Logf("%d wrong values; %d findings at a part that is not plain", values, withheld)
}

// TestProposalsFollowed follows every hint of many wrong values.
func TestProposalsFollowed(t *testing.T) {
	t.Parallel()
	values, proposals := 0, 0
	eachBroken(t, func(name string, v any) {
		values++
		proposals += checkProposals(t, v)
		if t.Failed() {
			t.Fatal(name)
		}
	})
	if proposals == 0 {
		t.Error("nothing was followed")
	}
	t.Logf("%d wrong values; %d proposals followed", values, proposals)
}

// notPlain returns a Plain that says no to what is at or below some pointers. A
// pointer that ends in ":" stands for the value there and all below it, and not
// for the key.
func notPlain(parts ...string) func(string, bool) bool {
	return func(p string, onKey bool) bool {
		return !slices.ContainsFunc(parts, func(part string) bool {
			whole, valueOnly := strings.CutSuffix(part, ":")
			return p == whole && !(valueOnly && onKey) || strings.HasPrefix(p, whole+"/")
		})
	}
}

// TestNotPlainParts has parts for which an edit that does at one place does harm
// at another. A plain typo beside them keeps its hint.
func TestNotPlainParts(t *testing.T) {
	const (
		typo  = `"resources":{"jobs":{"type":"queue","retension":"4d"}}`
		keeps = `unknown-key /resources/jobs/retension | did you mean "retention"?`
		name  = `a name here is a lowercase letter, then lowercase letters, digits, "_" or "-", with at most 63 characters`
		wagon = `a wagon's name is a capital letter, then letters or digits`
		entry = `the keys here are "language", "path", "singleton", "triggers" and "uses"`
	)
	for _, tc := range []struct {
		name, members string
		parts         []string
		want          []string // without the typo
	}{
		{"a name that two maps want written in two ways",
			`"targets":{"cloud":{"runtime":"aws","entries":{"Api":"function"},"seams":{"Api":"function","api":"function"}}}`,
			[]string{"/targets/cloud/entries:", "/targets/cloud/seams:"}, []string{
				`invalid-name /targets/cloud/entries/Api | ` + name,
				`invalid-name /targets/cloud/seams/api | ` + wagon}},
		{"an unknown key of which a part is used elsewhere", `"entries":{"web":{"dockerfile":{"path":"x"}}}`,
			[]string{"/entries/web/dockerfile"}, []string{`unknown-key /entries/web/dockerfile | ` + entry}},
		{"one map as a target and as a secret", `"targets":{"cloud":{"runtme":"aws"}},"secrets":{"key":{"runtme":"aws"}}`,
			[]string{"/targets/cloud:", "/secrets/key:"}, []string{
				`unknown-key /secrets/key | the keys here are "from", "id" and "name"`,
				`unknown-key /targets/cloud/runtme | the keys here are "backend", "composition", "creds_passthrough", "default_composition", "entries", "region", "runtime" and "seams"; "runtime" is required and missing`}},
		{"a key for one of two that are missing", `"targets":{"cloud":{"runtime":"aws","backend":{"buckt":"x"}}}`,
			[]string{"/targets/cloud/backend"}, []string{
				`missing-key /targets/cloud/backend | the key "lock_table" is required here: the table that holds the lock on the state`,
				`unknown-key /targets/cloud/backend/buckt | the keys here are "bucket", "key", "lock_table" and "region"; "bucket" and "lock_table" are required and missing`}},
		{"a key for none of those that are missing", `"targets":{"cloud":{"zone":"x"}}`,
			[]string{"/targets/cloud"}, []string{
				`missing-key /targets/cloud | the key "runtime" is required here: "docker-compose" or "aws"`,
				`unknown-key /targets/cloud/zone | the keys here are "backend", "composition", "creds_passthrough", "default_composition", "entries", "region", "runtime" and "seams"`}},
		{"a port and a path", `"entries":{"web":{"path":"8080","triggers":[{"http":{"port":"8080"}}]}}`,
			[]string{"/entries/web/path:", "/entries/web/triggers/0/http/port:"},
			[]string{`wrong-type /entries/web/triggers/0/http/port | this place takes a whole number from 1 to 65535`}},
		{"a key below an unknown one", `"entries":{"web":{"x":{"htpp":{}},"triggers":[{"htpp":{}}]}}`,
			[]string{"/entries/web/x", "/entries/web/triggers/0/htpp"}, []string{
				`unknown-key /entries/web/triggers/0/htpp | exactly one of "cron", "http" and "queue" can be here`,
				`unknown-key /entries/web/x | ` + entry}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := definition(t)
			r := s.Diagnose(with(t, tc.members+","+typo), Given{View: display.Built(), Plain: notPlain(tc.parts...)})
			var got []string
			kept := false
			for i, f := range advise(r) {
				if l := line(f.Finding); l == keeps {
					kept = !f.Withheld
				} else {
					got = append(got, l)
					checkWithheld(t, s, r.problems[i].Failure, f)
				}
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(tc.want, "\n"))
			}
			if !kept {
				t.Error("the typo beside it has another hint")
			}
		})
	}
}

// TestReportOnItsOwn asks for findings in several orders. What one says does not
// depend on which others were asked for, or on whether hints were.
func TestReportOnItsOwn(t *testing.T) {
	t.Parallel()
	s := definition(t)
	eachBroken(t, func(name string, v any) {
		r := s.Diagnose(v, Given{View: display.Built()})
		if r.checks != 1 {
			t.Fatalf("%s: the schema was asked %d times before any hint", name, r.checks)
		}
		bare := make([]Finding, r.Len())
		for i := range bare {
			bare[i] = r.Finding(i)
		}
		if r.checks != 1 {
			t.Fatalf("%s: a finding without its hint asked the schema", name)
		}
		all := advised(r)
		for i := range all {
			i = len(all) - 1 - i
			if got := r.Advise(i); got != all[i] {
				t.Fatalf("%s: got %+v, and in another order %+v", name, got, all[i])
			}
			if got := s.Diagnose(v, Given{View: display.Built()}).Advise(i); got != all[i] {
				t.Fatalf("%s: got %+v on its own, and after others %+v", name, got, all[i])
			}
			without := all[i]
			without.Hint = ""
			if bare[i] != without || all[i].Hint == "" {
				t.Fatalf("%s: got %+v, and with its hint %+v", name, bare[i], all[i])
			}
		}
	})
}

// TestWorkForManyFailures counts what the schema is asked for a value with very
// many failures of which few are shown.
func TestWorkForManyFailures(t *testing.T) {
	t.Parallel()
	const n, shown = 20000, 100
	uses, retries, junk := make([]any, n), make([]any, n), map[string]any{}
	for i := range n {
		uses[i] = map[string]any{"resource": "db"}
		retries[i] = map[string]any{strings.Repeat("k", 77): 1}
		junk[fmt.Sprint("k", i)] = 1
	}
	list := func(key string, items []any) map[string]any {
		return map[string]any{"entries": map[string]any{"web": map[string]any{key: items}}}
	}
	for _, tc := range []struct {
		name    string
		members map[string]any
	}{
		{"a missing key in each item", list("uses", uses)},
		{"an unknown key in each item", list("triggers", retries)},
		{"unknown keys of one map", map[string]any{"entries": map[string]any{"web": junk}}},
		{"unknown keys of one item", list("triggers", []any{junk})},
	} {
		v := with(t, "").(map[string]any)
		maps.Copy(v, tc.members)
		r := definition(t).Diagnose(v, Given{View: display.Built()})
		if r.Len() != n || r.checks != 1 {
			t.Errorf("%s: %d findings after %d checks, want %d after one", tc.name, r.Len(), r.checks, n)
		}
		for i := range shown {
			r.Advise(i * (n / shown))
		}
		// Of each of up to five values in turn, the part before it and after it.
		if r.checks > 1+10*shown {
			t.Errorf("%s: %d checks for %d hints", tc.name, r.checks-1, shown)
		}
		t.Logf("%s: %d findings after 1 check; %d hints took %d more", tc.name, r.Len(), shown, r.checks-1)
	}
}

// TestPartJudgesAsTheWhole tries edits in the part of a value that bears on them
// and in the whole of it.
func TestPartJudgesAsTheWhole(t *testing.T) {
	t.Parallel()
	tried, verdicts := 0, map[verdict]int{}
	eachBroken(t, func(name string, v any) {
		s := definition(t)
		r := s.Diagnose(v, Given{View: display.Built()})
		for _, x := range s.Check(v) {
			f := r.fault(problem{Failure: x})
			ways := []proposal{write("8080"), write(json.Number("8080")), write(map[string]any{}), {action: addKey, key: "type", value: "kv"}}
			if f.onKey {
				ways = []proposal{{action: removeKey}, {action: renameKey, key: "name"}, {action: renameKey, key: "path"},
					{action: moveKey, key: "http"}, {action: moveKey, key: x.Member}}
			} else if x.Keyword == "oneOf" && len(x.Want) > 1 {
				ways = append(ways, proposal{action: splitItem, keys: x.Want[:2]})
			}
			for _, p := range ways {
				changes := f.changes(p)
				if len(changes) == 0 {
					continue
				}
				tried++
				part, whole := f.try(p), r.judge(copied(v), changes)
				verdicts[whole]++
				if part != whole {
					t.Fatalf("%s with %+v at %s: %d in the part, %d in the whole", name, p, x.Pointer, part, whole)
				}
			}
		}
	})
	if len(verdicts) != 3 {
		t.Errorf("the verdicts are %v, want some of each of the three", verdicts)
	}
	t.Logf("%d edits tried in the part and in the whole; verdicts %v", tried, verdicts)
}
