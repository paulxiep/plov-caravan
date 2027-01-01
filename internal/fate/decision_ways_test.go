package fate

import (
	"fmt"
	"math/bits"
	"math/rand"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// What a verdict states is held here against the file in which the changes are made, for files
// in which a source reaches an entry in each way that there is, or would reach it.

// wayTally counts what is met in the files of one way, by the count and not by the verdicts.
type wayTally struct {
	files, groups                                  int
	ends                                           [endsUnsettled + 1]int
	beside, asked, moot                            int
	nothingLeft                                    int // settled groups of which each conflict of the change itself is gone
	stated, unsupported, faulty                    int // positive statements of the verdicts, and verdicts with a fault
	one, none, several, many, openOfOne, settledBy int // sets with both properties
	sets                                           int
	question                                       map[string]map[int]int  // how many changes are in question, by what comes of it
	why                                            [decOpenByLimit + 1]int // the reasons of those that are open
	rounds, parts                                  map[int]int             // groups by their rounds, and by the largest part that goes to and fro for them
}

func (n wayTally) String() string {
	return fmt.Sprintf("%d files, %d groups: %d free, %d ring, %d contested, %d blocked, %d open; beside %d (%d asked for), moot %d (nothing left %d); of the verdicts %d state a pair, %d of them unsupported; %d verdicts with a fault; sets that lead to themselves: one %d (open all the same: counted %d, decided %d), none %d, several %d, not gone through %d; %d sets of changes counted",
		n.files, n.groups, n.ends[endsFree], n.ends[endsInRing], n.ends[endsContested], n.ends[endsBlocked], n.ends[endsUnsettled], n.beside, n.asked, n.moot, n.nothingLeft,
		n.stated, n.unsupported, n.faulty, n.one, n.settledBy, n.openOfOne, n.none, n.several, n.many, n.sets)
}

// heldOutcomes holds the verdicts of files against the deliveries, and those against the count.
type heldOutcomes struct {
	ways                                           map[string]*wayTally
	oracle, offers, claims, missed, decided, apart wrongs
	words, work                                    wrongs
	wordsOwn                                       wrongs         // of the changes that take out a word, what is told against them
	held                                           map[string]int // where another word of several is held than the count has
	another, same                                  bool           // that is so in the file, and it is not so of the change that is looked at
	isWord                                         bool           // the change that is looked at takes out a word
	apartLeast                                     int
}

func newHeldOutcomes() *heldOutcomes {
	return &heldOutcomes{ways: map[string]*wayTally{}, held: map[string]int{}}
}

func (h *heldOutcomes) report(t *testing.T) {
	t.Helper()
	for _, way := range sortedKeys(h.ways) {
		t.Logf("%s: %v", way, *h.ways[way])
		n := h.ways[way]
		t.Logf("%s: open for no set %d, several %d, more than six %d, the round limit %d; groups by the rounds that they take %v, and by the changes of the largest part that goes to and fro for them %v", way, n.why[decOpenForNone], n.why[decOpenForSeveral], n.why[decOpenForMany], n.why[decOpenByLimit], n.rounds, n.parts)
		for _, what := range sortedKeys(h.ways[way].question) {
			t.Logf("%s: in question, and how often, %s: %v", way, what, h.ways[way].question[what])
		}
	}
	for what, text := range h.apart.least {
		t.Logf("no fault, but %s, as in\n%s", what, text)
	}
	t.Run("the deliveries are those of the count", h.oracle.report)
	t.Run("the offers and what is against them", h.offers.report)
	t.Run("what is stated is so", h.claims.report)
	t.Run("nothing is missed", h.missed.report)
	t.Run("the group is the one there is", h.decided.report)
	t.Run("the words are those of the result", h.words.report)
	t.Run("what is told against the change of a word", h.wordsOwn.report)
	t.Run("the work is within its bound", h.work.report)
}

func (h *heldOutcomes) missedOf() *wrongs {
	if h.isWord && !h.same {
		return &wrongs{} // it follows from which word is held
	}
	if h.isWord {
		return &h.wordsOwn
	}
	return &h.missed
}

// inDoubt counts the changes that are in question for a group, where the search does not rest.
func (n *wayTally) inDoubt(hand *handFile, root int, o handOutcome) {
	if o.turns == nil {
		return
	}
	what := "not gone through"
	if groups, through := hand.groupsOf(root); through {
		what = map[bool]string{true: "open", false: "settled"}[o.end == endsUnsettled] + fmt.Sprintf(", %d sets lead to themselves, %d have both properties", len(groups), len(hand.setsOf(root)))
	}
	if n.question[what] == nil {
		n.question[what] = map[int]int{}
	}
	n.question[what][bits.OnesCount64(uint64(o.turns[1]&^o.turns[0]))]++
}

func (h *heldOutcomes) way(name string) *wayTally {
	if h.ways[name] == nil {
		h.ways[name] = &wayTally{question: map[string]map[int]int{}, rounds: map[int]int{}, parts: map[int]int{}}
	}
	return h.ways[name]
}

func hasPair(all map[string]map[string][]origin, p pairAt) bool {
	from := all[p.entry][p.setting]
	return p.taker != p.other && slices.Contains(from, p.taker) && slices.Contains(from, p.other)
}

func cellsOf(all []nameIn) []cell {
	var out []cell
	for _, one := range all {
		out = append(out, cell(one))
	}
	return out
}

// wordTold holds what is told against the change that takes out a word to the file: each conflict that
// it alone brings about, and no other. Where several words have to go for a name, one of them has it told,
// and which one is not held here: told gathers those that are, and open those that have to be somewhere.
func (h *heldOutcomes) wordTold(hand *handFile, change int, of counsel, told, open map[string]bool, where func(string, ...any) string) {
	key := func(at nameIn, taker origin, as standing, via bool, owners []origin) string {
		return fmt.Sprint(at, taker, " stands ", as, ", by another change ", via, ", held by ", owners)
	}
	v, _ := namesHeld(of.verdict)
	have := map[string]bool{}
	if v != nil {
		for _, one := range v.conflicts {
			owners := slices.DeleteFunc(asOrigins(one.owners), func(o origin) bool { return o == origin(one.taker) })
			k := key(nameIn(one.cell), origin(one.taker), one.standing, viaOf(one) != nil, owners)
			have[k], told[k] = true, true
		}
	}
	hint := of.hint()
	more, unread := strings.Contains(hint, moreNames), strings.Contains(hint, decNotExamined)
	all, names := hand.conflictsWith(change, false)
	_, onlyVia := hand.stands(change) // a conflict that needs another change to come about decides, and is told, where no other does
	named := func(c handConflict) bool {
		return entryNamed(hint, c.entry, false) && strings.Contains(hint, namedInHint(c.taker.section, c.taker.id, false)) &&
			slices.ContainsFunc(c.owners, func(o origin) bool { return strings.Contains(hint, namedInHint(o.section, o.id, false)) })
	}
	// Of the names that decide, and are left once all is made that belongs to the change, those that the hint tells
	// and the others.
	left, toldOf := map[nameIn]bool{}, map[nameIn]bool{}
	gone := func(c handConflict) bool {
		return v != nil && v.chain != nil && slices.Contains(mootOf(v.chain), cell(c.nameIn))
	}
	for _, c := range decDeciding(all) {
		if !gone(c) {
			left[c.nameIn] = true
			toldOf[c.nameIn] = toldOf[c.nameIn] || named(c)
		}
	}
	// That there can be more does not say what decides: one pair that does is always told.
	decides, one := 0, false
	for _, c := range decDeciding(all) {
		if v != nil && c.as == v.standing && !gone(c) {
			decides, one = decides+1, one || named(c)
		}
	}
	if decides > 0 && !one {
		h.wordsOwn.add(where("%s", hint), "no pair that decides is told")
	}
	further := 0
	for at := range left {
		if !toldOf[at] {
			further++
		}
	}
	if more && further == 0 {
		h.wordsOwn.add(where("%d names, and all are told\n%s", len(left), hint), "more names are told of than there are")
	}
	if strings.Contains(hint, "each of these names") && len(left) < 2 {
		h.wordsOwn.add(where("%s", hint), "several names are told of, and there is one")
	}
	known := map[string]bool{}
	for i, c := range all {
		k := key(c.nameIn, c.taker, c.as, c.via, originsInOrder(c.owners))
		known[k] = true
		alone := true
		for other := range hand.changes {
			alone = alone && (other == change || !names[i].has(other) || !hand.isWord(other))
		}
		if !alone {
			open[k] = true
			told[k] = told[k] || unread
			continue
		}
		if !have[k] && !unread && !(more && !toldOf[c.nameIn]) {
			h.wordsOwn.add(where("%s\n%s", k, hint), "a conflict of the change of a word is not told, nor that there are more")
		}
		if v != nil && have[k] && c.via == onlyVia && c.as == v.standing && !gone(c) && !named(c) && !unread && !(more && !toldOf[c.nameIn]) {
			h.wordsOwn.add(where("%s\n%s", k, hint), "a conflict of the change of a word is known, and the hint does not name it")
		}
	}
	for k := range have {
		if !known[k] {
			h.wordsOwn.add(where("%s", k), "a conflict is told of the change of a word that the file has not")
		}
	}
}

// look compares all changes of a file. The way that it is counted under can follow from the file.
func (h *heldOutcomes) look(t *testing.T, r *rand.Rand, text string, wayOf func(*handFile) string) *handFile {
	t.Helper()
	s := checked(t, text)
	hand := changesByHand(t, s)
	way := wayOf(hand)
	n := h.way(way)
	n.files++
	all := handSet(1)<<len(hand.changes) - 1
	rounds := 0
	agrees := func(x handSet) {
		if n.sets++; !hand.agrees(x) {
			h.oracle.add(fmt.Sprintf("%s\n# %q: counted %v, worked out %v", text, hand.said(x), hand.counted(x), hand.under(x)), "the deliveries are others")
		}
	}
	agrees(0)
	for range 6 {
		agrees(handSet(r.Uint64()) & all)
	}
	told, open := map[string]bool{}, map[string]bool{} // conflicts of the changes that take out a word
	h.another = false
	for i, c := range hand.changes {
		k := slices.IndexFunc(s.found, func(f finding) bool { return label(f) == c.finding })
		of := s.told[k]
		where := func(what string, args ...any) string {
			return fmt.Sprintf("%s\n# %s, %s: %s", text, way, c.finding, fmt.Sprintf(what, args...))
		}
		against := &h.offers
		h.isWord = hand.isWord(i)
		if h.isWord {
			against = &h.wordsOwn
			h.wordTold(hand, i, of, told, open, where)
		}
		v, reasons := namesHeld(of.verdict)
		as, via := hand.stands(i)
		if shown := hand.shows(s, i); shown != (as == isSafe) || reasons > 1 || (v != nil) != (as != isSafe) {
			if h.isWord {
				h.another = true
				h.held["whether it is offered"]++
				continue
			}
			against.add(where("offers %d, reasons of names %d, and it stands %d", len(of.offers), reasons, as), "whether the offer is shown")
			continue
		}
		if as == isSafe {
			continue
		}
		var have, want []string
		for _, one := range v.conflicts {
			by := viaOf(one)
			have = append(have, fmt.Sprint(nameIn(one.cell), origin(one.taker), one.standing, " ", slices.DeleteFunc(asOrigins(one.owners), func(o origin) bool { return o == origin(one.taker) })))
			if by != nil && *by != (outsideAct{true, one.taker.section, one.taker.id, one.entry}) {
				against.add(where("%+v by %+v", one, *by), "what would bring the taker of a conflict to its entry is another change")
			}
		}
		for _, one := range hand.conflicts(i) {
			want = append(want, fmt.Sprint(one.nameIn, one.taker, one.as, " ", originsInOrder(one.owners)))
		}
		slices.Sort(have)
		slices.Sort(want)
		h.same = slices.Equal(have, want)
		if !h.same && h.isWord {
			h.another = true
			h.held["what is told at it"]++
		} else if !h.same {
			against.add(where("the verdict has %q, and the file %q", have, want), "the conflicts are others")
		}
		vias := 0
		for _, one := range hand.conflicts(i) {
			if one.via {
				vias++
			}
		}
		for _, one := range v.conflicts {
			if viaOf(one) != nil {
				vias--
			}
		}
		if vias != 0 && !h.isWord {
			against.add(where("%d conflicts more need it", vias), "which conflicts need another change to bring the taker")
		}
		if v.standing != as {
			against.add(where("the verdict has %d, and it is %d", v.standing, as), "the standing is another one")
			continue
		}
		if as != needsTogether || via {
			if v.chain != nil {
				against.add(where("%+v", *v.chain), "a change that waits for no other has a group")
			}
			continue
		}
		n.groups++
		o := hand.outcome(i)
		n.ends[o.end]++
		n.why[o.why]++
		rounds = max(rounds, o.rounds)
		h.counted(hand, i, o, n, where)
		n.inDoubt(hand, i, o)
		if o.beside != nil {
			n.beside++
		}
		if len(o.moot) > 0 {
			n.moot++
		}
		if v.chain == nil {
			n.faulty++
			h.missedOf().add(where("%v", o), "a change that needs others has no end")
			continue
		}
		h.definition(hand, i, o, v.chain, n, where)
		if o.end != endsUnsettled {
			agrees(o.group)
			if o.beside != nil {
				agrees(1 << o.beside.change)
				agrees(o.group | 1<<o.beside.change)
			}
		}
		if hand.nothingLeft(i, o) {
			n.nothingLeft++
		}
		h.said(of.hint(), hand, i, o, where)
		if !h.one(hand, s, o, v.chain, n, where) {
			n.faulty++
		}
	}
	for _, k := range sortedKeys(open) {
		if !told[k] {
			h.wordsOwn.add(fmt.Sprintf("%s\n# %s: %s", text, way, k), "no word has the conflict that several of them bring about together")
		}
	}
	h.measured(t, hand, text, rounds)
	return hand
}

// definition holds the search for a group to all sets that there are: a group is one that leads to
// itself, and there has to be no other. Each also has the two properties of a group. A set that has
// these and does not lead to itself is one whose changes are needed for each other only.
func (h *heldOutcomes) definition(hand *handFile, root int, o handOutcome, v *chain, n *wayTally, where func(string, ...any) string) {
	if o.end != endsUnsettled && (!hand.isClosed(o.group) || !hand.isSupported(root, o.group)) {
		h.oracle.add(where("%q", hand.said(o.group)), "the group that is searched for is not closed or not supported")
	}
	if o.why == decOpenByLimit {
		return // nothing is known of the sets then
	}
	groups, through := hand.groupsOf(root)
	if !through {
		n.many++
		return
	}
	if o.end == endsUnsettled && len(groups) == 0 {
		for _, x := range hand.setsOf(root) {
			if h.apart.count == nil || len(where("")) < h.apartLeast {
				h.apartLeast, h.apart = len(where("")), wrongs{}
			}
			h.apart.add(where("%q", hand.said(x)), "a set has both properties and does not lead to itself")
		}
	}
	switch {
	case o.end != endsUnsettled && (len(groups) != 1 || groups[0] != o.group):
		h.oracle.add(where("%q, and there are %d", hand.said(o.group), len(groups)), "the group that is found is not the one there is")
	case o.end == endsUnsettled && len(groups) == 1 && bits.OnesCount64(uint64(o.turns[1]&^o.turns[0])) <= triedAmongAtMost:
		h.oracle.add(where("%q", hand.said(groups[0])), "one set is a group, and it is not found")
	}
	switch {
	case len(groups) == 1:
		if n.one++; o.end == endsUnsettled {
			n.settledBy++
		}
		if v.end == endsUnsettled {
			n.openOfOne++
		}
	case len(groups) == 0:
		n.none++
	default:
		n.several++
	}
	if len(groups) != 1 && v.end != endsUnsettled {
		h.decided.add(where("%+v", *v), "no set is a group or several are, and an end is stated")
	}
}

// one takes what a verdict states of a group word for word, and looks then for what it leaves out.
func (h *heldOutcomes) one(hand *handFile, s step, o handOutcome, v *chain, n *wayTally, where func(string, ...any) string) bool {
	good := true
	bad := func(to *wrongs, what string, is any) {
		good = false
		to.add(where("%v; group %q: %v", is, hand.said(o.group), o), "%s", what)
	}
	beside := besideOf(v)
	if o.end == endsUnsettled {
		if v.end != endsUnsettled {
			bad(&h.missed, "that the group is not settled is not stated", v.end)
			return false
		}
		if beside != nil || len(mootOf(v)) > 0 {
			bad(&h.claims, "something more is stated of a group that is not settled", *v)
		}
		if v.at.cell != (cell{}) {
			bad(&h.claims, "a name is stated of a group that is not settled", pairOf(v.at))
		}
		if why := openWhyOf(v); why != o.why {
			bad(&h.missed, "why the group is not settled", why)
		}
		if took := roundsOf(v); took != o.rounds {
			bad(&h.missed, "how many rounds it took", took)
		}
		return good
	}
	if v.end == endsUnsettled {
		bad(&h.missed, "a group that is settled is stated not to be", v.end)
		return false
	}
	if why := openWhyOf(v); why != 0 {
		bad(&h.claims, "a reason not to be settled is stated of a group that is", why)
	}
	if took := roundsOf(v); took != o.rounds {
		bad(&h.missed, "how many rounds it took", took)
	}
	if o.beside != nil && hand.shows(s, o.beside.change) {
		n.asked++
	}

	now, then := hand.counted(0), hand.counted(o.group)
	if v.end == endsContested || v.end == endsBlocked {
		n.stated++
		p, is := pairOf(v.at), true
		if !hasPair(then, p) || hasPair(now, p) {
			is = false
			bad(&h.claims, fmt.Sprintf("the two of an end (%d) do not both give the name once the group is made, or do so now", v.end), p)
		}
		if holds := slices.Contains(now[p.entry][p.setting], p.other); holds != (v.end == endsBlocked) {
			is = false
			bad(&h.claims, fmt.Sprintf("the end is %d, and that the other one has the name now is %t", v.end, holds), p)
		}
		if !is {
			n.unsupported++
		}
	}
	if beside != nil {
		p, by, is := pairOf(*beside), besideWith(v), false
		for q, c := range hand.changes {
			does := outsideAct{len(c.brings) > 0, p.taker.section, p.taker.id, ""}
			if does.brings {
				does.entry = p.entry
			}
			if o.group.has(q) || by != (outsideAct{}) && by != does {
				continue
			}
			is = is || hasPair(hand.counted(o.group|1<<q), p) && !hasPair(then, p) && !hasPair(hand.counted(1<<q), p) && !slices.Contains(then[p.entry][p.setting], p.taker)
		}
		if !is {
			bad(&h.claims, "the pair beside the group does not come of it with one change more, or comes without", fmt.Sprintf("%v by %+v", p, by))
		}
	}

	switch {
	case v.end != o.end:
		bad(&h.missed, fmt.Sprintf("the end is %d, and it is counted as %d", v.end, o.end), v.end)
	case (o.end == endsBlocked || o.end == endsContested) && pairOf(v.at) != o.at:
		bad(&h.missed, "the end is not told by the first entry, name and two sources", pairOf(v.at))
	}
	switch {
	case beside == nil && o.beside != nil:
		bad(&h.missed, "a pair beside the group is not seen", nil)
	case beside != nil && o.beside == nil:
		bad(&h.missed, "there is no pair beside the group", pairOf(*beside))
	case beside != nil:
		if pairOf(*beside) != o.beside.pairAt {
			bad(&h.missed, "the pair beside the group is not the first one", pairOf(*beside))
			break
		}
		if want := map[bool]standing{true: hasFixedOwner, false: isContested}[o.beside.fixed]; beside.standing != want {
			bad(&h.missed, "whether the other one of the pair beside the group keeps the name", beside.standing)
		}
		if by := besideWith(v); by != o.beside.with {
			bad(&h.missed, "what the change beside the group does", by)
		} else if detail := besideDetail(v); detail != o.beside.taker.detail {
			bad(&h.missed, "the detail of what the change beside the group does", detail)
		}
		if as, _ := hand.stands(o.beside.change); besideAsked(v) != (as == isSafe) {
			bad(&h.missed, "whether another finding asks for the change beside the group", besideAsked(v))
		}
	}
	if !slices.Equal(mootOf(v), cellsOf(o.moot)) {
		bad(h.missedOf(), "the names that the group gives to nothing are others", mootOf(v))
	}
	return good
}

// lacksAtFirst is the first secret of a file of the family that the entry api does not use, and what
// api uses.
func lacksAtFirst(text string) (id, uses string) {
	_, rest, _ := strings.Cut(text, "  api: {uses: [")
	uses, _, _ = strings.Cut(rest, "]")
	for _, id := range []string{"a", "b", "c", "d", "e", "f"} {
		if strings.Contains(text, "\n  "+id+": {from: env") && !slices.Contains(strings.Split(uses, ", "), id) {
			return id, uses
		}
	}
	return "", uses
}

// asQueue makes a queue of a secret, which has the same name and keeps it.
func asQueue(text, id string) string {
	from := strings.Index(text, "\n  "+id+": {from: env") + 1
	line, _, _ := strings.Cut(text[from:], "\n")
	name := strings.ToUpper(id)
	if _, stated, there := strings.Cut(line, "name: "); there {
		name = strings.FieldsFunc(stated, func(r rune) bool { return r == ',' || r == '}' })[0]
	}
	return strings.Replace(text, line+"\n", "", 1) + "resources: {" + id + ": {type: queue, settings: {url: " + name + "}}}\n"
}

const wayToAPI = "seams: {%s: {impl: x, path: p, uses: [%s]}}\n"

// waysToAPI change a file of the family so that a secret, or a queue in its place, reaches the
// entry api in one way.
var waysToAPI = []struct {
	name string
	make func(r *rand.Rand, text, id, uses string) string
}{
	{"not at all", func(_ *rand.Rand, text, _, _ string) string { return text }},
	{"in uses", func(_ *rand.Rand, text, id, uses string) string {
		return apiGets(text, uses, "uses: ["+with1(uses, id)+"]")
	}},
	{"by a trigger", func(_ *rand.Rand, text, id, uses string) string {
		return asQueue(apiGets(text, uses, "uses: ["+uses+"], triggers: [{queue: {from: "+id+"}}]"), id)
	}},
	{"by a wagon", func(_ *rand.Rand, text, id, _ string) string { return text + fmt.Sprintf(wayToAPI, "W", id) }},
	{"by two ways", func(r *rand.Rand, text, id, uses string) string {
		wagon := fmt.Sprintf(wayToAPI, "W", id)
		switch r.Intn(3) {
		case 0:
			return asQueue(apiGets(text, uses, "uses: ["+with1(uses, id)+"], triggers: [{queue: {from: "+id+"}}]"), id)
		case 1:
			return asQueue(apiGets(text, uses, "uses: ["+uses+"], triggers: [{queue: {from: "+id+"}}]"), id) + wagon
		}
		return text + strings.Replace(wagon, "}}\n", "}, V: {impl: x, path: p, uses: ["+id+"]}}\n", 1)
	}},
}

func with1(uses, id string) string { return strings.TrimSuffix(id+", "+uses, ", ") }

func apiGets(text, uses, instead string) string {
	return strings.Replace(text, "uses: ["+uses+"]", instead, 1)
}

// wagonsShown tells the files with a wagon apart by whether what it asks for is shown.
func wagonsShown(name string) func(*handFile) string {
	return func(h *handFile) string {
		for i, c := range h.changes {
			if len(c.brings) > 0 && name == "by a wagon" {
				if as, _ := h.stands(i); as == isSafe {
					return name + " whose offer is shown"
				}
				return name + " whose offer is withheld"
			}
		}
		return name
	}
}

// TestDecisionInEveryWay: whatever way a source has to an entry, or would have, what is stated of a
// group is what the editor and a count come to, and nothing of it is left out.
func TestDecisionInEveryWay(t *testing.T) {
	for _, way := range waysToAPI {
		t.Run(way.name, func(t *testing.T) {
			t.Parallel()
			r, other, h := rand.New(rand.NewSource(83)), rand.New(rand.NewSource(84)), newHeldOutcomes()
			accepted, refused := 0, 0
			for range filesOfDecisions {
				text := familyFile(r)
				id, uses := lacksAtFirst(text)
				if id == "" {
					continue
				}
				text = way.make(other, strings.Replace(text, "  api: {uses: [", "  api: {path: p, uses: [", 1), id, uses)
				if formerPlan(text) == nil {
					refused++
					continue
				}
				accepted++
				h.look(t, other, text, wagonsShown(way.name))
			}
			t.Logf("the old parser accepts %d files, and refuses %d", accepted, refused)
			h.report(t)
			if accepted < filesOfDecisions/3 {
				t.Error("too few to show anything")
			}
		})
	}
}

// wagonFile makes a file with few names, in which wagons bring several things that are asked to
// take other names themselves. Two caches can be among the things: each has a name of its own now,
// and is to get back the one that both had.
func wagonFile(r *rand.Rand) string {
	names := []string{"P", "Q", "R", "S", "T", "U"}[:3+r.Intn(4)]
	ids := []string{"a", "b", "c", "d", "e", "f", "g"}[:4+r.Intn(4)]
	entries := []string{"api", "cron", "job", "mail", "web"}[:2+r.Intn(4)]
	caches := r.Intn(3) == 0
	if caches {
		names = append(names, "REDIS_URL", "X1_URL")
	}
	some := func(of []string, chance int) (out []string) {
		for _, one := range of {
			if r.Intn(100) < chance {
				out = append(out, one)
			}
		}
		return out
	}
	var b strings.Builder
	b.WriteString("name: s\nentries:\n")
	for i, entry := range entries {
		uses := some(ids, 40)
		if caches && (i < 2 || r.Intn(3) == 0) { // no entry gets both
			uses = append(uses, []string{"x1", "x2"}[i%2])
		}
		fmt.Fprintf(&b, "  %s: {uses: [%s]}\n", entry, strings.Join(uses, ", "))
	}
	b.WriteString("secrets:\n")
	for _, id := range ids {
		fmt.Fprintf(&b, "  %s: {from: env, name: %s", id, names[r.Intn(len(names))])
		if r.Intn(6) > 0 {
			fmt.Fprintf(&b, ", path: %s", names[r.Intn(len(names))])
		}
		b.WriteString("}\n")
	}
	if caches {
		b.WriteString("resources: {x1: {type: cache}, x2: {type: cache}}\n")
	}
	b.WriteString("seams:\n")
	for i := range 1 + r.Intn(3) {
		at := r.Intn(len(entries))
		uses := some(ids, 45)
		if caches && r.Intn(2) == 0 {
			uses = append(uses, []string{"x1", "x2"}[at%2])
		}
		fmt.Fprintf(&b, "  %s: {impl: x, provider: %s, uses: [%s]}\n", []string{"W", "V", "U"}[i], entries[at], strings.Join(uses, ", "))
	}
	return b.String() + placedAlike(entries)
}

// TestDecisionOfWagons: the same for files in which what a wagon brings is asked to take another
// name, so that a reason for a change can go with another change.
func TestDecisionOfWagons(t *testing.T) {
	const parts = 4
	for part := range parts {
		t.Run(fmt.Sprintf("part %d", part+1), func(t *testing.T) {
			t.Parallel()
			r, h, accepted := rand.New(rand.NewSource(int64(101+part))), newHeldOutcomes(), 0
			for range filesOfDecisions / parts {
				text := wagonFile(r)
				if formerPlan(text) == nil {
					continue
				}
				accepted++
				h.look(t, r, text, func(*handFile) string { return "wagons" })
			}
			n := h.way("wagons")
			t.Logf("the old parser accepts %d of %d files", accepted, filesOfDecisions/parts)
			h.report(t)
			if accepted < filesOfDecisions/parts/2 || filesOfDecisions > 1000 && (n.groups < accepted/2 || n.moot == 0 || n.beside == 0) {
				t.Error("too few to show anything")
			}
		})
	}
}

// counted holds the two bounds that come of the rounds to the search over the whole file.
func (h *heldOutcomes) counted(hand *handFile, root int, o handOutcome, n *wayTally, where func(string, ...any) string) {
	b := hand.byParts().bounds(root, 0)
	n.rounds[b.rounds]++
	if b.largest > 0 {
		n.parts[b.largest]++
	}
	var low, high handSet
	for i := range hand.changes {
		if b.low[i] {
			low |= 1 << i
		}
		if b.high[i] {
			high |= 1 << i
		}
	}
	if least, most := hand.steps(root); low != least || high != most {
		h.oracle.add(where("by parts %q and %q, and over all %q and %q", hand.said(low), hand.said(high), hand.said(least), hand.said(most)), "the bounds that are worked out by parts are others")
	}
	if !hand.byParts().waits(root) {
		h.oracle.add(where("it has a group"), "a finding is counted as one that waits for nothing")
	}
	if b.cut || o.rounds > b.rounds {
		h.oracle.add(where("%d and %d rounds", o.rounds, b.rounds), "a count of rounds without a limit is cut off")
	}
}

// decOpenClause is all that a hint may say of a group that is not settled, after the conflicts.
const decOpenClause = "; Caravan could not determine which changes belong together, so decide which of these bindings keeps the name, then check the definition again"

// decOpenWrong says what a hint has that needs a group, or lacks of what it is to say without one. Each
// conflict that it tells ends with what the entry gets now, and behind the last one stands the one
// sentence of advice, or first one of the two phrases that there is more.
func decOpenWrong(hint string) (wrong []string) {
	conflicts, rest, told := strings.Cut(hint, decOpenClause)
	if n := strings.Count(hint, decOpenClause); n != 1 {
		wrong = append(wrong, fmt.Sprintf("%d times that the changes could not be determined", n))
	}
	if told {
		bare := strings.TrimSuffix(conflicts, moreNames)
		if bare == conflicts { // one of the two, and not both
			bare = strings.TrimSuffix(conflicts, decToldLess)
		}
		for _, one := range strings.Split(bare, besidesThat) {
			if !strings.HasSuffix(one, " now") {
				wrong = append(wrong, "a conflict does not end at \"now\"")
				break
			}
		}
	}
	if rest != "" && (!strings.HasPrefix(rest, "; ") || strings.Contains(rest, " gets ") || strings.Contains(rest, "decide which of")) { // what the row says of itself can follow
		wrong = append(wrong, "more follows on the advice")
	}
	for _, words := range []string{inOneGo, "changed together", "not settled", toldNotEnough, toldNotKnown, "which is to get another name itself", "which are to get other names themselves", "takes the need for it away",
		"decide which of them", "the code reads", " as well, "} {
		if strings.Contains(hint, words) {
			wrong = append(wrong, fmt.Sprintf("it says %q", words))
		}
	}
	if besideStarts.MatchString(hint) {
		wrong = append(wrong, "it tells what is beside a group")
	}
	return wrong
}

// nothingLeft says whether each conflict that a change waits for is gone once its group is made: no
// name has to be changed together with another one then.
func (h *handFile) nothingLeft(change int, o handOutcome) bool {
	return o.end != endsUnsettled && !slices.ContainsFunc(h.conflicts(change), func(c handConflict) bool {
		return c.as == needsTogether && !c.via && !slices.Contains(o.moot, c.nameIn)
	})
}

// decCondition is how a hint begins to tell what is beside a group, whatever stands before it.
var decCondition = regexp.MustCompile(`\bif (the (?:secret|resource) "[^"]*") (gets another name|comes to use "oss-local" through a change of composition|is added to "uses" of the entry "[^"]*")`)

// decNothingLeftWrong says in what a hint tells of a conflict that is gone, or does not tell what is
// beside a group of which nothing is left to tell.
func decNothingLeftWrong(hint string, change handChange, o handOutcome) (wrong []string) {
	outside, at := hint, decCondition.FindAllStringSubmatchIndex(hint, -1)
	switch {
	case o.beside == nil && len(at) > 0:
		wrong = append(wrong, "it tells what is beside the group, and there is nothing")
	case o.beside != nil && len(at) != 1:
		wrong = append(wrong, fmt.Sprintf("%d times it tells what is beside the group", len(at)))
	case o.beside != nil:
		clause, after, _ := strings.Cut(hint[at[0][0]:], "; ")
		outside = hint[:at[0][0]] + after
		who, does := o.beside.told()
		if hint[at[0][2]:at[0][3]] != who || hint[at[0][4]:at[0][5]] != does {
			wrong = append(wrong, "what the other change does is not told")
		}
		if !entryNamed(clause, o.beside.entry, false) || !strings.Contains(clause, namedInHint(o.beside.taker.section, o.beside.taker.id, false)) || !strings.Contains(clause, namedInHint(o.beside.other.section, o.beside.other.id, false)) {
			wrong = append(wrong, "the entry and the two that meet there are not named beside the group")
		}
	}
	for _, words := range []string{inOneGo, "could not determine"} {
		if strings.Contains(hint, words) {
			wrong = append(wrong, fmt.Sprintf("it says %q", words))
		}
	}
	for _, words := range []string{hasAnOwner, "would give it", "another name itself", "other names themselves"} {
		if strings.Contains(outside, words) {
			wrong = append(wrong, fmt.Sprintf("it tells a conflict that is gone, with %q", words))
		}
	}
	// A wagon has an entry to name anyway, and so has an end at which two others meet.
	if len(change.brings) == 0 && (o.end == endsFree || o.end == endsInRing) && slices.ContainsFunc(o.moot, func(c nameIn) bool { return entryNamed(outside, c.entry, false) }) {
		wrong = append(wrong, "it names the entry of a conflict that is gone")
	}
	return wrong
}

// said holds a hint to the kind of result that it tells of.
func (h *heldOutcomes) said(hint string, hand *handFile, change int, o handOutcome, where func(string, ...any) string) {
	switch {
	case o.end == endsUnsettled:
		for _, wrong := range decOpenWrong(hint) {
			h.words.add(where("%s", hint), "of a group that is not settled %s", wrong)
		}
	case hand.nothingLeft(change, o):
		for _, wrong := range decNothingLeftWrong(hint, hand.changes[change], o) {
			h.words.add(where("%s", hint), "of a group with no conflict left %s", wrong)
		}
	case strings.Contains(hint, "could not determine") || !strings.Contains(hint, inOneGo):
		h.words.add(where("%s", hint), "a group that is settled is not told as one")
	case o.beside != nil:
		if start := besideStarts.FindStringSubmatch(hint); start != nil {
			if who, does := o.beside.told(); start[1] != who || start[2] != does {
				h.words.add(where("%s", hint), "what the change beside a group does is another thing")
			}
		}
	}
}

// measured holds the work for the groups of a file to the bound that the product states for it.
func (h *heldOutcomes) measured(t *testing.T, hand *handFile, text string, rounds int) {
	t.Helper()
	m := groupMeasureOf(t, text, 0)
	// What is read from a file of any size is the same as what the editor and the format say of a small one.
	if one, read := hand.byParts(), decOfTree(t, hand.tree); !strings.Contains(text, "type: cache") && !strings.Contains(text, "type: bucket") {
		of := func(f *decFile) (out []string) {
			nodes, deps := f.size()
			for i, pointer := range f.changes {
				b := f.bounds(i, 0)
				out = append(out, fmt.Sprint(pointer, f.waits(i), b.rounds, b.largest))
			}
			slices.Sort(out)
			return append(out, fmt.Sprint(nodes, deps))
		}
		if a, b := of(one), of(read); !slices.Equal(a, b) {
			h.oracle.add(fmt.Sprintf("%s\n# %q and %q", text, a, b), "a file is read in two ways, and they differ")
		}
	}
	for _, wrong := range decMeasureWrong(m, hand.byParts(), rounds) {
		if wrong == decNotThoseThatWait && h.another {
			continue // it follows from which word is held
		}
		h.work.add(fmt.Sprintf("%s\n# %+v, and the most rounds are %d", text, m, rounds), "%s", wrong)
	}
}
