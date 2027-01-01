package structure

import (
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/display"
)

// This file does what hints tell an author to do. It makes the edits by itself,
// and not with the code that tried them.

// copied returns a copy of a value that shares nothing with it.
func copied(v any) any {
	switch v := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, x := range v {
			out[k] = copied(x)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, x := range v {
			out[i] = copied(x)
		}
		return out
	}
	return v
}

// cutLast splits a pointer into that of the holder and the last token.
func cutLast(p string) (string, string) {
	i := strings.LastIndexByte(p, '/')
	return p[:i], tokensOf(p[i:])[0]
}

func at(v any, p string) any { return valueAt(v, tokensOf(p)) }

func replace(v any, p string, x any) any {
	if p == "" {
		return x
	}
	holder, last := cutLast(p)
	switch h := at(v, holder).(type) {
	case map[string]any:
		h[last] = x
	case []any:
		i, _ := strconv.Atoi(last)
		h[i] = x
	}
	return v
}

// advise returns every finding of a report with its hint, as it was made.
func advise(r *Report) []finding {
	var out []finding
	for i := range r.Len() {
		out = append(out, r.advise(i))
	}
	return out
}

// advised returns every finding of a report as its caller gets it.
func advised(r *Report) []Finding {
	var out []Finding
	for i := range r.Len() {
		out = append(out, r.Advise(i))
	}
	return out
}

// follow makes one proposal of a finding in a copy of v. It returns the copy and
// the pointers of what was written.
func follow(v any, f finding, p proposal) (any, []string) {
	v = copied(v)
	var wrote []string
	take := func(key string) any {
		holder, last := cutLast(key)
		object := at(v, holder).(map[string]any)
		held := object[last]
		delete(object, last)
		return held
	}
	give := func(list string, item any) {
		items := at(v, list).([]any)
		wrote = append(wrote, list+"/"+strconv.Itoa(len(items)))
		v = replace(v, list, append(items, item))
	}
	switch p.action {
	case setValue:
		v, wrote = replace(v, f.Exact, copied(p.value)), append(wrote, f.Exact)
	case addKey:
		at(v, f.Exact).(map[string]any)[p.key] = p.value
		wrote = append(wrote, f.Exact+pointer([]string{p.key}))
	case renameKey:
		holder, _ := cutLast(f.Exact)
		at(v, holder).(map[string]any)[p.key] = take(f.Exact)
		wrote = append(wrote, holder+pointer([]string{p.key}))
	case removeKey:
		take(f.Exact)
	case moveKey:
		item, _ := cutLast(f.Exact)
		list, _ := cutLast(item)
		give(list, map[string]any{p.key: take(f.Exact)})
	case splitItem:
		list, _ := cutLast(f.Exact)
		for _, k := range p.keys[1:] {
			give(list, map[string]any{k: take(f.Exact + pointer([]string{k}))})
		}
		wrote = append(wrote, f.Exact)
	}
	return v, wrote
}

const oneNew = `(?:"(?:[^"\\]|\\.)*"|-?[0-9.]+|true|false|\[.*\]|\{\})`

var (
	listsNew = regexp.MustCompile(`(?:^write|^add "[^"]+":) (` + oneNew + `(?:, ` + oneNew + `)*(?: or ` + oneNew + `)?)(?:: .* needs? another change with (?:it|them))?$`)
	anyNew   = regexp.MustCompile(oneNew)
	edits    = regexp.MustCompile(`^(?:did you mean|remove it|put it in quotes|write it as (?:a list: |the one item)|write \{\}|write \S+ without|give )`)
)

// oneForm finds what is written so in some forms of a text only: the list items of
// one YAML style, its indentation, or an escape that JSON does not have.
var oneForm = regexp.MustCompile(`"-" before|indent|below it|on its own line|\\[^"\\bfnrtu]`)

// worded counts the edits that a hint reads as telling the author to make, from
// its words alone.
func worded(hint string) int {
	if m := listsNew.FindStringSubmatch(hint); m != nil {
		return len(anyNew.FindAllString(m[1], -1))
	}
	if edits.MatchString(hint) {
		return strings.Count(hint, ", or ") + 1
	}
	return 0
}

// checkProposals follows each alternative of each hint of v, each on its own,
// and asks the schema of the result. It returns how many there are.
func checkProposals(t *testing.T, v any) int {
	t.Helper()
	s, n := definition(t), 0
	before := s.Check(v)
	original := copied(v)
	same := func(a, b Failure) bool {
		return a.Pointer == b.Pointer && a.Keyword == b.Keyword && a.Member == b.Member
	}
	// What an author reads of a problem that no edit was to mend.
	reads := func(f Finding) string { return f.Code + " " + f.Exact + " " + f.Message }
	first, known := s.Diagnose(v, Given{View: display.Built()}), map[string]bool{}
	for i := range first.Len() {
		known[reads(first.Finding(i))] = true
	}
	for _, f := range advise(first) {
		if m := oneForm.FindString(f.Hint); m != "" {
			t.Errorf("%s: %q is the spelling of one form only: %q", f.Exact, m, f.Hint)
		}
		if got := worded(f.Hint); got != len(f.proposes) {
			t.Errorf("%s: the hint %q tells of %d edits, and %d were tried", f.Exact, f.Hint, got, len(f.proposes))
		}
		if f.Withheld || f.limit != (constraint{}) {
			t.Errorf("%s: advice was withheld, and every part is plain: %q", f.Exact, f.Hint)
		}
		for _, p := range f.proposes {
			n++
			changed, wrote := follow(v, f, p)
			if p.action == removeKey {
				holder, _ := cutLast(f.Exact)
				empty := len(at(changed, holder).(map[string]any)) == 0
				if strings.Contains(f.Hint, "leave an empty map, {}") != empty {
					t.Errorf("%s: %q, and that the map is left empty is %t", f.Exact, f.Hint, empty)
				}
			}
			after := s.Check(changed)
			for _, x := range after {
				there := slices.ContainsFunc(before, func(b Failure) bool { return same(b, x) })
				inside := slices.ContainsFunc(wrote, func(w string) bool { return x.Pointer == w || strings.HasPrefix(x.Pointer, w+"/") })
				if inside || !there {
					t.Errorf("%s: after %q (%+v) the schema still refuses %+v", f.Exact, f.Hint, p, x)
				}
			}
			if len(after) >= len(before) {
				t.Errorf("%s: after %q (%+v) there are %d failures, and before it %d", f.Exact, f.Hint, p, len(after), len(before))
			}
			left := s.Diagnose(changed, Given{View: display.Built()})
			for i := range left.Len() {
				x := left.Finding(i)
				if x.Exact == f.Exact && x.Code == f.Code && x.Message == f.Message {
					t.Errorf("%s: after %q (%+v) the finding is still there", f.Exact, f.Hint, p)
				}
				if !known[reads(x)] {
					t.Errorf("%s: after %q (%+v) there is another finding: %s", f.Exact, f.Hint, p, reads(x))
				}
			}
		}
	}
	if !slices.EqualFunc(before, s.Check(v), same) || !reflect.DeepEqual(v, original) {
		t.Error("a proposal changed the value it was made for")
	}
	return n
}
