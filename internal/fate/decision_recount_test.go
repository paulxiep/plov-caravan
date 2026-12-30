package fate

import (
	"cmp"
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/edit"
	"github.com/paulxiep/caravan/internal/naming"
)

// What a group of changes results in is counted here in the file that comes of them. The edits
// of the group, and only those, are applied to the tree, and originsOf says who gives what then.
// Which secrets a group has comes from such counts as well, and not from the enumeration.

// nameIn is a setting name of an entry.
type nameIn struct{ entry, setting string }

func compareNamesIn(a, b nameIn) int {
	return cmp.Or(cmp.Compare(a.entry, b.entry), cmp.Compare(a.setting, b.setting))
}

// recount is a file with what each proposal alone makes of it.
type recount struct {
	t      testing.TB
	tree   any
	before map[string]map[string][]origin
	gives  map[string][]nameIn // where a secret has its name once its "path" is made its name, sorted
	// wide takes in what is to leave a name that something else keeps. It is the reading of a group
	// that the decisions do not have, and only counted beside the other one.
	wide bool
}

func newRecount(t testing.TB, tree any) recount {
	t.Helper()
	c := recount{t: t, tree: tree, before: originsOf(t, tree), gives: map[string][]nameIn{}}
	for _, id := range sortedKeys(mapOf(mapOf(tree)["secrets"])) {
		if textOf(mapOf(mapOf(mapOf(tree)["secrets"])[id])["path"]) == "" {
			continue
		}
		var gets []nameIn
		for entry, names := range c.after(id) {
			for setting, from := range names {
				if slices.Contains(from, secretOrigin(id)) && !slices.Contains(c.before[entry][setting], secretOrigin(id)) {
					gets = append(gets, nameIn{entry, setting})
				}
			}
		}
		if len(gets) > 0 { // or "path" says the name that there is, or no entry uses the secret
			slices.SortFunc(gets, compareNamesIn)
			c.gives[id] = gets
		}
	}
	return c
}

// after counts the file in which the proposals of some secrets are made, and nothing else.
func (c recount) after(ids ...string) map[string]map[string][]origin {
	c.t.Helper()
	made, fault := edit.Apply(c.tree, pathsToNames(c.tree, ids...)...)
	if fault != nil {
		c.t.Fatalf("the proposals of %q do not apply: %+v", ids, *fault)
	}
	return originsOf(c.t, made)
}

// moves says whether something has a proposal by which it leaves the name that it gives.
func (c recount) moves(o origin) bool { return o.section == "secrets" && c.gives[o.id] != nil }

// needs are the secrets that have a name which one is to get, and that are to leave it. What has
// such a name and stays is in keeps. Where something stays, nothing is needed of the others that
// have the name in that entry: whether they are to move rests on what becomes of the one that stays.
func (c recount) needs(id string) (leave []string, keeps []origin) {
	for _, at := range c.gives[id] {
		var stay []origin
		for _, o := range c.before[at.entry][at.setting] {
			if !c.moves(o) {
				stay = append(stay, o)
			}
		}
		keeps = append(keeps, stay...)
		if len(stay) > 0 && !c.wide {
			continue
		}
		for _, o := range c.before[at.entry][at.setting] {
			if c.moves(o) && !slices.Contains(leave, o.id) {
				leave = append(leave, o.id)
			}
		}
	}
	return leave, keeps
}

// behind are all that some secrets need, and what those need, and so on.
func (c recount) behind(ids []string) []string {
	var out []string
	for next := slices.Clone(ids); len(next) > 0; next = next[1:] {
		leave, _ := c.needs(next[0])
		for _, id := range leave {
			if !slices.Contains(out, id) {
				out, next = append(out, id), append(next, id)
			}
		}
	}
	return out
}

// pairAt is a name of an entry with one that is to get it, and another that has it or asks for it.
type pairAt struct {
	nameIn
	taker, other origin
}

// resulting is what comes of the changes of one group.
type resulting struct {
	group []string
	now   map[string]map[string][]origin
	end   ending
	at    pairAt // of endsBlocked and endsContested. Of a blocked end the other is the first that stays
	// beside is the first pair that comes of one change more, and neither of the group nor of
	// that change alone. The taker is what needs that change.
	beside *pairAt
}

func (c recount) resultOf(id string) resulting {
	c.t.Helper()
	r := resulting{group: []string{id}, end: endsFree}
	for _, one := range c.behind(r.group) {
		if one != id {
			r.group = append(r.group, one)
		}
	}
	slices.Sort(r.group)
	r.now = c.after(r.group...)

	var gets []nameIn
	for _, member := range r.group {
		gets = append(gets, c.gives[member]...)
		if slices.Contains(c.behind([]string{member}), member) {
			r.end = endsInRing
		}
	}
	slices.SortFunc(gets, compareNamesIn)
	var blocked, twice *pairAt
	for _, at := range slices.Compact(gets) {
		var members, stay []origin
		for _, o := range originsInOrder(r.now[at.entry][at.setting]) {
			if o.section == "secrets" && slices.Contains(r.group, o.id) {
				members = append(members, o)
			} else if !c.moves(o) { // what is to leave and is not of the group can be there beside it
				stay = append(stay, o)
			}
		}
		if len(members) == 0 {
			c.t.Fatalf("no one of the group %q gives %v once it is made", r.group, at)
		}
		if len(stay) > 0 && blocked == nil {
			blocked = &pairAt{at, members[0], stay[0]}
		}
		if len(members) > 1 && twice == nil {
			twice = &pairAt{at, members[0], members[1]}
		}
	}
	r.beside = c.besideOf(r)
	switch {
	case blocked != nil:
		r.end, r.at = endsBlocked, *blocked
	case twice != nil:
		r.end, r.at = endsContested, *twice
	}
	return r
}

// besideOf makes each other change with the group and by itself, and counts.
func (c recount) besideOf(r resulting) *pairAt {
	c.t.Helper()
	var first *pairAt
	for _, id := range sortedKeys(c.gives) {
		if c.gives[id] == nil || slices.Contains(r.group, id) {
			continue
		}
		both, alone := c.after(append([]string{id}, r.group...)...), c.after(id)
		for _, at := range c.gives[id] {
			if first != nil && compareNamesIn(at, first.nameIn) >= 0 {
				continue
			}
			for _, other := range originsInOrder(both[at.entry][at.setting]) {
				p := pairAt{at, secretOrigin(id), other}
				if hasPair(both, p) && !hasPair(r.now, p) && !hasPair(alone, p) {
					first = &p
					break
				}
			}
		}
	}
	return first
}

func firstOf(c modelConflict) pairAt {
	return pairAt{nameIn{c.entry, c.setting}, secretOrigin(c.taker), originsInOrder(c.owners)[0]}
}

func pairOf(c conflict) pairAt {
	return pairAt{nameIn{c.entry, c.setting}, origin(c.taker), origin(c.owner())}
}

// sameChain says whether two chains come to the same, without what is beside them.
func sameChain(a, b *chain) bool {
	return a.end == b.end && a.unread == b.unread && (a.end != endsBlocked && a.end != endsContested || pairOf(a.at) == pairOf(b.at))
}

// tally counts the statements of the verdicts, and how many of them do not hold.
type tally struct{ files, groups, free, ring, contested, blocked, beside, untrue, failed int }

func (n tally) String() string {
	return fmt.Sprintf("%d files, %d groups: %d end free, %d in a ring, %d contested, %d blocked; %d have a proposal beside them; %d state what is not so, and %d have any fault",
		n.files, n.groups, n.free, n.ring, n.contested, n.blocked, n.beside, n.untrue, n.failed)
}

// recounts holds the verdicts of files against the counts.
type recounts struct {
	clean, twice   tally // files in which no name comes twice, and those that begin with one that does
	claims, missed wrongs
}

func (h *recounts) report(t *testing.T) {
	t.Helper()
	t.Logf("no name comes twice at first: %v", h.clean)
	t.Logf("a name comes twice at first:  %v", h.twice)
	t.Run("what is stated is so", h.claims.report)
	t.Run("nothing is missed", h.missed.report)
}

// look compares all proposals of a file. It returns the file, and those of its proposals that need
// others with their chains.
func (h *recounts) look(t *testing.T, text string) (recount, map[string]*chain) {
	t.Helper()
	s := checked(t, text)
	c, chains := newRecount(t, s.tree), map[string]*chain{}
	n := &h.clean
	if len(severalOf(c.before)) > 0 {
		n = &h.twice
	}
	n.files++
	for _, id := range sortedKeys(c.gives) {
		v, _ := namesHeld(told(t, s, pathOf(id)).verdict)
		leave, keeps := c.needs(id)
		waits := len(keeps) == 0 && len(leave) > 0
		if (v != nil && v.standing == needsTogether) != waits {
			h.missed.add(text, "whether others are to change with a proposal")
			continue
		}
		if !waits {
			continue
		}
		n.groups++
		if v.chain == nil {
			h.missed.add(text, "a proposal that needs others has no end")
			n.failed++
			continue
		}
		chains[id] = v.chain
		if !h.one(text, c, id, v.chain, n) {
			n.failed++
		}
	}
	return c, chains
}

// one takes what a verdict states of a group word for word, and then looks for what it leaves out.
func (h *recounts) one(text string, c recount, id string, v *chain, n *tally) bool {
	r, good := c.resultOf(id), true
	bad := func(to *wrongs, what string, is any) {
		good = false
		to.add(fmt.Sprintf("%s\n# %s, group %q: %v; counted: end %d at %v, beside %v", text, id, r.group, is, r.end, r.at, r.beside), "%s", what)
	}
	member := func(o origin) bool { return o.section == "secrets" && slices.Contains(r.group, o.id) }

	switch v.end {
	case endsFree:
		n.free++
	case endsInRing:
		n.ring++
	case endsContested:
		n.contested++
		p := pairOf(v.at)
		if now := r.now[p.entry][p.setting]; p.taker == p.other || !slices.Contains(now, p.taker) || !slices.Contains(now, p.other) {
			bad(&h.claims, "the two of a contested end do not both give the name once the group is made", p)
		}
		if !member(p.taker) || !member(p.other) {
			bad(&h.claims, "one of the two of a contested end is not of the group", p)
		}
	case endsBlocked:
		n.blocked++
		p := pairOf(v.at)
		if now := r.now[p.entry][p.setting]; !slices.Contains(now, p.taker) || !slices.Contains(now, p.other) {
			bad(&h.claims, "the taker and the keeper of a blocked end do not both give the name once the group is made", p)
		}
		if !member(p.taker) || c.moves(p.other) || !slices.Contains(c.before[p.entry][p.setting], p.other) {
			bad(&h.claims, "the keeper of a blocked end does not keep the name, or its taker is not of the group", p)
		}
	}
	beside := besideOf(v)
	if beside != nil {
		n.beside++
		p := pairOf(*beside)
		if !c.moves(p.taker) || member(p.taker) {
			bad(&h.claims, "what is said to need one change more needs none, or one of the group", p)
		} else if both, alone := c.after(append([]string{p.taker.id}, r.group...)...), c.after(p.taker.id); !hasPair(both, p) || hasPair(r.now, p) || hasPair(alone, p) {
			bad(&h.claims, "the pair beside the group does not come of it with that change, or comes without", p)
		}
	}

	if !good {
		n.untrue++
	}

	switch {
	case v.end != r.end:
		bad(&h.missed, fmt.Sprintf("the end is %d, and it is counted as %d", v.end, r.end), v.end)
	case (r.end == endsContested || r.end == endsBlocked) && (v.at.entry != r.at.entry || v.at.setting != r.at.setting || origin(v.at.taker) != r.at.taker):
		bad(&h.missed, "the end is not told by the first entry, name and taker", pairOf(v.at))
	case r.end == endsContested && origin(v.at.owner()) != r.at.other:
		bad(&h.missed, "the end is not told by the first two that take the name", pairOf(v.at))
	case r.end == endsBlocked && origin(v.at.owner()) != r.at.other:
		bad(&h.missed, "the end is not told by the first that keeps the name", pairOf(v.at))
	}
	switch {
	case r.beside != nil && beside == nil:
		bad(&h.missed, "a proposal beside the group is not seen", nil)
	case r.beside == nil && beside != nil:
		bad(&h.missed, "there is no proposal beside the group", pairOf(*beside))
	case beside != nil && pairOf(*beside) != *r.beside:
		bad(&h.missed, "the proposal beside the group is not the first one", pairOf(*beside))
	}
	return good
}

// wovenFile makes a file in which "start" waits for several branches. The branches end in names
// that are free, that lead back, that something keeps or leaves, and mostly in one that they have
// in common. Other secrets ask for some of the names and wait for nothing. Which id and which
// entry stands for what is drawn, so that their order says nothing.
func wovenFile(r *rand.Rand) string {
	type secret struct{ id, name, path string }
	ids, entries := strings.Split("abcdefghijklmnopqrst", ""), strings.Split("api bell cron door edge fair gate hall item job key lamp", " ")
	r.Shuffle(len(ids), func(i, j int) { ids[i], ids[j] = ids[j], ids[i] })
	r.Shuffle(len(entries), func(i, j int) { entries[i], entries[j] = entries[j], entries[i] })
	var all []*secret
	add := func(name, path string) *secret {
		all = append(all, &secret{ids[len(all)], name, path})
		return all[len(all)-1]
	}
	uses, order := map[string][]string{}, []string{}
	use := func(entry string, some ...*secret) {
		if uses[entry] == nil {
			order = append(order, entry)
		}
		for _, one := range some {
			if !slices.Contains(uses[entry], one.id) {
				uses[entry] = append(uses[entry], one.id)
			}
		}
	}
	entry := func() string { return entries[len(order)] }
	ends := func(i int) string {
		return []string{"JOIN", "JOIN", "JOIN", "JOIN", fmt.Sprintf("FREE%d", i), "START", "REDIS_URL", "OTHER"}[r.Intn(8)]
	}

	start, join := add("START", "HELD"), entries[len(entries)-1]
	for i := range 1 + r.Intn(3) {
		at, last := entry(), add("HELD", "")
		use(at, start, last)
		for link := range r.Intn(3) {
			last.path = fmt.Sprintf("LINK%d%d", i, link)
			next := add(last.path, "")
			if r.Intn(2) == 0 {
				at = entry()
			}
			use(at, last, next)
			last = next
		}
		last.path = ends(i)
		if r.Intn(5) > 0 {
			use(join, last)
		}
	}
	if r.Intn(2) == 0 {
		use(join, add("JOIN", []string{"FREE", "START", "HELD", "OTHER"}[r.Intn(4)]))
	}
	if r.Intn(5) == 0 {
		use(join, add([]string{"JOIN", "OTHER"}[r.Intn(2)], ""))
	}
	for range r.Intn(3) {
		use(order[r.Intn(len(order))], add("", all[r.Intn(len(all))].path))
	}
	cache := r.Intn(4) == 0

	var b strings.Builder
	b.WriteString("name: s\nentries:\n")
	for _, one := range order {
		list := slices.Clone(uses[one])
		if cache && one == order[len(order)-1] {
			list = append(list, "store")
		}
		fmt.Fprintf(&b, "  %s: {uses: [%s]}\n", one, strings.Join(list, ", "))
	}
	if cache {
		b.WriteString("resources: {store: {type: cache}}\n")
	}
	b.WriteString("secrets:\n")
	for _, one := range all {
		fmt.Fprintf(&b, "  %s: {from: env", one.id)
		if one.name != "" {
			fmt.Fprintf(&b, ", name: %s", one.name)
		}
		if one.path != "" {
			fmt.Fprintf(&b, ", path: %s", one.path)
		}
		b.WriteString("}\n")
	}
	return b.String() + placedAlike(order)
}

// eachMadeFile makes files of both families that the old parser accepts.
func eachMadeFile(t *testing.T, do func(t *testing.T, r *rand.Rand, text string)) {
	t.Helper()
	for _, family := range []struct {
		name  string
		files int
		seed  int64
		text  func(*rand.Rand) string
	}{{"any names", filesOfDecisions, 83, familyFile}, {"branches that meet", filesOfDecisions, 97, wovenFile}} {
		r, other, accepted := rand.New(rand.NewSource(family.seed)), rand.New(rand.NewSource(family.seed+1)), 0
		for range family.files {
			text := family.text(r)
			if formerPlan(text) == nil {
				continue
			}
			accepted++
			do(t, other, text)
		}
		t.Logf("%s: the old parser accepts %d of %d files", family.name, accepted, family.files)
		if accepted < family.files*3/4 {
			t.Errorf("%s: too few to show anything", family.name)
		}
	}
}

// TestDecisionRecount makes the changes of each group, counts again, and holds the verdict to it.
func TestDecisionRecount(t *testing.T) {
	var h recounts
	eachMadeFile(t, func(t *testing.T, _ *rand.Rand, text string) {
		c, _ := h.look(t, text)
		m := decideAll(t, c.tree)
		for id, e := range m { // the enumeration is held to the counts as well
			if e.standing != modelTogether {
				continue
			}
			r := c.resultOf(id)
			alike := slices.Equal(e.group, r.group) && newModel(t, c.tree).endOf(id, e) == r.end && (e.beside == nil) == (r.beside == nil) &&
				(e.beside == nil || *r.beside == firstOf(*e.beside)) && (len(e.deciding) == 0 || r.at == firstOf(e.deciding[0]))
			if !alike {
				t.Errorf("%s: the enumeration has %v of %q, beside %v, and counted it is %+v in\n%s", id, e, e.group, e.beside, r, text)
			}
		}
	})
	h.report(t)
	if h.clean.groups < filesOfDecisions/5 || h.twice.groups < filesOfDecisions/20 {
		t.Error("too few to show anything")
	}
}

// TestDecisionRecountOfTheKinds: the searches hold enough groups of each kind by the counts, which
// do not depend on what is decided.
func TestDecisionRecountOfTheKinds(t *testing.T) {
	ends, beside, clean := map[ending]int{}, map[ending]int{}, 0
	eachMadeFile(t, func(t *testing.T, _ *rand.Rand, text string) {
		c := newRecount(t, read(t, text).Tree)
		if len(severalOf(c.before)) > 0 {
			return
		}
		clean++
		for _, id := range sortedKeys(c.gives) {
			if leave, keeps := c.needs(id); len(leave) == 0 || len(keeps) > 0 {
				continue
			}
			r := c.resultOf(id)
			ends[r.end]++
			if r.beside != nil {
				beside[r.end]++
			}
		}
	})
	t.Logf("%d files in which no name comes twice at first; ends free %d, in a ring %d, contested %d, blocked %d; with a proposal beside them %d, %d, %d, %d", clean,
		ends[endsFree], ends[endsInRing], ends[endsContested], ends[endsBlocked], beside[endsFree], beside[endsInRing], beside[endsContested], beside[endsBlocked])
	for _, end := range []ending{endsFree, endsInRing, endsContested, endsBlocked} {
		if ends[end] < filesOfDecisions/50 || beside[end] < filesOfDecisions/100 {
			t.Errorf("%d groups end as %d, %d of them with a proposal beside them, which is too few to show anything", ends[end], end, beside[end])
		}
	}
}

// TestDecisionRecountOfWhatIsKept counts what it would change to take into a group what is to leave
// a name that something else keeps in the same entry. It asks nothing of what is decided.
func TestDecisionRecountOfWhatIsKept(t *testing.T) {
	groups, blocked, members, kinds, cells, whole, beside, either := 0, 0, 0, 0, 0, 0, 0, 0
	eachMadeFile(t, func(t *testing.T, _ *rand.Rand, text string) {
		c := newRecount(t, read(t, text).Tree)
		wide := c
		wide.wide = true
		for _, id := range sortedKeys(c.gives) {
			if leave, keeps := c.needs(id); len(leave) == 0 || len(keeps) > 0 {
				continue
			}
			a, b := c.resultOf(id), wide.resultOf(id)
			groups++
			if a.end == endsBlocked {
				blocked++
			}
			if slices.Equal(a.group, b.group) {
				continue
			}
			members++
			one, other := a.beside, b.beside
			besideDiffers := (one == nil) != (other == nil) || one != nil && *one != *other
			if a.end != b.end {
				kinds++
			}
			if a.at.nameIn != b.at.nameIn {
				cells++
			}
			if a.at != b.at {
				whole++
			}
			if besideDiffers {
				beside++
			}
			if a.at.nameIn != b.at.nameIn || besideDiffers {
				either++
			}
		}
	})
	t.Logf("%d groups, %d of them blocked; in %d the wide reading has other members; of those the kind of the end differs in %d, its entry and name in %d, these or the two that are named in %d, what is beside in %d; the entry and name of the end or what is beside in %d",
		groups, blocked, members, kinds, cells, whole, beside, either)
}

// TestDecisionRecountWithOneMore adds a secret that asks for a name of a group and is asked for
// nothing. What comes of a group stays what it was. Only what is beside it can be another one.
func TestDecisionRecountWithOneMore(t *testing.T) {
	var h recounts
	var w wrongs
	added, compared, moved := 0, 0, 0
	eachMadeFile(t, func(t *testing.T, r *rand.Rand, text string) {
		var ignored recounts
		text = textOfTree(t, read(t, text).Tree) // the findings of both files come in the order of the ids
		c, before := ignored.look(t, text)
		if len(before) == 0 {
			return
		}
		ids := sortedKeys(before)
		group := c.resultOf(ids[r.Intn(len(ids))]).group
		gets := c.gives[group[r.Intn(len(group))]]
		at, more := gets[r.Intn(len(gets))], []string{"a0", "zz"}[r.Intn(2)]

		tree := read(t, text).Tree
		mapOf(mapOf(tree)["secrets"])[more] = map[string]any{"from": "env", "path": at.setting}
		entry := mapOf(mapOf(mapOf(tree)["entries"])[at.entry])
		entry["uses"] = append(slices.Clone(listOf(entry["uses"])), more)
		with := textOfTree(t, tree)
		if formerPlan(with) == nil {
			t.Fatalf("the old parser refuses %s", with)
		}
		added++
		_, after := h.look(t, with)
		where := text + "\n# and the secret " + more + " that asks for " + at.setting + " in " + at.entry
		for _, id := range ids {
			if after[id] == nil {
				w.add(where, "the proposal has no end any more")
				continue
			}
			compared++
			if !sameChain(before[id], after[id]) {
				w.add(fmt.Sprintf("%s\n# %s: %+v, and before %+v", where, id, *after[id], *before[id]), "what comes of the group is another end")
			}
			old, now := besideOf(before[id]), besideOf(after[id])
			switch {
			case old == nil && now == nil:
			case now == nil:
				w.add(where, "what was beside the group is not any more")
			case old != nil && pairOf(*old) == pairOf(*now):
			case pairOf(*now).nameIn != at || pairOf(*now).taker != secretOrigin(more):
				w.add(where, "something else than the one that is added came to be beside the group")
			default:
				moved++
			}
		}
	})
	t.Logf("%d files with one more, %d groups compared, of %d the one more is beside them", added, compared, moved)
	if added < filesOfDecisions/8 || compared < added || moved < filesOfDecisions/8 {
		t.Error("too few to show anything")
	}
	t.Run("the same as without it", w.report)
	h.report(t)
}

// turnedAround writes a file whose secrets have other ids, in the opposite order. Each states the
// name that it has.
func turnedAround(t *testing.T, tree any) (string, map[string]string) {
	t.Helper()
	of := map[string]string{}
	old := sortedKeys(mapOf(mapOf(tree)["secrets"]))
	for i, id := range old {
		of[id] = fmt.Sprintf("k%03d", len(old)-i)
	}
	secrets := map[string]any{}
	for id, s := range mapOf(mapOf(tree)["secrets"]) {
		mapOf(s)["name"] = naming.Secret(id, textOf(mapOf(s)["name"]))
		secrets[of[id]] = s
	}
	mapOf(tree)["secrets"] = secrets
	for _, e := range mapOf(mapOf(tree)["entries"]) {
		var uses []any
		for _, item := range listOf(mapOf(e)["uses"]) {
			if to, is := of[textOf(item)]; is {
				item = to
			}
			uses = append(uses, item)
		}
		if uses != nil {
			mapOf(e)["uses"] = uses
		}
	}
	return textOfTree(t, tree), of
}

// TestDecisionRecountTurnedAround: the ids in the opposite order change which two are named, by the
// rule, and neither the end nor the entry and the name that tell it.
func TestDecisionRecountTurnedAround(t *testing.T) {
	var h recounts
	var w wrongs
	compared := 0
	eachMadeFile(t, func(t *testing.T, _ *rand.Rand, text string) {
		var ignored recounts
		_, before := ignored.look(t, text)
		turned, of := turnedAround(t, read(t, text).Tree)
		_, after := h.look(t, turned)
		for _, id := range sortedKeys(before) {
			a, b := before[id], after[of[id]]
			if b == nil {
				w.add(turned, "the proposal has no end any more")
				continue
			}
			compared++
			if a.end != b.end || (a.end == endsContested || a.end == endsBlocked) && a.at.cell != b.at.cell {
				w.add(turned, "the end is another one")
			}
			if x, y := besideOf(a), besideOf(b); (x == nil) != (y == nil) || x != nil && x.cell != y.cell {
				w.add(turned, "what is beside the group is so for another name")
			}
		}
	})
	t.Logf("%d groups compared", compared)
	if compared < filesOfDecisions/5 {
		t.Error("too few to show anything")
	}
	t.Run("the same as in the other order", w.report)
	h.report(t)
}
