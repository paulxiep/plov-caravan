package fate

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/naming"
)

// How many rounds a finding takes is worked out here from the rule: the changes are put in the
// order of what depends on what, by a reason and by the loss of one, and each part of that order
// is worked out when all that it depends on is final. Only a part in which a change takes away the
// reason for one that it depends on goes to and fro, and there the rounds are counted.

// decReceipt is what a cell gets from a source, now or after some changes, with the changes by
// their numbers. A file can have any number of them.
type decReceipt struct {
	at                  nameIn
	source              origin
	here                bool
	brings, names, ends []int
	asks                []int // those that would have to give what has the name now another one
}

// decFile is a file as the changes and receipts that it has.
type decFile struct {
	changes  []string // the pointers of their findings
	receipts []decReceipt
	has      [][]int // by the change, the receipts that it brings or names
	parts    []decPart
}

// decPart is a part of the order: changes that depend on each other, or a single one.
type decPart struct {
	changes  []int
	receipts []int // those that ask for one of them
	mixed    bool  // one of them takes away the reason for another
}

// decOf takes over what was worked out by hand of a small file.
func decOf(h *handFile) *decFile {
	list := func(s handSet) (out []int) {
		for i := range h.changes {
			if s.has(i) {
				out = append(out, i)
			}
		}
		return out
	}
	f := &decFile{changes: h.said(handSet(1)<<len(h.changes) - 1)}
	for _, d := range h.all {
		f.receipts = append(f.receipts, decReceipt{d.nameIn, d.source, d.here, list(d.brings), list(d.names), list(d.ends), list(h.asksOf(d))})
	}
	f.order()
	return f
}

// decOfTree reads the changes of a file of any size: secrets that take the name of their path, and
// wagons that bring what they use. The names of its resources stay.
func decOfTree(t testing.TB, tree any) *decFile {
	t.Helper()
	f := &decFile{}
	root := mapOf(tree)
	entries, secrets, resources := mapOf(root["entries"]), mapOf(root["secrets"]), mapOf(root["resources"])
	renames := map[string]int{}
	for _, id := range sortedKeys(secrets) {
		s := mapOf(secrets[id])
		if path := textOf(s["path"]); path != "" && path != naming.Secret(id, textOf(s["name"])) {
			renames[id] = len(f.changes)
			f.changes = append(f.changes, "/secrets/"+id+"/path")
		}
	}
	byPath := map[string]string{}
	for _, entry := range sortedKeys(entries) {
		if path := textOf(mapOf(entries[entry])["path"]); path != "" && byPath[path] == "" {
			byPath[path] = entry
		}
	}
	uses, listed := map[string]map[string]bool{}, map[string]map[string]bool{} // with the triggers, and without
	for entry, e := range entries {
		uses[entry], listed[entry] = map[string]bool{}, map[string]bool{}
		for _, item := range usesListed(e) {
			uses[entry][textOf(item)], listed[entry][textOf(item)] = true, true
		}
		for _, item := range listOf(mapOf(e)["triggers"]) {
			if from := textOf(mapOf(mapOf(item)["queue"])["from"]); textOf(mapOf(resources[from])["type"]) == "queue" {
				uses[entry][from] = true
			}
		}
	}
	brings := map[string]map[string][]int{}
	wagons := mapOf(root["seams"])
	for _, wagon := range sortedKeys(wagons) {
		w := mapOf(wagons[wagon])
		to := textOf(w["provider"])
		if to == "" {
			to = byPath[textOf(w["path"])]
		}
		number, brought := len(f.changes), false
		for _, item := range usesListed(w) {
			id := textOf(item)
			if listed[to][id] || slices.Contains(brings[to][id], number) {
				continue
			}
			if brings[to] == nil {
				brings[to] = map[string][]int{}
			}
			brings[to][id], brought = append(brings[to][id], number), true
		}
		if brought {
			f.changes = append(f.changes, "/seams/"+wagon+"/uses")
		}
	}
	namesOfResources := map[string]map[string][]origin{}
	at := map[nameIn][]int{}
	give := func(r decReceipt) {
		at[r.at] = append(at[r.at], len(f.receipts))
		f.receipts = append(f.receipts, r)
	}
	for _, entry := range sortedKeys(entries) {
		ids := maps.Clone(uses[entry])
		for id := range brings[entry] {
			ids[id] = true
		}
		for _, id := range sortedKeys(ids) {
			here, by := uses[entry][id], brings[entry][id]
			if s, there := secrets[id]; there {
				var one []int
				if n, asked := renames[id]; asked {
					one = []int{n}
					give(decReceipt{at: nameIn{entry, textOf(mapOf(s)["path"])}, source: secretOrigin(id), here: here, brings: by, names: one})
				}
				give(decReceipt{at: nameIn{entry, naming.Secret(id, textOf(mapOf(s)["name"]))}, source: secretOrigin(id), here: here, brings: by, ends: one})
				continue
			}
			if namesOfResources[id] == nil {
				alone := maps.Clone(root)
				alone["entries"] = map[string]any{"any": map[string]any{"uses": []any{id}}}
				namesOfResources[id] = originsOf(t, alone)["any"]
			}
			for _, setting := range sortedKeys(namesOfResources[id]) {
				for _, o := range namesOfResources[id][setting] {
					give(decReceipt{at: nameIn{entry, setting}, source: o, here: here, brings: by})
				}
			}
		}
	}
	for _, all := range at {
		var holds []int
		kept := map[origin]bool{} // what has the name now and keeps it
		for _, i := range all {
			if r := f.receipts[i]; r.here && len(r.names) == 0 {
				if holds = append(holds, i); len(r.ends) == 0 {
					kept[r.source] = true
				}
			}
		}
		for _, i := range all {
			r := &f.receipts[i]
			if r.here && len(r.names) == 0 || len(kept) > 1 || len(kept) == 1 && !kept[r.source] {
				continue
			}
			for _, k := range holds {
				if f.receipts[k].source != r.source {
					r.asks = append(r.asks, f.receipts[k].ends...)
				}
			}
			slices.Sort(r.asks)
			r.asks = slices.Compact(r.asks)
		}
	}
	f.order()
	return f
}

// order finds the parts, each behind all that it depends on. A receipt stands in the order between
// the changes that it depends on and those that it asks for.
func (f *decFile) order() {
	f.has = make([][]int, len(f.changes))
	next := make([][]int, len(f.changes)+len(f.receipts))
	for i, r := range f.receipts {
		node := len(f.changes) + i
		for _, c := range append(slices.Clone(r.brings), r.names...) {
			f.has[c] = append(f.has[c], i)
			next[c] = append(next[c], node)
		}
		for _, c := range r.ends {
			next[c] = append(next[c], node)
		}
		next[node] = r.asks
	}
	part := decStrongParts(next)
	f.parts = make([]decPart, slices.Max(append(slices.Clone(part), -1))+1)
	for c := range f.changes {
		f.parts[part[c]].changes = append(f.parts[part[c]].changes, c)
	}
	for i, r := range f.receipts {
		of := part[len(f.changes)+i]
		if slices.ContainsFunc(r.ends, func(c int) bool { return part[c] == of }) {
			f.parts[of].mixed = true
		}
		var into []int
		for _, c := range r.asks {
			if !slices.Contains(into, part[c]) {
				into = append(into, part[c])
				f.parts[part[c]].receipts = append(f.parts[part[c]].receipts, i)
			}
		}
	}
	f.parts = slices.DeleteFunc(f.parts, func(p decPart) bool { return len(p.changes) == 0 })
}

// decStrongParts numbers the strongly connected parts of a graph so that each arrow goes to the same
// number or to a higher one.
func decStrongParts(next [][]int) []int {
	n := len(next)
	back := make([][]int, n)
	for a, all := range next {
		for _, b := range all {
			back[b] = append(back[b], a)
		}
	}
	// The nodes by when they are left, first against the arrows' end and then from it.
	left, seen := make([]int, 0, n), make([]bool, n)
	type place struct{ node, at int }
	for start := range n {
		if seen[start] {
			continue
		}
		seen[start] = true
		for way := []place{{start, 0}}; len(way) > 0; {
			top := &way[len(way)-1]
			if top.at == len(next[top.node]) {
				left, way = append(left, top.node), way[:len(way)-1]
				continue
			}
			to := next[top.node][top.at]
			if top.at++; !seen[to] {
				seen[to] = true
				way = append(way, place{to, 0})
			}
		}
	}
	part, count := make([]int, n), 0
	for i := range part {
		part[i] = -1
	}
	for _, start := range slices.Backward(left) {
		if part[start] >= 0 {
			continue
		}
		part[start] = count
		for open := []int{start}; len(open) > 0; {
			one := open[len(open)-1]
			open = open[:len(open)-1]
			for _, to := range back[one] {
				if part[to] < 0 {
					part[to] = count
					open = append(open, to)
				}
			}
		}
		count++
	}
	return part
}

// decBounds is what is certain of one finding and what is possible, with the rounds that it took.
type decBounds struct {
	low, high []bool
	rounds    int // the most in one part, 0 where it reaches none that goes to and fro
	cut       bool
	largest   int // the changes of the largest part in which it goes to and fro
}

// spread is what follows in one part. The changes outside it are final in is, and not has those that
// may have ended a receipt.
func (f *decFile) spread(p decPart, root int, is, not []bool) []int {
	inside := map[int]bool{}
	for _, i := range p.receipts {
		inside[i] = true
	}
	member := map[int]bool{}
	for _, c := range p.changes {
		member[c] = true
	}
	got := map[int]bool{}
	var open []int
	add := func(c int) {
		if member[c] && !got[c] {
			got[c] = true
			open = append(open, c)
		}
	}
	has := func(c int) bool { return got[c] || !member[c] && is[c] }
	look := func(i int) {
		r := f.receipts[i]
		if !r.here && !slices.ContainsFunc(r.brings, has) || !decAll(r.names, has) || slices.ContainsFunc(r.ends, func(c int) bool { return not[c] }) {
			return
		}
		for _, c := range r.asks {
			add(c)
		}
	}
	add(root)
	for _, i := range p.receipts {
		look(i)
	}
	for len(open) > 0 {
		c := open[len(open)-1]
		open = open[:len(open)-1]
		for _, i := range f.has[c] {
			if inside[i] {
				look(i)
			}
		}
	}
	return slices.Sorted(maps.Keys(got))
}

func decAll(of []int, is func(int) bool) bool {
	return !slices.ContainsFunc(of, func(i int) bool { return !is(i) })
}

// bounds works out one finding, part by part. No limit is one of 0.
func (f *decFile) bounds(root, limit int) decBounds {
	b := decBounds{low: make([]bool, len(f.changes)), high: make([]bool, len(f.changes))}
	put := func(to []bool, p decPart, some []int) {
		for _, c := range p.changes {
			to[c] = false
		}
		for _, c := range some {
			to[c] = true
		}
	}
	for _, p := range f.parts {
		if !p.mixed {
			low, high := f.spread(p, root, b.low, b.high), f.spread(p, root, b.high, b.low)
			put(b.low, p, low)
			put(b.high, p, high)
			continue
		}
		most := f.spread(p, root, b.high, b.low) // no member is in the lower one yet
		if len(most) == 0 {
			continue
		}
		b.largest = max(b.largest, len(p.changes))
		var least []int
		for i := 1; ; i++ {
			if limit > 0 && i > limit {
				b.rounds, b.cut = max(b.rounds, limit), true
				return b
			}
			put(b.high, p, most)
			next := f.spread(p, root, b.low, b.high)
			if slices.Equal(next, least) {
				b.rounds = max(b.rounds, i)
				break
			}
			least = next
			put(b.low, p, least)
			most = f.spread(p, root, b.high, b.low)
		}
	}
	return b
}

func (f *decFile) numberOf(t testing.TB, pointer string) int {
	t.Helper()
	i := slices.Index(f.changes, pointer)
	if i < 0 {
		t.Fatalf("no change at %s", pointer)
	}
	return i
}

// waits says whether a finding has a group: what it does now meets something that is to leave. What it does only
// together with another change counts where there is nothing that it does alone and that meets something.
func (f *decFile) waits(change int) bool {
	brings := strings.HasPrefix(f.changes[change], "/seams/")
	alone, kept, asks := false, [2]bool{}, [2]bool{} // by whether another change is needed
	holds := map[nameIn][]decReceipt{}
	for _, i := range f.has[change] {
		holds[f.receipts[i].at] = nil
	}
	for _, r := range f.receipts {
		if of, there := holds[r.at]; there && r.here && len(r.names) == 0 {
			holds[r.at] = append(of, r)
		}
	}
	for _, i := range f.has[change] {
		r := f.receipts[i]
		if words := f.words(r.names); len(words) > 0 && !brings && words[len(words)-1] != change {
			continue // the last of the words to decide waits
		}
		if brings == (len(r.names) > 0) || !brings && !r.here {
			continue
		}
		others := slices.DeleteFunc(slices.Clone(holds[r.at]), func(o decReceipt) bool { return o.source == r.source })
		by := 0
		if len(r.names) > 1 {
			by = 1
		} else if !brings {
			alone = alone || slices.ContainsFunc(f.receipts, func(o decReceipt) bool { return o.at == r.at && o.source != r.source })
		}
		kept[by] = kept[by] || slices.ContainsFunc(others, func(o decReceipt) bool { return len(o.ends) == 0 })
		asks[by] = asks[by] || len(others) > 0
	}
	if alone {
		return asks[0] && !kept[0]
	}
	return (asks[0] || asks[1]) && !kept[0] && !kept[1]
}

// size is the size of a file by this count: the changes and receipts, and how often one is
// named by the other.
func (f *decFile) size() (nodes, deps int) {
	nodes = len(f.changes) + len(f.receipts)
	for _, r := range f.receipts {
		deps += len(r.brings) + len(r.names) + len(r.ends) + 1
	}
	return nodes, deps
}
