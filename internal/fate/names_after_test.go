package fate

import (
	"math/rand"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/edit"
	"github.com/paulxiep/caravan/internal/naming"
)

// The names that an offer leaves are worked out from what the offer changes. Here they are
// worked out afresh from the whole file with the offer followed, and the two must agree,
// whatever kind of edit the offer makes.

// gets is one name of one entry with where it is from.
type gets struct {
	entry, setting string
	from           source
}

// usedBy returns what each entry of a tree uses, by "uses" or by a queue trigger that was
// read.
func usedBy(f *file) map[string]map[string]bool {
	out := map[string]map[string]bool{}
	for entry, e := range f.section("entries") {
		out[entry] = map[string]bool{}
		for _, item := range listOf(mapOf(e)["uses"]) {
			out[entry][usedID(item)] = true
		}
		for i, item := range listOf(mapOf(e)["triggers"]) {
			from := textOf(mapOf(mapOf(item)["queue"])["from"])
			if slices.Contains(f.triggersOf(entry)[i].read, "queue") && !f.isNoQueue(from) {
				out[entry][from] = true
			}
		}
	}
	return out
}

// afresh returns the names that a thing of a tree gives.
func afresh(tree any, id string) []name {
	root := mapOf(tree)
	resources := mapOf(root["resources"])
	if _, there := resources[id]; !there {
		secret, there := mapOf(root["secrets"])[id]
		if !there {
			return nil
		}
		stated, isStated := mapOf(secret)["name"]
		if isStated && textOf(stated) == "" {
			return []name{{source: source{"secrets", id, ""}}}
		}
		return []name{{setting: naming.Secret(id, textOf(stated)), source: source{"secrets", id, ""}}}
	}
	r := mapOf(resources[id])
	kind := textOf(r["type"])
	if kind == "stream" || kind == "llm" {
		return nil
	}
	if settings := r["settings"]; !naming.Known(kind) || settings != nil && mapOf(settings) == nil {
		return []name{{source: source{"resources", id, ""}}}
	}
	alike, isLocal := 0, len(mapOf(root["targets"])) == 0 && textOf(r["composition"]) != managed
	for _, other := range resources {
		if textOf(mapOf(other)["type"]) == kind {
			alike++
		}
	}
	for _, t := range mapOf(root["targets"]) {
		on := (&file{tree: tree}).compositionOn(mapOf(t), id)
		isLocal = isLocal || on == local
	}
	stated := map[string]string{}
	for detail, setting := range mapOf(r["settings"]) {
		stated[detail] = textOf(setting)
	}
	var out []name
	for _, n := range (naming.Resource{ID: id, Type: kind, Sole: alike == 1, Stated: stated}).Names() {
		if isLocal || len(n.Engines) == 0 {
			out = append(out, name{setting: n.Setting, source: source{"resources", id, n.Detail}})
		}
	}
	if selector := naming.Selector(kind); selector != "" {
		out = append(out, name{setting: selector, source: source{"selector", "", kind}})
	}
	return out
}

// foretold returns the names that a thing gives once an offer is followed, as the meeting
// has it.
func (w *proposals) foretold(r ref, id string) []name {
	t := w.f.thingOf(id)
	out := slices.Clone(w.f.givenBy(t))
	for _, n := range w.names[t] {
		if slices.ContainsFunc(n.needs, func(need ref) bool {
			if need.finding >= 0 {
				return need != r
			}
			one := w.ways[-need.finding-1]
			for target, offers := range w.defaults {
				if one.offers == nil && slices.Contains(offers, r) && overriding(w.f.target(target), id) == "" {
					return false
				}
			}
			return !slices.Contains(one.offers, oneOf{r, none})
		}) {
			continue
		}
		if i := slices.IndexFunc(out, func(g name) bool { return g.source == n.source }); i >= 0 {
			out[i] = n.name
		} else {
			out = append(out, n.name)
		}
	}
	return out
}

// offerWords are what a row calls one of its offers.
func offerWords(f *file, h hit, number int) string {
	return h.row.advise(f, h).offers[number].words.String()
}

// comparedNames compares the names for each offer of a file, before any is withheld.
func comparedNames(t *testing.T, w *wrongs, text string, order []string) (offers, changing int) {
	t.Helper()
	text = textInOrder(t, read(t, text).Tree, order) // of a trigger the key written first counts
	f := fileOf(t, text)
	var hits []hit
	var changes []change
	for _, one := range f.findings() {
		hits, changes = append(hits, one.hit), append(changes, f.changeOf(one.hit))
	}
	o := f.proposalsOf(changes)
	before := usedBy(f)
	for i := range changes {
		for k, one := range changes[i].offers {
			var edits []edit.Edit
			open, goes := false, map[string]bool{}
			for _, e := range one.edits {
				if e.Choose { // a name or a source that the author writes is not foretold
					open = open || matches("/secrets/*/name", e.Pointer) || matches("/entries/*/triggers/*/queue/from", e.Pointer) || e.Pointer == "/entries" || e.Pointer == "/targets"
					e = e.With("chosen")
				}
				if tokens := strings.Split(e.Pointer, "/"); e.Action == edit.Remove && tokens[1] == "entries" {
					goes[unescape.Replace(tokens[2])] = true
				}
				edits = append(edits, e)
			}
			tree, fault := edit.Apply(f.tree, joined(edits)...)
			if open || fault != nil {
				continue
			}
			offers++
			want, got, was := map[gets]bool{}, map[gets]bool{}, map[gets]bool{}
			for entry, ids := range usedBy(fileOf(t, textInOrder(t, tree, order))) {
				mine := map[string]bool{}
				for id := range before[entry] {
					mine[id] = !goes[entry] || ids[id] // what takes a source away is left to the next check
				}
				for id, refs := range o.links[entry] {
					mine[id] = mine[id] || slices.Contains(refs, ref{i, k})
				}
				for id := range ids {
					for _, n := range afresh(tree, id) {
						want[gets{entry, n.setting, n.source}] = true
					}
				}
				for id := range before[entry] {
					for _, n := range afresh(f.tree, id) {
						was[gets{entry, n.setting, n.source}] = true
					}
				}
				for id, is := range mine {
					if !is {
						continue
					}
					names := o.foretold(ref{i, k}, id)
					for _, n := range names {
						got[gets{entry, n.setting, n.source}] = true
					}
				}
			}
			for g := range want {
				if !got[g] {
					w.add(text, "%s, %s: not foretold: %+v", hits[i].row.id, offerWords(f, hits[i], k), g.from)
				}
			}
			for g := range got {
				if !want[g] {
					w.add(text, "%s, %s: foretold and not so: %+v", hits[i].row.id, offerWords(f, hits[i], k), g.from)
				}
			}
			for g := range want {
				if !was[g] {
					changing++
					break
				}
			}
		}
	}
	return offers, changing
}

// TestNamesAfterAnOffer compares them for the offers of the cases, the fixtures and many
// files that the old parser accepts.
func TestNamesAfterAnOffer(t *testing.T) {
	t.Parallel() // after the tests that measure
	const files, seed = filesAfterAnOffer, 9
	var w wrongs
	offers, changing := 0, 0
	try := func(text string, order []string) {
		n, some := comparedNames(t, &w, text, order)
		offers, changing = offers+n, changing+some
	}
	for _, file := range oldFiles(t) {
		try(file.text, nil)
	}
	for _, crowded := range []bool{false, true} {
		m := maker{rand.New(rand.NewSource(seed))}
		for range files {
			try(m.accepted(t, crowded))
		}
	}
	for _, text := range []string{
		"{entries: {api: {uses: [f, key]}}, resources: {f: {type: bucket}}, secrets: {key: {name: AWS_ACCESS_KEY_ID}}, targets: {dev: {runtime: docker-compose, default_composition: by-id}, prod: {runtime: docker-compose, default_composition: by-id, composition: {f: cloud-managed}}}}",
		"{entries: {api: {uses: [f]}}, resources: {f: {type: bucket, composition: by-id}}, targets: {dev: {runtime: docker-compose}}}",
		"{entries: {api: {uses: [f]}}, resources: {f: {type: bucket, composition: oss-local}}, targets: {dev: {runtime: docker-compose, composition: {f: {mode: by-id, size: 1}}}}}",
	} {
		if n, some := comparedNames(t, &w, text, nil); n == 0 || some == 0 {
			t.Errorf("%s: %d offers, %d of them change a name", text, n, some)
		}
	}
	t.Logf("%d offers compared, %d of them give an entry a name that it did not have", offers, changing)
	if offers < 40*files/3 || changing < files {
		t.Error("too few to show anything")
	}
	w.report(t)
}
