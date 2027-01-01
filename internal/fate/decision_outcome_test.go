package fate

import (
	"cmp"
	"fmt"
	"maps"
	"math/bits"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/edit"
	"github.com/paulxiep/caravan/internal/naming"
)

// What becomes of a file under any set of changes is worked out here from the file, the format
// and the editor. A change is one that an author makes by hand: a secret takes as its name what
// "path" says, what a wagon uses goes to the entry that implements it, and a resource states the
// old names of its type. Nothing of the code under test is asked for it.
//
// An entry gets a name from a source, which is a delivery, while the source reaches the entry and
// has the name. That is worked out for each delivery apart, and held against a count of the file
// in which a set of changes is made. All else here follows from the deliveries.

// handSet is a set of changes, by their numbers.
type handSet uint64

func (s handSet) has(i int) bool { return s&(1<<i) != 0 }

// handChange is one change, with the finding that asks for it.
type handChange struct {
	finding string
	of      origin              // the thing that it gives other names, or nothing
	edits   []edit.Edit         // those that give the names, or that take out what a wagon uses
	brings  map[string][]string // what it adds to "uses", by the entry
}

// delivered is a name of an entry with one source, now or after some changes.
type delivered struct {
	nameIn
	source origin
	here   bool    // the source reaches the entry now
	brings handSet // those that bring it there, of which one is enough
	names  handSet // those without which the source does not have the name
	ends   handSet // those that give the source another name
}

func (d delivered) holds(x handSet) bool {
	return (d.here || d.brings&x != 0) && d.names&^x == 0 && d.ends&x == 0
}

// handFile is a file with all changes and all deliveries.
type handFile struct {
	t       testing.TB
	tree    any
	found   step         // which offers are shown is read from it
	changes []handChange // in the order of their findings
	all     []delivered  // by the entry, the name and the source
	cells   map[nameIn][]delivered
	order   []nameIn
	rounds  *decFile // the same for the count of rounds, once it is asked for
}

// knownRows are the findings of the files here. Those that change no name are among them.
var knownRows = map[string]bool{
	"default-by-id": true, "override-by-id": true, "resource-by-id": true,
	"secret-path-environment": true, "wagon-uses": true, "shared-type-name": true, // these can
	"wagon-path": false, "wagon-impl": false, "queue-not-used": false, "shared-type-value": false,
	"bucket-region": false, "bucket-keys": false,
}

// oldNamesByHand are the names that a resource of each type had, whatever its id.
var oldNamesByHand = map[string]map[string]any{
	"cache": {"url": "REDIS_URL"}, "queue": {"url": "QUEUE_URL"},
	"bucket": {"bucket": "S3_BUCKET", "endpoint": "S3_ENDPOINT_URL", "region": "AWS_REGION", "access_key_id": "AWS_ACCESS_KEY_ID", "secret_access_key": "AWS_SECRET_ACCESS_KEY"},
}

func usesListed(entry any) []any { return listOf(mapOf(entry)["uses"]) }

func changesByHand(t testing.TB, s step) *handFile {
	t.Helper()
	h := &handFile{t: t, found: s, tree: s.tree, cells: map[nameIn][]delivered{}}
	root := mapOf(s.tree)
	entries, resources, secrets := mapOf(root["entries"]), mapOf(root["resources"]), mapOf(root["secrets"])
	made := map[string]handChange{}
	for id, one := range secrets {
		path, now := textOf(mapOf(one)["path"]), naming.Secret(id, textOf(mapOf(one)["name"]))
		if path != "" && path != now {
			made[pathOf(id)] = handChange{of: secretOrigin(id), edits: pathsToNames(s.tree, id)}
		}
	}
	for wagon, one := range mapOf(root["seams"]) {
		if len(usesListed(one)) == 0 {
			continue
		}
		provider := textOf(mapOf(one)["provider"])
		for id, e := range entries {
			if provider == "" && mapOf(e)["path"] != nil && mapOf(e)["path"] == mapOf(one)["path"] {
				provider = id
			}
		}
		if entries[provider] == nil {
			t.Fatalf("no entry implements the wagon %q", wagon)
		}
		var lacks []string
		for _, item := range usesListed(one) {
			if id := textOf(item); !slices.Contains(usesListed(entries[provider]), item) && !slices.Contains(lacks, id) {
				lacks = append(lacks, id)
			}
		}
		if len(lacks) > 0 {
			made["wagon-uses dropped /seams/"+wagon+"/uses"] = handChange{edits: []edit.Edit{remove("/seams/" + wagon + "/uses")}, brings: map[string][]string{provider: lacks}}
		}
	}
	ofType, isUsed := map[string]int{}, map[string]bool{}
	for _, r := range resources {
		ofType[textOf(mapOf(r)["type"])]++
	}
	for _, e := range entries {
		for _, item := range usesListed(e) {
			isUsed[textOf(item)] = true
		}
	}
	for id, r := range resources {
		if kind := textOf(mapOf(r)["type"]); ofType[kind] > 1 && isUsed[id] && oldNamesByHand[kind] != nil && mapOf(r)["settings"] == nil {
			made[typeNameOf(id)] = handChange{of: origin{"resources", id, ""}, edits: []edit.Edit{set("/resources/"+id+"/settings", oldNamesByHand[kind])}}
		}
	}
	for _, pointer := range decWordsOf(s.tree) {
		made[decWordRow(pointer)+" not-carried "+pointer] = handChange{edits: []edit.Edit{remove(pointer)}}
	}
	for _, f := range s.found {
		one, there := made[label(f)]
		asks, known := knownRows[f.row.id]
		// One that states other names itself is told of them, and nothing would change them.
		named := f.row.id == "shared-type-name" && mapOf(resources[strings.TrimPrefix(f.exact(), "/resources/")])["settings"] != nil
		if !known || asks && !there && !named && f.row.id == "shared-type-name" {
			t.Fatalf("a finding that is not known here: %s in\n%s", label(f), textOfTree(t, s.tree))
		}
		if there {
			one.finding = label(f)
			h.changes = append(h.changes, one)
			delete(made, one.finding)
		}
	}
	if len(made) > 0 || len(h.changes) > 60 {
		t.Fatalf("%d changes, and no finding for %q in\n%s", len(h.changes), sortedKeys(made), textOfTree(t, s.tree))
	}
	h.deliver()
	return h
}

// namesOf are the names that a thing gives whichever entry gets it.
func (h *handFile) namesOf(tree any, id string) map[string][]origin {
	one := maps.Clone(mapOf(tree))
	one["entries"] = map[string]any{"any": map[string]any{"uses": []any{id}}}
	return decOrigins(h.t, one)["any"]
}

// deliver works out all deliveries.
func (h *handFile) deliver() {
	type nameOf struct {
		setting     string
		source      origin
		names, ends handSet
	}
	known := map[string][]nameOf{}
	names := func(id string) []nameOf {
		if out, there := known[id]; there {
			return out
		}
		var out []nameOf
		now := h.namesOf(h.tree, id)
		after := map[int]map[string][]origin{}
		for i, c := range h.changes {
			if c.of.id != id || c.of.section == "" {
				continue
			}
			tree, fault := edit.Apply(h.tree, c.edits...)
			if fault != nil {
				h.t.Fatalf("%s does not apply: %+v", c.finding, *fault)
			}
			after[i] = h.namesOf(tree, id)
		}
		if len(after) > 1 {
			h.t.Fatalf("several changes of %q", id)
		}
		for setting, from := range now {
			for _, o := range from {
				n := nameOf{setting: setting, source: o}
				for i, then := range after {
					if !slices.Contains(then[setting], o) {
						n.ends |= 1 << i
					}
				}
				out = append(out, n)
			}
		}
		for i, then := range after {
			for setting, from := range then {
				for _, o := range from {
					if !slices.Contains(now[setting], o) {
						out = append(out, nameOf{setting: setting, source: o, names: 1 << i})
					}
				}
			}
		}
		for setting, from := range h.namesOf(h.withoutWords(), id) {
			for _, o := range from {
				if words, _ := h.wordsOver(id); len(after) == 0 && words != 0 && !slices.Contains(now[setting], o) {
					out = append(out, nameOf{setting: setting, source: o, names: words}) // all of the words have to go
				}
			}
		}
		known[id] = out
		return out
	}
	resources := mapOf(mapOf(h.tree)["resources"])
	for entry, e := range mapOf(mapOf(h.tree)["entries"]) {
		here, brings := map[string]bool{}, map[string]handSet{}
		for _, item := range usesListed(e) {
			here[textOf(item)] = true
		}
		for _, item := range listOf(mapOf(e)["triggers"]) {
			if from := textOf(mapOf(mapOf(item)["queue"])["from"]); textOf(mapOf(resources[from])["type"]) == "queue" {
				here[from] = true
			}
		}
		for i, c := range h.changes {
			for _, id := range c.brings[entry] {
				brings[id] |= 1 << i
			}
		}
		ids := maps.Clone(here)
		for id := range brings {
			ids[id] = true
		}
		for id := range ids {
			for _, n := range names(id) {
				d := delivered{nameIn{entry, n.setting}, n.source, here[id], brings[id], n.names, n.ends}
				// What says which engine a type has comes with each resource of the type.
				if i := slices.IndexFunc(h.all, func(o delivered) bool { return o.nameIn == d.nameIn && o.source == d.source && o.names == d.names }); i >= 0 {
					h.all[i].here, h.all[i].brings = h.all[i].here || d.here, h.all[i].brings|d.brings
				} else {
					h.all = append(h.all, d)
				}
			}
		}
	}
	slices.SortFunc(h.all, func(a, b delivered) int {
		return cmp.Or(compareNamesIn(a.nameIn, b.nameIn), compareOrigins(a.source, b.source), cmp.Compare(a.names, b.names))
	})
	for _, d := range h.all {
		if h.cells[d.nameIn] == nil {
			h.order = append(h.order, d.nameIn)
		}
		h.cells[d.nameIn] = append(h.cells[d.nameIn], d)
	}
}

func compareOrigins(a, b origin) int {
	return cmp.Or(cmp.Compare(a.section, b.section), cmp.Compare(a.id, b.id), cmp.Compare(a.detail, b.detail))
}

// counted makes a set of changes with the editor and counts who gives what then.
func (h *handFile) counted(x handSet) map[string]map[string][]origin {
	h.t.Helper()
	var edits []edit.Edit
	lists := map[string][]any{}
	for i, c := range h.changes {
		if !x.has(i) {
			continue
		}
		edits = append(edits, c.edits...)
		for entry, ids := range c.brings {
			if lists[entry] == nil {
				lists[entry] = slices.Clone(usesListed(mapOf(mapOf(h.tree)["entries"])[entry]))
			}
			for _, id := range ids {
				if !slices.Contains(lists[entry], any(id)) {
					lists[entry] = append(lists[entry], id)
				}
			}
		}
	}
	for _, entry := range sortedKeys(lists) {
		edits = append(edits, set("/entries/"+entry+"/uses", lists[entry]))
	}
	tree, fault := edit.Apply(h.tree, edits...)
	if fault != nil {
		h.t.Fatalf("the changes %v do not apply: %+v", h.said(x), *fault)
	}
	out := decOrigins(h.t, tree)
	for _, names := range out {
		for setting, from := range names {
			names[setting] = originsInOrder(from)
		}
	}
	return out
}

// under says the same from the deliveries.
func (h *handFile) under(x handSet) map[string]map[string][]origin {
	out := map[string]map[string][]origin{}
	for entry := range mapOf(mapOf(h.tree)["entries"]) {
		out[entry] = map[string][]origin{}
	}
	for _, d := range h.all {
		if d.holds(x) {
			out[d.entry][d.setting] = append(out[d.entry][d.setting], d.source)
		}
	}
	return out
}

// agrees says whether the count and the deliveries come to the same.
func (h *handFile) agrees(x handSet) bool { return reflect.DeepEqual(h.counted(x), h.under(x)) }

func (h *handFile) said(x handSet) []string {
	var out []string
	for i, c := range h.changes {
		if x.has(i) {
			out = append(out, c.finding[slices.Index([]byte(c.finding), '/'):])
		}
	}
	return out
}

// numberOf is the number of a change by the pointer of its finding.
func (h *handFile) numberOf(pointer string) int {
	h.t.Helper()
	for i := range h.changes {
		if h.said(1 << i)[0] == pointer {
			return i
		}
	}
	h.t.Fatalf("no change at %s", pointer)
	return 0
}

// holders are the other sources that give an entry the name of a delivery now, and whether one of
// them keeps it.
func (h *handFile) holders(d delivered) (all []delivered, kept bool) {
	for _, o := range h.cells[d.nameIn] {
		if o.holds(0) && o.source != d.source {
			all, kept = append(all, o), kept || o.ends == 0
		}
	}
	return all, kept
}

// asksOf are the changes that would have to be made for a delivery: what gives what has the name
// another one. Where something keeps it, nothing is asked for.
func (h *handFile) asksOf(d delivered) (all handSet) {
	holders, kept := h.holders(d)
	if d.holds(0) || kept {
		return 0
	}
	for _, o := range holders {
		all |= o.ends
	}
	return all
}

// leads is all that a change leads to, where a delivery counts only if nothing of a set ends it.
func (h *handFile) leads(root int, ended handSet) handSet {
	x := handSet(1) << root
	for {
		more := x
		for _, d := range h.all {
			if (d.here || d.brings&more != 0) && d.names&^more == 0 && d.ends&ended == 0 {
				more |= h.asksOf(d)
			}
		}
		if more == x {
			return x
		}
		x = more
	}
}

// steps follows the search from what a change leads to when nothing ends a delivery, until two sets
// lead to one another: the smaller one and the larger one, or one that leads to itself.
func (h *handFile) steps(root int) (least, most handSet) {
	seen := []handSet{h.leads(root, 0)}
	for {
		next := h.leads(root, seen[len(seen)-1])
		if at := slices.Index(seen, next); at >= 0 {
			if at < len(seen)-2 {
				h.t.Fatalf("the search goes round through %d sets", len(seen)-at)
			}
			least, most = min(seen[at], seen[len(seen)-1]), max(seen[at], seen[len(seen)-1])
			if least&^most != 0 {
				h.t.Fatalf("of the two sets %q and %q none has the other", h.said(least), h.said(most))
			}
			return least, most
		}
		seen = append(seen, next)
	}
}

// triedAmongAtMost is how many changes may be in question for a group to be looked for among them.
const triedAmongAtMost = 6

// group is what has to change together with one change. Where the search does not rest, turns has
// the two sets that lead to one another, and of the changes that only one of them has each choice is
// tried. The one that leads to itself is the group.
func (h *handFile) group(root int) (g handSet, turns []handSet, settled bool) {
	least, most := h.steps(root)
	if least == most {
		return least, nil, true
	}
	turns = []handSet{least, most}
	rest := most &^ least
	if bits.OnesCount64(uint64(rest)) > triedAmongAtMost {
		return 0, turns, false
	}
	found := 0
	for some := rest; ; some = (some - 1) & rest {
		if x := least | some; h.leads(root, x) == x {
			g, found = x, found+1
		}
		if some == 0 {
			break
		}
	}
	if found != 1 {
		return 0, turns, false
	}
	return g, turns, true
}

// isClosed and isSupported are the two properties of a group, by which it can be found without
// a search.
func (h *handFile) isClosed(g handSet) bool {
	return !slices.ContainsFunc(h.all, func(d delivered) bool { return d.holds(g) && h.asksOf(d)&^g != 0 })
}

func (h *handFile) isSupported(root int, g handSet) bool {
	reached := handSet(1) << root
	for {
		more := reached
		for _, d := range h.all {
			if d.holds(g) && (d.names|d.brings&g)&more != 0 {
				more |= h.asksOf(d) & g
			}
		}
		if more == reached {
			return more == g
		}
		reached = more
	}
}

// amongst are all sets with a property among what a change can lead to, or none and false where they are
// too many to go through.
func (h *handFile) amongst(root int, is func(handSet) bool) ([]handSet, bool) {
	most, first := h.leads(root, 0), handSet(1)<<root
	rest := most &^ first
	if bits.OnesCount64(uint64(rest)) > 12 {
		return nil, false
	}
	var out []handSet
	for some := rest; ; some = (some - 1) & rest {
		if is(some | first) {
			out = append(out, some|first)
		}
		if some == 0 {
			return out, true
		}
	}
}

// groupsOf are the sets that lead to themselves, and setsOf those that are closed and supported.
func (h *handFile) groupsOf(root int) ([]handSet, bool) {
	return h.amongst(root, func(x handSet) bool { return h.leads(root, x) == x })
}

func (h *handFile) setsOf(root int) []handSet {
	out, _ := h.amongst(root, func(x handSet) bool { return h.isClosed(x) && h.isSupported(root, x) })
	return out
}

// inRing says whether some of a group lead back to themselves.
func (h *handFile) inRing(g handSet) bool {
	leads := make([]handSet, len(h.changes))
	for _, d := range h.all {
		if !d.holds(g) {
			continue
		}
		for i := range leads {
			if (d.names | d.brings&g).has(i) {
				leads[i] |= h.asksOf(d)
			}
		}
	}
	for range leads {
		for i := range leads {
			for k := range leads {
				if leads[i].has(k) {
					leads[i] |= leads[k]
				}
			}
		}
	}
	for i := range leads {
		if g.has(i) && leads[i].has(i) {
			return true
		}
	}
	return false
}

// handBeside is a pair that needs one change more.
type handBeside struct {
	pairAt
	fixed    bool // the other one has the name now and keeps it
	with     outsideAct
	change   int
	composes bool // it takes out a word that says how a resource is provided, and names nothing
}

// told is how a hint names the thing that the other change is about, and what that change does to it.
func (b *handBeside) told() (who, does string) {
	who = namedInHint(b.with.section, b.with.id, false)
	switch {
	case b.with.brings:
		return who, `is added to "uses" of ` + namedInHint("entries", b.with.entry, false)
	case b.composes:
		return who, `comes to use "oss-local" through a change of composition`
	}
	return who, "gets another name"
}

// handOutcome is what comes of one change and its group.
type handOutcome struct {
	group  handSet
	turns  []handSet // the two sets that the search goes to and fro between, if it does
	end    ending
	why    int // why it is not settled, as in openWhyOf
	rounds int
	at     pairAt
	beside *handBeside
	moot   []nameIn
}

// byParts is the file for the count of rounds.
func (h *handFile) byParts() *decFile {
	if h.rounds == nil {
		h.rounds = decOf(h)
	}
	return h.rounds
}

// Why a group is not settled, as openWhyOf has it.
const (
	decOpenForNone = iota + 1
	decOpenForSeveral
	decOpenForMany
	decOpenByLimit
	decOpenByWork
)

// whyOpen is the reason for a group that is not settled, where the rounds have come to rest.
func (h *handFile) whyOpen(root int, turns []handSet) int {
	rest := turns[1] &^ turns[0]
	if bits.OnesCount64(uint64(rest)) > triedAmongAtMost {
		return decOpenForMany
	}
	for some := rest; some != 0; some = (some - 1) & rest {
		if x := turns[0] | some; h.leads(root, x) == x {
			return decOpenForSeveral // there is one, and it is not the only one
		}
	}
	return decOpenForNone
}

func (h *handFile) outcome(root int) handOutcome {
	b := h.byParts().bounds(root, roundLimitOf())
	g, turns, settled := h.group(root)
	if b.cut {
		return handOutcome{turns: turns, end: endsUnsettled, why: decOpenByLimit, rounds: b.rounds}
	}
	if !settled {
		return handOutcome{turns: turns, end: endsUnsettled, why: h.whyOpen(root, turns), rounds: b.rounds}
	}
	out := handOutcome{group: g, turns: turns, end: endsFree, rounds: b.rounds}
	if h.inRing(g) {
		out.end = endsInRing
	}
	for _, at := range h.order {
		var made, stay []delivered
		for _, d := range h.cells[at] {
			switch {
			case !d.holds(g):
			case d.holds(0):
				stay = append(stay, d)
			default:
				made = append(made, d)
			}
		}
		if len(made) > 0 && len(stay) > 0 && out.end < endsBlocked {
			first := max(slices.IndexFunc(stay, func(d delivered) bool { return d.ends == 0 }), 0)
			out.end, out.at = endsBlocked, pairAt{at, made[0].source, stay[first].source}
		}
		if len(made) > 1 && out.end < endsContested {
			out.end, out.at = endsContested, pairAt{at, made[0].source, made[1].source}
		}
	}
	out.beside = h.besideGroup(g)
	for _, c := range h.conflicts(root) {
		if c.via || c.as != needsTogether || slices.Contains(out.moot, c.nameIn) {
			continue
		}
		// What the change has a part in keeps the name from being moot, and so does its thing where it
		// gives the name to the entry already.
		if !slices.ContainsFunc(h.cells[c.nameIn], func(d delivered) bool {
			return d.holds(g) && ((d.names | d.brings).has(root) || d.source == c.taker && d.holds(0))
		}) {
			out.moot = append(out.moot, c.nameIn)
		}
	}
	return out
}

// decComposes says whether a change takes out a word that says how resources are provided, by the place it edits.
func decComposes(c handChange) bool {
	return slices.ContainsFunc(c.edits, func(e edit.Edit) bool {
		at := strings.Split(e.Pointer, "/")
		return e.Action == edit.Remove && (at[len(at)-1] == "default_composition" || slices.Contains(at[max(0, len(at)-2):], "composition"))
	})
}

// besideGroup is the first pair that comes of one change more, and neither of the group alone nor
// of that change alone: by the entry, the name, the source that needs that change, whether that
// change gives it a name or brings it, the other source, whether another finding asks for that
// change, and the finding.
func (h *handFile) besideGroup(g handSet) *handBeside {
	both := func(a, b delivered, x handSet) bool { return a.holds(x) && b.holds(x) }
	for _, at := range h.order {
		var first *handBeside
		here := h.cells[at]
		for q := range h.changes {
			if g.has(q) {
				continue
			}
			alone := handSet(1) << q
			for i, a := range here {
				for _, b := range here[i+1:] {
					if a.source == b.source || !both(a, b, g|alone) || both(a, b, g) || both(a, b, alone) {
						continue
					}
					needs, other := a, b
					if a.holds(g) {
						needs, other = b, a
					}
					with := outsideAct{section: needs.source.section, id: needs.source.id}
					if len(h.changes[q].brings) > 0 {
						with.brings, with.entry = true, at.entry
					}
					one := &handBeside{pairAt{at, needs.source, other.source}, other.holds(0) && other.ends == 0, with, q, decComposes(h.changes[q])}
					if first == nil || h.before(one, first) {
						first = one
					}
				}
			}
		}
		if first != nil {
			return first
		}
	}
	return nil
}

func (h *handFile) before(b, o *handBeside) bool {
	if by := compareOrigins(b.taker, o.taker); by != 0 {
		return by < 0
	}
	if b.with.brings != o.with.brings {
		return o.with.brings
	}
	if by := compareOrigins(b.other, o.other); by != 0 {
		return by < 0
	}
	return h.shows(h.found, b.change) && !h.shows(h.found, o.change) // else the earlier finding, which was there first
}

// handConflict is what speaks against a change, by the policy that was there before: every delivery
// that it has a part in is held against what the entry gets now, and against every other one that
// some change could make. To use a thing goes before a new name for another one.
type handConflict struct {
	nameIn
	taker  origin
	as     standing
	owners []origin
	via    bool // another change would have to bring the taker there
	own    bool // the change alone brings it about
}

func (h *handFile) conflicts(change int) []handConflict {
	out, _ := h.conflictsWith(change, true)
	return out
}

// conflictsWith has with each conflict the changes that give the name there. Where several words have to
// go for that, it is a conflict of each of them, or with last only of the one that decides last.
func (h *handFile) conflictsWith(change int, last bool) (out []handConflict, names []handSet) {
	brings := len(h.changes[change].brings) > 0
	for _, d := range h.all {
		if brings && (!d.brings.has(change) || d.names != 0) || !brings && !d.names.has(change) {
			continue
		}
		if last && !brings && h.lastWord(d.names) != change && h.isWord(change) {
			continue // of the words that have to go together the last to decide waits
		}
		c := handConflict{nameIn: d.nameIn, taker: d.source, via: !brings && !d.here}
		c.own = !c.via && (brings || d.names == 1<<change)
		holders, kept := h.holders(d)
		for _, o := range holders {
			if !kept || o.ends == 0 {
				c.owners = append(c.owners, o.source)
			}
		}
		switch {
		case kept:
			c.as = hasFixedOwner
		case len(holders) > 0:
			c.as = needsTogether
		case d.holds(0):
			continue // it is there by another way
		default:
			var named []origin
			for _, o := range h.cells[d.nameIn] {
				switch {
				case o.source == d.source:
				case o.names == 0:
					c.owners = append(c.owners, o.source)
				case !brings:
					named = append(named, o.source)
				}
			}
			if len(c.owners) == 0 {
				c.owners = named
			}
			if c.as = isContested; len(c.owners) == 0 {
				continue
			}
		}
		out, names = append(out, c), append(names, d.names)
	}
	return out, names
}

// decDeciding are those of some conflicts that say how a change stands: the ones that it brings about alone,
// where there are such, then those that need no other change to bring the taker, and else all.
func decDeciding(all []handConflict) []handConflict {
	for _, is := range []func(handConflict) bool{func(c handConflict) bool { return c.own }, func(c handConflict) bool { return !c.via }} {
		if slices.ContainsFunc(all, is) {
			return slices.DeleteFunc(slices.Clone(all), func(c handConflict) bool { return !is(c) })
		}
	}
	return all
}

// stands is how a change stands, and whether that needs another change to bring something. What needs
// another change does not decide it where the change brings something about alone: so a review ruled.
func (h *handFile) stands(change int) (as standing, via bool) {
	all := decDeciding(h.conflicts(change))
	for _, c := range all {
		as = max(as, c.as)
	}
	return as, len(all) > 0 && all[0].via
}

func (o handOutcome) String() string {
	beside := "nothing"
	if o.beside != nil {
		beside = fmt.Sprintf("%+v", *o.beside)
	}
	return fmt.Sprintf("end %d (open for %d) at %v, beside %s, moot %v, after %d rounds", o.end, o.why, o.at, beside, o.moot, o.rounds)
}

// shows says whether the offer to make a change is shown, by a report and not by the file.
func (h *handFile) shows(s step, change int) bool {
	c := h.changes[change]
	of := s.told[slices.IndexFunc(s.found, func(f finding) bool { return label(f) == c.finding })]
	if c.of.section == "secrets" { // the same finding can offer to keep the name that there is
		return slices.ContainsFunc(of.offers, func(o offer) bool { return givesName(o, h.tree, c.of.id) })
	}
	return len(of.offers) > 0
}
