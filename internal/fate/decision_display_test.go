package fate

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// How many examples a hint has room for, and where the one that decides stands among them,
// changes nothing of what the author learns.

// tailOfBinding is the end of one of the bindings that hold the name which "start" is to get.
type tailOfBinding uint8

const (
	tailFree      tailOfBinding = iota // its next name is free
	tailKept                           // something keeps it
	tailContested                      // another one that "start" waits for would take it too
	tailInRing                         // it is the name that "start" has now
	tailUnread                         // an entry that would get it has something that cannot be read
	tailAsked                          // a secret that "start" does not wait for would take it too
)

// layoutOfBindings is a way to spread the bindings over entries.
type layoutOfBindings struct {
	name string
	// text is a file with n bindings, "b01" and on, of which some do not end free.
	text func(n int, ends map[int]tailOfBinding) string
}

// placedAlike places all entries on one target.
func placedAlike(entries []string) string {
	return "targets: {dev: {runtime: docker-compose, entries: {" + strings.Join(entries, ": container, ") + ": container}}}\n"
}

// bindingsSpread writes a file in which the binding i is used by the entry that entryOf gives.
func bindingsSpread(n int, ends map[int]tailOfBinding, entryOf func(int) string) string {
	uses, order := map[string][]string{}, []string{}
	use := func(entry string, ids ...string) {
		if uses[entry] == nil {
			order = append(order, entry)
		}
		uses[entry] = append(uses[entry], ids...)
	}
	secrets, resources := "secrets:\n  start: {from: env, path: HELD}\n", ""
	for i := 1; i <= n; i++ {
		entry, id, next := entryOf(i), fmt.Sprintf("b%02d", i), fmt.Sprintf("NEXT%02d", i)
		if uses[entry] == nil {
			use(entry, "start")
		}
		use(entry, id)
		switch ends[i] {
		case tailKept:
			use(entry, "fixed"+id)
			secrets += fmt.Sprintf("  fixed%s: {from: env, name: %s}\n", id, next)
		case tailContested:
			// "start" waits for the first of two more in an entry of their own, and that one for the
			// second, which is to get the next name as well.
			use("t"+id, "start", "turn"+id, "twin"+id)
			use(entry, "twin"+id)
			secrets += fmt.Sprintf("  turn%s: {from: env, name: HELD, path: TWIN%02d}\n  twin%s: {from: env, name: TWIN%02d, path: %s}\n", id, i, id, i, next)
		case tailAsked:
			use(entry, "rival"+id)
			secrets += fmt.Sprintf("  rival%s: {from: env, path: %s}\n", id, next)
		case tailInRing:
			next = "START"
		case tailUnread:
			use("w"+id, id, "odd")
			resources = "resources: {odd: {type: cache, settings: 5}}\n"
		}
		secrets += fmt.Sprintf("  %s: {from: env, name: HELD, path: %s}\n", id, next)
	}
	text := "name: s\nentries:\n"
	for _, entry := range order {
		text += "  " + entry + ": {uses: [" + strings.Join(uses[entry], ", ") + "]}\n"
	}
	return text + secrets + resources + placedAlike(order)
}

var layouts = []layoutOfBindings{
	{"an entry for each", func(n int, ends map[int]tailOfBinding) string {
		return bindingsSpread(n, ends, func(i int) string { return fmt.Sprintf("e%02d", i) })
	}},
	{"one entry for all", func(n int, ends map[int]tailOfBinding) string {
		return bindingsSpread(n, ends, func(int) string { return "api" })
	}},
	{"three entries in turn", func(n int, ends map[int]tailOfBinding) string {
		return bindingsSpread(n, ends, func(i int) string { return []string{"api", "job", "web"}[i%3] })
	}},
}

// placesAmong are the places that are looked at among n: the first ones, the middle, those around
// the third and the tenth, and the last.
func placesAmong(n int) []int {
	var out []int
	for _, at := range []int{1, 2, 3, 4, (n + 1) / 2, 10, 11, n} {
		if at <= n && !slices.Contains(out, at) {
			out = append(out, at)
		}
	}
	slices.Sort(out)
	return out
}

var numbersOfBindings = []int{1, 2, 3, 4, 5, 10, 11, 12}

// bothHintsOf gives the hint for the path of a secret in a file without a version, and in the same
// file with one, where the ids are withheld.
func bothHintsOf(t *testing.T, text, id string) (plain, withheld string) {
	t.Helper()
	if formerPlan(text) == nil {
		t.Fatalf("the old parser refuses\n%s", text)
	}
	c := told(t, checked(t, text), pathOf(id))
	if len(c.offers) > 0 && strings.Contains(c.hint(), "HELD") {
		t.Error("a hint has a value of the file")
	}
	return c.hint(), hintOf(t, text, "/secrets/"+id+"/path")
}

// faultTally counts what is wrong and shows one case of each, so that a fault which many files have
// is read once.
type faultTally struct {
	files int
	count map[string]int
	least map[string]string
}

func (a *faultTally) add(what, where string) {
	if a.count == nil {
		a.count, a.least = map[string]int{}, map[string]string{}
	}
	if a.count[what]++; a.count[what] == 1 {
		a.least[what] = where
	}
}

func (a *faultTally) report(t *testing.T) {
	t.Helper()
	t.Logf("%d files", a.files)
	for _, what := range sortedKeys(a.count) {
		t.Errorf("%s: in %d of %d, the first is %s", what, a.count[what], a.files, a.least[what])
	}
	if a.files == 0 {
		t.Error("no file was looked at")
	}
}

// sayTheSame holds what a file says of one secret against the enumeration, with the ids and
// without.
func sayTheSame(t *testing.T, a, hidden *faultTally, name, text, id string, e modelled) {
	t.Helper()
	tree := read(t, text).Tree
	plain, withheld := bothHintsOf(t, text, id)
	a.files++
	hidden.files++
	for _, c := range []struct {
		to     *faultTally
		hint   string
		hidden bool
	}{{a, plain, false}, {hidden, withheld, true}} {
		for _, wrong := range toldWrong(c.hint, e, c.hidden) {
			c.to.add(wrong, name+": "+shortened(c.hint))
		}
		if values := valuesTold(tree, c.hint, c.hidden); len(values) > 0 {
			c.to.add("a hint has what it may not show", fmt.Sprintf("%s: %q: %s", name, values, shortened(c.hint)))
		}
	}
}

// eachPlace runs a test over the layouts, the numbers of bindings and the place of one of them
// that ends as asked.
func eachPlace(t *testing.T, end tailOfBinding, expect func(tree any) modelled) {
	for _, l := range layouts {
		var plain, hidden faultTally
		for _, n := range numbersOfBindings {
			for _, at := range placesAmong(n) {
				text := l.text(n, map[int]tailOfBinding{at: end})
				sayTheSame(t, &plain, &hidden, fmt.Sprintf("%d bindings, number %d", n, at), text, "start", expect(read(t, text).Tree))
			}
		}
		t.Run(l.name, plain.report)
		t.Run(l.name+", the ids withheld", hidden.report)
	}
}

// expecting takes the word of the enumeration for "start", which must come to one end.
func expecting(t *testing.T, end modelEnding) func(tree any) modelled {
	return func(tree any) modelled {
		t.Helper()
		e := decideAll(t, tree)["start"]
		if e.standing != modelTogether || e.end != end {
			t.Fatalf("the enumeration says %v of %s", e, textOfTree(t, tree))
		}
		return e
	}
}

// TestDecisionOfABlockedEnd: one of the bindings has nowhere to go, wherever it stands.
func TestDecisionOfABlockedEnd(t *testing.T) { eachPlace(t, tailKept, expecting(t, modelEndsBlocked)) }

// TestDecisionOfAContestedEnd: two of those that change together would take one name.
func TestDecisionOfAContestedEnd(t *testing.T) {
	eachPlace(t, tailContested, expecting(t, modelEndsContested))
}

// TestDecisionOfAnAskedEnd: it is enough to change them together, and a secret that is none of them
// asks for the next name of one of the bindings.
func TestDecisionOfAnAskedEnd(t *testing.T) {
	eachPlace(t, tailAsked, func(tree any) modelled {
		e := expecting(t, modelEndsEnough)(tree)
		if e.beside == nil || !strings.HasPrefix(e.beside.taker, "rival") {
			t.Fatalf("the enumeration has %v beside it", e.beside)
		}
		return e
	})
}

// TestDecisionOfAFreeEnd and of a ring: to change all together is enough, and no hint denies it.
func TestDecisionOfAFreeEnd(t *testing.T) { eachPlace(t, tailFree, expecting(t, modelEndsEnough)) }

func TestDecisionOfARing(t *testing.T) { eachPlace(t, tailInRing, expecting(t, modelEndsInRing)) }

// TestDecisionOfAnUnreadEnd: an entry of one of the bindings has something whose names cannot
// be read, so no one can say whether it is enough. The enumeration has no such files, and what
// is asked for is written here.
func TestDecisionOfAnUnreadEnd(t *testing.T) {
	for _, l := range layouts {
		for _, hidden := range []bool{false, true} {
			a := faultTally{}
			for _, n := range numbersOfBindings {
				for _, at := range placesAmong(n) {
					hint, withheld := bothHintsOf(t, l.text(n, map[int]tailOfBinding{at: tailUnread}), "start")
					cause := namedInHint("resources", "odd", hidden) + " " + unreadHint
					if hidden {
						hint = withheld
					}
					a.files++
					where := fmt.Sprintf("%d bindings, number %d: %s", n, at, shortened(hint))
					before, _, together := strings.Cut(hint, inOneGo)
					switch {
					case !together:
						a.add("that the names have to be changed together is not told", where)
					case strings.Contains(hint, toldNotEnough):
						a.add("it is told not to be enough, which is not known", where)
					case !strings.Contains(hint, toldNotKnown):
						a.add("that it is not known to be enough is not told", where)
					case !strings.Contains(hint, cause):
						a.add("what cannot be read is not told", where)
					case !strings.Contains(before, toldIsNotKnown) || !strings.Contains(before, cause):
						a.add(onlyWords+"what is not known is not told before the examples", where)
					}
				}
			}
			t.Run(l.name+map[bool]string{false: "", true: ", the ids withheld"}[hidden], a.report)
		}
	}
}

// TestDecisionOfSeveralEnds: what is known to block it goes before a name that two would take,
// and that before an end that is free or a ring, in whichever order they stand.
func TestDecisionOfSeveralEnds(t *testing.T) {
	for _, l := range layouts {
		var plain, hidden faultTally
		for _, c := range []struct {
			name string
			ends map[int]tailOfBinding
			want modelEnding
		}{
			{"kept behind contested", map[int]tailOfBinding{1: tailContested, 5: tailKept}, modelEndsBlocked},
			{"kept before contested", map[int]tailOfBinding{1: tailKept, 5: tailContested}, modelEndsBlocked},
			{"kept behind four contested", map[int]tailOfBinding{1: tailContested, 2: tailContested, 3: tailContested, 4: tailContested, 12: tailKept}, modelEndsBlocked},
			{"kept behind a ring", map[int]tailOfBinding{1: tailInRing, 5: tailKept}, modelEndsBlocked},
			{"kept behind what is unread", map[int]tailOfBinding{1: tailUnread, 12: tailKept}, modelEndsBlocked},
			{"two that are kept", map[int]tailOfBinding{4: tailKept, 11: tailKept}, modelEndsBlocked},
			{"contested behind a ring", map[int]tailOfBinding{1: tailInRing, 12: tailContested}, modelEndsContested},
			{"a ring behind those that are free", map[int]tailOfBinding{12: tailInRing}, modelEndsInRing},
			{"kept behind asked", map[int]tailOfBinding{1: tailAsked, 5: tailKept}, modelEndsBlocked},
			{"contested behind asked", map[int]tailOfBinding{1: tailAsked, 12: tailContested}, modelEndsContested},
			{"contested before asked", map[int]tailOfBinding{1: tailContested, 12: tailAsked}, modelEndsContested},
			{"asked behind a ring", map[int]tailOfBinding{1: tailInRing, 12: tailAsked}, modelEndsInRing},
		} {
			text := l.text(12, c.ends)
			sayTheSame(t, &plain, &hidden, c.name, text, "start", expecting(t, c.want)(read(t, text).Tree))
		}
		t.Run(l.name, plain.report)
		t.Run(l.name+", the ids withheld", hidden.report)
	}
}

// chainOf is a file of secrets that each would get the name of the next one, and what the last
// of them meets.
func chainOf(links int, end tailOfBinding) string {
	secrets, uses, next := "secrets:\n", []string{}, map[tailOfBinding]string{tailKept: "TAKEN", tailFree: "UNUSED", tailInRing: "START", tailContested: "TAKEN", tailAsked: "TAKEN"}[end]
	for i := range links {
		id, to := fmt.Sprintf("k%02d", i), fmt.Sprintf("K%02d", i+1)
		if i == 0 {
			id = "start"
		}
		if i == links-1 {
			to = next
		}
		secrets, uses = secrets+fmt.Sprintf("  %s: {from: env, path: %s}\n", id, to), append(uses, id)
	}
	switch end {
	case tailKept:
		secrets, uses = secrets+"  last: {from: env, name: TAKEN}\n", append(uses, "last")
	case tailAsked:
		secrets, uses = secrets+"  last: {from: env, path: TAKEN}\n", append(uses, "last")
	case tailContested:
		// "start" waits for the first of two more in another entry, and that one for the second.
		secrets += "  turn: {from: env, name: K01, path: TWIN}\n  twin: {from: env, name: TWIN, path: TAKEN}\n"
		return "name: s\nentries: {api: {uses: [" + strings.Join(append(uses, "twin"), ", ") + "]}, web: {uses: [start, turn, twin]}}\n" + secrets + placedAlike([]string{"api", "web"})
	}
	return "name: s\nentries: {api: {uses: [" + strings.Join(uses, ", ") + "]}}\n" + secrets + placedAlike([]string{"api"})
}

// TestDecisionAtTheEndOfAChain: the binding that decides can be as far away as it likes.
func TestDecisionAtTheEndOfAChain(t *testing.T) {
	for _, c := range []struct {
		name string
		end  tailOfBinding
		want modelEnding
	}{{"kept", tailKept, modelEndsBlocked}, {"contested", tailContested, modelEndsContested}, {"asked", tailAsked, modelEndsEnough}, {"free", tailFree, modelEndsEnough}, {"a ring", tailInRing, modelEndsInRing}} {
		var plain, hidden faultTally
		for _, links := range []int{2, 3, 4, 10, 11, 12, 13, 40} {
			text := chainOf(links, c.end)
			sayTheSame(t, &plain, &hidden, fmt.Sprintf("%d links", links), text, "start", expecting(t, c.want)(read(t, text).Tree))
		}
		t.Run(c.name, plain.report)
		t.Run(c.name+", the ids withheld", hidden.report)
	}
}

// TestDecisionOfAFixedOwner: what keeps a name is named as its owner, however many others are
// to give it up, and wherever it stands among them.
func TestDecisionOfAFixedOwner(t *testing.T) {
	var plain, hidden faultTally
	for _, leaving := range []int{0, 1, 2, 3, 9, 10, 11, 12, 50} {
		for _, keepers := range []string{"a-first", "s0-middle", "z-last", "a-first, z-last"} {
			for _, front := range []bool{false, true} { // where the entry names them
				uses := repeatedly("start", ", s#", leaving) + ", " + keepers
				if front {
					uses = keepers + repeatedly(", start", ", s#", leaving)
				}
				secrets := repeatedly("secrets:\n  start: {from: env, path: HELD}\n", "  s#: {from: env, name: HELD, path: FREE_#}\n", leaving)
				for _, keeper := range strings.Split(keepers, ", ") {
					secrets += "  " + keeper + ": {from: env, name: HELD}\n"
				}
				text := "name: s\nentries: {api: {uses: [" + uses + "]}}\n" + secrets + placedAlike([]string{"api"})
				e := decideAll(t, read(t, text).Tree)["start"]
				if e.standing != modelFixed {
					t.Fatalf("the enumeration says %v", e)
				}
				sayTheSame(t, &plain, &hidden, fmt.Sprintf("%d that leave, and %s, named in front %t", leaving, keepers, front), text, "start", e)
			}
		}
	}
	t.Run("the ids shown", plain.report)
	t.Run("the ids withheld", hidden.report)
}

// TestDecisionOfAnOwnerInOneOfManyEntries: what keeps the name does so in one entry, and in the
// others it is left. The owner decides, wherever its entry stands.
func TestDecisionOfAnOwnerInOneOfManyEntries(t *testing.T) {
	var plain, hidden faultTally
	for _, n := range numbersOfBindings {
		for _, at := range placesAmong(n) {
			text := strings.Replace(layouts[0].text(n, nil), fmt.Sprintf("e%02d: {uses: [start, ", at), fmt.Sprintf("e%02d: {uses: [start, keeper, ", at), 1)
			text = strings.Replace(text, "secrets:\n", "secrets:\n  keeper: {from: env, name: HELD}\n", 1)
			e := decideAll(t, read(t, text).Tree)["start"]
			if e.standing != modelFixed || e.owner.id != "keeper" {
				t.Fatalf("the enumeration says %v", e)
			}
			sayTheSame(t, &plain, &hidden, fmt.Sprintf("%d entries, number %d", n, at), text, "start", e)
		}
	}
	t.Run("the ids shown", plain.report)
	t.Run("the ids withheld", hidden.report)
}
