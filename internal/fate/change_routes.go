package fate

import (
	"slices"
	"strings"

	"github.com/paulxiep/caravan/internal/edit"
)

// How a thing reaches an entry is read here from what the offers write into the entries: an
// item of "uses" that names it is one route, and each trigger that reads from it another. An
// offer can bring a thing to an entry, and can take away a route that is there, and which row
// made it says nothing of either.

// leaving is a route that an offer takes away: the item with a number in one of the lists of an
// entry.
type leaving struct {
	use
	key   string // of the list
	index int
	by    ref
}

// lists are the keys of an entry whose items name what it gets.
var lists = []string{"uses", "triggers"}

// broughtBy returns what an item of one of those lists brings to its entry, or "".
func (f *file) broughtBy(list string, item any) string {
	if list == "uses" {
		return usedID(item)
	}
	if from := textOf(mapOf(mapOf(item)["queue"])["from"]); !f.isNoQueue(from) {
		return from
	}
	return ""
}

// route returns what an item of an entry brings to it now, or "". Of a trigger with several
// keys only what was read of it counts.
func (f *file) route(entry, list string, index int) string {
	items := listOf(f.entry(entry)[list])
	if index >= len(items) || list == "triggers" && !slices.Contains(f.triggersOf(entry)[index].read, "queue") {
		return ""
	}
	return f.broughtBy(list, items[index])
}

// readRoutes takes from an offer what comes to an entry and what goes from it.
func (w *proposals) readRoutes(r ref, o *revision) {
	var gone removals
	for _, e := range o.edits {
		rest, inEntries := strings.CutPrefix(e.Pointer, "/entries/")
		if !inEntries || e.Choose && strings.Count(rest, "/") < 2 {
			continue
		}
		tokens := strings.Split(rest, "/")
		entry, value := unescape.Replace(tokens[0]), e.Value
		if e.Action == edit.Remove || e.Choose { // what the author writes is not known
			value = nil
		}
		switch {
		case len(tokens) == 1:
			object := mapOf(w.f.thawed(value))
			for _, list := range lists {
				w.relisted(r, entry, list, listOf(object[list]))
			}
		case !slices.Contains(lists, tokens[1]):
		case len(tokens) == 2 && e.Action == edit.Add:
			w.link(entry, w.f.broughtBy(tokens[1], w.f.thawed(value)), r)
		case len(tokens) == 2:
			w.relisted(r, entry, tokens[1], listOf(w.f.thawed(value)))
		default:
			index, isIndex := indexOf(tokens[2])
			if !isIndex {
				continue
			}
			index = gone.before(entry, tokens[1], index)
			if len(tokens) == 3 && e.Action == edit.Remove {
				gone.add(entry, tokens[1], index)
			}
			was := w.f.route(entry, tokens[1], index)
			is, says := w.f.itemAfter(tokens[1], tokens[3:], w.f.thawed(value))
			if !says || is == was {
				continue
			}
			w.takes(r, entry, tokens[1], index, was)
			w.link(entry, is, r)
		}
	}
}

// itemAfter returns what an item brings once a value is written at a place in it, and whether
// that place says it.
func (f *file) itemAfter(list string, within []string, value any) (id string, says bool) {
	place := []string{"queue", "from"}
	if list == "uses" {
		place = []string{"resource"}
	}
	if len(within) > len(place) || !slices.Equal(within, place[:len(within)]) {
		return "", false
	}
	if len(within) == 0 {
		return f.broughtBy(list, value), true
	}
	for _, key := range slices.Backward(place[len(within):]) {
		value = mapOf(value)[key]
	}
	if id = textOf(value); list == "triggers" && f.isNoQueue(id) {
		id = ""
	}
	return id, true
}

// relisted reads an offer that leaves an entry with other items in one of its lists.
func (w *proposals) relisted(r ref, entry, list string, items []any) {
	now := listOf(w.f.entry(entry)[list])
	if !w.f.work.take(len(now) + len(items)) {
		return
	}
	stays := map[string]bool{}
	for _, item := range items {
		id := w.f.broughtBy(list, item)
		stays[id] = true
		w.link(entry, id, r)
	}
	for i := range now {
		if id := w.f.route(entry, list, i); !stays[id] {
			w.takes(r, entry, list, i, id)
		}
	}
}

func (w *proposals) takes(r ref, entry, list string, index int, id string) {
	if id != "" {
		w.taken = append(w.taken, leaving{use{entry, id}, list, index, r})
	}
}

// link notes that an offer brings a thing to an entry. Where "uses" names it already nothing
// new comes, and that counts only if another offer takes that away.
func (w *proposals) link(entry, id string, r ref) {
	if id == "" {
		return
	}
	if w.f.isUsed(entry, id) {
		w.kept[use{entry, id}] = append(w.kept[use{entry, id}], r)
		return
	}
	if w.links[entry] == nil {
		w.links[entry] = map[string][]ref{}
	}
	if w.links[entry][id] == nil {
		w.linked[id] = append(w.linked[id], entry)
	}
	w.links[entry][id] = append(w.links[entry][id], r)
}

// removals are the items that one offer has taken out of the lists so far, by their numbers in
// the file as it is.
type removals map[[2]string][]int // from the last to the first

// before returns the number that an item had before the others were taken out. Offers take
// them out from the last to the first, and then it is the same one.
func (g removals) before(entry, list string, index int) int {
	for _, out := range slices.Backward(g[[2]string{entry, list}]) {
		if out > index {
			break
		}
		index++
	}
	return index
}

func (g *removals) add(entry, list string, index int) {
	if *g == nil {
		*g = removals{}
	}
	of := [2]string{entry, list}
	out, at := (*g)[of], len((*g)[of])
	for at > 0 && out[at-1] < index {
		at--
	}
	(*g)[of] = slices.Insert(out, at, index)
}

// routesNow returns for each thing of which an offer takes a route to an entry away all routes
// that are there now, each with the offers that take it. A thing that keeps a route whatever
// is offered is not among them.
func (w *proposals) routesNow() map[use][][]ref {
	type item struct {
		entry, list string
		index       int
	}
	by, entries, uses := map[item][]ref{}, map[string]bool{}, map[use]bool{}
	if !w.f.work.take(len(w.taken)) {
		return nil
	}
	for _, t := range w.taken {
		at := item{t.entry, t.key, t.index}
		by[at], entries[t.entry], uses[t.use] = append(by[at], t.by), true, true
	}
	out, stays := map[use][][]ref{}, map[use]bool{}
	for _, entry := range sortedKeys(entries) {
		for _, list := range lists {
			items := listOf(w.f.entry(entry)[list])
			if !w.f.work.take(1 + len(items)) {
				return nil
			}
			for i := range items {
				if u := (use{entry, w.f.route(entry, list, i)}); uses[u] {
					takers := by[item{entry, list, i}]
					out[u], stays[u] = append(out[u], takers), stays[u] || takers == nil
				}
			}
		}
	}
	for u := range stays {
		if stays[u] {
			delete(out, u)
		}
	}
	return out
}
