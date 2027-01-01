package fate

import (
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/edit"
)

// madeUp are trees with the places that two offers write in, the first of each a list that a
// "+" before it is added to.
var madeUp = []struct {
	tree   string
	places []string
}{
	{"{entries: {api: {uses: [a, b, a, {resource: c}], triggers: [{http: {port: 1}, queue: {from: a}}, {http: {port: 1}}, {queue: {from: b}}]}}}", []string{
		"+/entries/api/uses", "/entries/api/uses", "/entries/api/uses/0", "/entries/api/uses/1", "/entries/api/uses/2", "/entries/api/uses/3", "/entries/api/triggers", "/entries/api/triggers/0",
		"/entries/api/triggers/0/http", "/entries/api/triggers/0/http/port", "/entries/api/triggers/0/queue", "/entries/api/triggers/1", "/entries/api/triggers/1/http/port", "/entries/api/triggers/2", "/entries/api/triggers/2/queue/from"}},
	{"{entries: {api: {triggers: [{http: {}}]}}}", []string{"/entries/api/uses", "/entries/api/triggers/0", "/entries/api/triggers/0/http/port"}},
	{"{entries: {api: {uses: }}}", []string{"+/entries/api/uses", "/entries/api/uses"}},
	{"{entries: {api: {uses: []}}}", []string{"+/entries/api/uses", "/entries/api/uses"}},
	{"{entries: {api: {uses: [a, b]}}}", []string{"+/entries/api/uses", "/entries/api/uses", "/entries/api/uses/0", "/entries/api/uses/1"}},
	{"{targets: {dev: {composition: {q: {mode: by-id, kind: x}, r: by-id}}}, resources: {q: {type: queue, settings: {url: X}}, r: {settings: }}, secrets: {key: {name: N, path: P}, two: {path: P}}}", []string{
		"/targets/dev/composition/q", "/targets/dev/composition/q/mode", "/targets/dev/composition/q/kind", "/targets/dev/composition/q/variant", "/targets/dev/composition/r", "/targets/dev/composition",
		"/resources/q/settings", "/resources/q/settings/url", "/resources/q/settings/host", "/resources/r/settings", "/resources/r/settings/url", "/secrets/key/name", "/secrets/key/path", "/secrets/key/id", "/secrets/key", "/secrets/two/name", "/secrets/two/path"}},
}

// madeUpTurn is an offer with one or two edits at places that are not inside each other. It
// can be followed alone, or it has no edits.
func madeUpTurn(r *rand.Rand, f *file, places []string, finding int) turn {
	word := func() string { return []string{"a", "b", "c", "new"}[r.Intn(4)] }
	out := turn{ref: ref{finding, 0}}
	for range 1 + r.Intn(2) {
		p, adds := strings.CutPrefix(places[r.Intn(len(places))], "+")
		if slices.ContainsFunc(out.edits, func(e edit.Edit) bool { return inside(e.Pointer, p) || inside(p, e.Pointer) }) {
			continue
		}
		_, there := f.placeAt(p)
		e := edit.Edit{Action: edit.Set, Pointer: p, Value: word()}
		switch {
		case adds:
			e.Action = edit.Add
		case there && r.Intn(2) == 0:
			e = remove(p)
		case strings.HasSuffix(p, "/uses"):
			e.Value = edit.Freeze([]any{word(), word()})
		case strings.HasSuffix(p, "/settings"):
			e.Value = edit.Freeze(map[string]any{"url": word()})
		}
		out.edits = append(out.edits, e)
	}
	if _, stuck := byHand(f.tree, []followed{{finding, out.edits}}); stuck >= 0 {
		out.edits = nil
	}
	out.takes = takesAway(&revision{edits: out.edits})
	return out
}

// goTogether says whether the small copies let two offers be followed in any order. Each part
// that both write in is tried alone, as the meeting does.
func goTogether(f *file, a, b turn) bool {
	places := map[string]bool{}
	for _, e := range slices.Concat(a.edits, b.edits) {
		places[e.Pointer] = true
	}
	parts := map[string]*[2]turn{}
	for i, one := range []turn{a, b} {
		for _, e := range one.edits {
			part := e.Pointer
			above(e.Pointer, func(p string) bool {
				if places[p] {
					part = p
				}
				return false
			})
			if parts[part] == nil {
				parts[part] = &[2]turn{{ref: a.ref, takes: a.takes}, {ref: b.ref, takes: b.takes}}
			}
			e.Value = f.thawed(e.Value)
			parts[part][i].edits = append(parts[part][i].edits, e)
		}
	}
	for part, both := range parts {
		if len(both[0].edits) == 0 || len(both[1].edits) == 0 {
			continue
		}
		t := trial{f: f, part: part}
		t.look(both[:])
		if !t.commute(&both[0], &both[1]) {
			return false
		}
	}
	return true
}

// TestSmallCopyOfTheFile makes up pairs of offers. The small copy in which the meeting tries
// two of them agrees with following them by hand in the whole file, or it says no.
func TestSmallCopyOfTheFile(t *testing.T) {
	const pairs, seed = 60_000 / oneIn, 31
	r := rand.New(rand.NewSource(seed))
	var w wrongs
	tried, yes, careful := 0, 0, 0
	for range pairs {
		one := madeUp[r.Intn(len(madeUp))]
		f := fileOf(t, one.tree)
		a, b := madeUpTurn(r, f, one.places, 0), madeUpTurn(r, f, one.places, 1)
		if len(a.edits) == 0 || len(b.edits) == 0 {
			continue
		}
		tried++
		x, y := followed{0, a.edits}, followed{1, b.edits}
		ab, first := byHand(f.tree, []followed{x, y})
		ba, second := byHand(f.tree, []followed{y, x})
		hand := first < 0 && second < 0 && differ(ab, ba) == ""
		switch copied := goTogether(f, a, b); {
		case copied && hand:
			yes++
		case hand:
			careful++
		case copied:
			var told []string
			for _, e := range slices.Concat(a.edits, b.edits) {
				told = append(told, fmt.Sprint(e.Action, " ", shapeOf(e.Pointer)))
			}
			slices.Sort(told)
			w.add(fmt.Sprintf("%s\n%+v\n%+v", one.tree, a.edits, b.edits), "the copy says yes and the file no: %s", strings.Join(told, ", "))
		}
	}
	t.Logf("%d pairs, %d go together in both, %d only by hand", tried, yes, careful)
	if tried < pairs/2 || yes < pairs/6 {
		t.Error("too few to show anything")
	}
	w.report(t)
}
