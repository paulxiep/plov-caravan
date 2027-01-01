package caravan_test

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan"
)

// The tests here hold the public call to what an author has to learn of a setting name that
// cannot be given now: whether it is enough to change some bindings together, and what blocks
// it where it is not. A fault that lies in the wording alone says so.

const togetherWords = "have to be changed together"

// blockedAt is a file with n entries that each use "start" and a secret with the name that it
// is to get. The next name of the one with the number at is kept by "fixed", or none for 0.
func blockedAt(n, at int) string {
	entries, placed := "name: s\nentries:\n", []string{}
	secrets := "secrets:\n  start: {from: env, path: HELD}\n"
	for i := 1; i <= n; i++ {
		also := ""
		if i == at {
			also = ", fixed"
			secrets += fmt.Sprintf("  fixed: {from: env, name: NEXT%02d}\n", i)
		}
		entries += fmt.Sprintf("  e%02d: {uses: [start, b%02d%s]}\n", i, i, also)
		secrets += fmt.Sprintf("  b%02d: {from: env, name: HELD, path: NEXT%02d}\n", i, i)
		placed = append(placed, fmt.Sprintf("e%02d: container", i))
	}
	return entries + secrets + "targets: {dev: {runtime: docker-compose, entries: {" + strings.Join(placed, ", ") + "}}}\n"
}

func shortHint(hint string) string {
	if len(hint) > 700 {
		return hint[:350] + " [...] " + hint[len(hint)-350:]
	}
	return hint
}

// toldTogether requires that a hint says that a change of all together is not enough, names
// the conflict, and does so before the examples.
func toldTogether(t *testing.T, hint string, conflict, never []string) {
	t.Helper()
	before, _, found := strings.Cut(hint, togetherWords)
	if !found {
		t.Errorf("the decision: that the names change together is not told: %s", shortHint(hint))
	}
	decided := strings.Contains(hint, "not enough")
	if !decided {
		t.Errorf("the decision: that this is not enough is not told: %s", shortHint(hint))
	}
	for _, words := range conflict {
		if !strings.Contains(hint, words) {
			decided = false
			t.Errorf("the decision: %s is not named: %s", words, shortHint(hint))
		}
	}
	if decided {
		for _, words := range append([]string{"is not enough", "decide which of these bindings changes"}, conflict...) {
			if !strings.Contains(before, words) {
				t.Errorf("only the words: %q does not stand before the first %q: %s", words, togetherWords, shortHint(hint))
			}
		}
	}
	for _, words := range never {
		if strings.Contains(hint, words) {
			t.Errorf("the hint has %q, which it may not show: %s", words, shortHint(hint))
		}
	}
}

// TestDecisionLoadBlockedName: the entry that decides is told wherever it stands.
func TestDecisionLoadBlockedName(t *testing.T) {
	for _, c := range [][2]int{{1, 1}, {3, 3}, {4, 1}, {4, 2}, {4, 3}, {4, 4}, {5, 4}, {12, 1}, {12, 6}, {12, 10}, {12, 11}, {12, 12}} {
		n, at := c[0], c[1]
		text := blockedAt(n, at)
		t.Run(fmt.Sprintf("%d of %d", at, n), func(t *testing.T) {
			hint := hintAt(t, refusedNames(t, text), "fate.renamed", "/secrets/start/path")
			toldTogether(t, hint, []string{fmt.Sprintf(`the entry "e%02d"`, at), fmt.Sprintf(`the secret "b%02d"`, at), `the secret "fixed"`}, []string{"HELD", "NEXT"})
		})
		t.Run(fmt.Sprintf("%d of %d, with a version", at, n), func(t *testing.T) {
			hint := hintAt(t, refusedNames(t, version+text), "definition.unknown-key", "/secrets/start")
			toldTogether(t, hint, []string{"an entry", "a secret"}, []string{"HELD", "NEXT", `"fixed"`, `"start"`, `"b`, `"e`})
		})
	}
}

// TestDecisionLoadFreeName: where nothing blocks it, no hint says that it is not enough.
func TestDecisionLoadFreeName(t *testing.T) {
	ring := strings.Replace(blockedAt(12, 0), "path: NEXT12", "path: START", 1)
	for name, text := range map[string]string{"one": blockedAt(1, 0), "four": blockedAt(4, 0), "twelve": blockedAt(12, 0), "a ring": ring} {
		for _, hint := range []string{
			hintAt(t, refusedNames(t, text), "fate.renamed", "/secrets/start/path"),
			hintAt(t, refusedNames(t, version+text), "definition.unknown-key", "/secrets/start"),
		} {
			if !strings.Contains(hint, togetherWords) || strings.Contains(hint, "not enough") || strings.Contains(hint, "not known to be enough") {
				t.Errorf("%s: %s", name, shortHint(hint))
			}
		}
	}
}

// TestDecisionLoadFixedOwner: what keeps a name is named, however many others leave it.
func TestDecisionLoadFixedOwner(t *testing.T) {
	for _, leaving := range []int{0, 1, 10, 11, 12, 50} {
		uses, secrets := "", ""
		for i := range leaving {
			uses += fmt.Sprintf(", b%d", i)
			secrets += fmt.Sprintf("  b%d: {from: env, name: HELD, path: FREE_%d}\n", i, i)
		}
		text := "name: s\nentries: {api: {uses: [start" + uses + ", last]}}\nsecrets:\n  start: {from: env, path: HELD}\n" + secrets + "  last: {from: env, name: HELD}\n" + namesTail
		hint := hintAt(t, refusedNames(t, text), "fate.renamed", "/secrets/start/path")
		if !strings.Contains(hint, `already gets that name from the secret "last"`) {
			t.Errorf("%d that leave the name, and what keeps it is not named: %s", leaving, shortHint(hint))
		}
	}
}

// TestDecisionLoadBeyondTheCut: what blocks the first finding comes from one that has no place
// in the answer.
func TestDecisionLoadBeyondTheCut(t *testing.T) {
	filler := ""
	for i := range 150 {
		filler += fmt.Sprintf("  filler%d: {from: env, path: FILLED_%d}\n", i, i)
	}
	text := "name: s\nentries: {api: {uses: [start, z]}}\nsecrets:\n  start: {from: env, path: HELD}\n" + filler + "  z: {from: env, path: HELD}\n" + namesTail
	ds := refusedNames(t, text)
	if len(ds) != 100 || slices.ContainsFunc(ds, func(d caravan.Diagnostic) bool { return d.Pointer == "/secrets/z/path" }) {
		t.Errorf("%d diagnostics, or the last finding is among them", len(ds))
	}
	hint := hintAt(t, ds, "fate.renamed", "/secrets/start/path")
	if strings.Contains(hint, `rename "path"`) || !strings.Contains(hint, "decide which of them the code reads under that name") || !strings.Contains(hint, `the secret "z"`) {
		t.Errorf("the hint is %s", hint)
	}
}

// databasesOfTheOldFormat is a file with resources that nothing uses, each with two names, and
// one with one name for two details. Every look at it costs as much as its longest text.
func databasesOfTheOldFormat(n, long int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "name: s\nentries: {api: {path: %s}}\ntargets: {prod: {runtime: fargate, region: eu-west-1, backend: {bucket: b, lock_table: l}, entries: {api: container}}}\nresources:\n  db: {type: db.sql, database: app, settings: {host: SAME, url: SAME}}\n", strings.Repeat("a", long))
	for i := range n {
		fmt.Fprintf(&b, "  r%d: {type: db.sql, database: d, settings: {host: H, url: U}}\n", i)
	}
	return b.String()
}

// questionsOfTheOldFormat is a file with one entry that uses n things, and has a trigger for
// each of them that asks which queue is meant.
func questionsOfTheOldFormat(n int) string {
	resources, uses, triggers := "resources:\n  jobs: {type: queue}\n", []string{}, ""
	for i := range n {
		resources += fmt.Sprintf("  r%d: {type: kv}\n", i)
		uses = append(uses, fmt.Sprintf("r%d", i))
		triggers += fmt.Sprintf("      - queue: {from: r%d}\n", i)
	}
	return "name: s\n" + resources + "entries:\n  api:\n    uses: [" + strings.Join(uses, ", ") + "]\n    triggers:\n" + triggers + namesTail
}

// TestDecisionLoadAgain: one file gets one answer, however often it is asked about.
func TestDecisionLoadAgain(t *testing.T) {
	const times = 24
	for _, c := range []struct{ name, text string }{
		{"few resources and a long text", databasesOfTheOldFormat(128, 60_000)},
		{"many resources and a shorter one", databasesOfTheOldFormat(2048, 3920)},
		{"many questions of one entry", questionsOfTheOldFormat(1500)},
		{"names that change together", blockedAt(4, 4)},
	} {
		t.Run(c.name, func(t *testing.T) {
			seen := map[string]int{}
			for range times {
				seen[refusedNames(t, c.text).Text()]++
			}
			t.Logf("%d bytes, %d calls, %d answers", len(c.text), times, len(seen))
			if len(seen) != 1 {
				t.Errorf("one file gets %d answers", len(seen))
			}
		})
	}
}

// TestDecisionLoadManyQuestions: a file of 107 KB with 2,000 questions is not too large.
func TestDecisionLoadManyQuestions(t *testing.T) {
	ds := refusedNames(t, questionsOfTheOldFormat(2000))
	if got := codes(ds); slices.Contains(got, "definition.too-large") || len(ds) != 100 {
		t.Errorf("%d diagnostics, too large: %t", len(ds), slices.Contains(got, "definition.too-large"))
	}
}

// TestDecisionLoadTooLarge: a file that is over the budget gets the two errors and no more.
func TestDecisionLoadTooLarge(t *testing.T) {
	var b strings.Builder
	b.WriteString("resources:\n")
	for i := range 9000 {
		fmt.Fprintf(&b, "  r%d: {type: stream}\n", i)
	}
	b.WriteString("targets:\n")
	for i := range 9000 {
		fmt.Fprintf(&b, "  t%d: {runtime: docker-compose, creds_passthrough: true}\n", i)
	}
	for range 6 {
		ds := refusedNames(t, b.String())
		if got := slices.Sorted(slices.Values(codes(ds))); !slices.Equal(got, []string{"definition.too-large", "definition.version-missing"}) {
			t.Fatalf("diagnostics %q", got)
		}
	}
}

// besideWords begin what a hint says of a proposal that is none of those that change together.
const besideWords = ", and if "

// besideClause is that part of a hint, or "".
func besideClause(hint string) string {
	_, group, _ := strings.Cut(hint, togetherWords)
	at := strings.Index(group, besideWords)
	if at < 0 {
		return ""
	}
	clause, _, _ := strings.Cut(group[at:], "under that name")
	return clause
}

// TestDecisionLoadWhatAGroupComesTo: a hint tells what comes of the changes that it asks for, and
// apart from that which other change asks for the same name.
func TestDecisionLoadWhatAGroupComesTo(t *testing.T) {
	const one = `name: s
entries:
  left: {uses: [start, d]}
  api: {uses: [d, a]}
secrets:
  start: {from: env, path: HELD}
  d: {from: env, name: HELD, path: X}
  a: {from: env, path: X}
targets: {dev: {runtime: docker-compose, entries: {left: container, api: container}}}
`
	const two = `name: s
entries:
  left: {uses: [start, d]}
  right: {uses: [start, b]}
  tail: {uses: [b, e]}
  api: {uses: [d, e, a]}
secrets:
  start: {from: env, path: HELD}
  d: {from: env, name: HELD, path: X}
  b: {from: env, name: HELD, path: E}
  e: {from: env, path: X}
  a: {from: env, path: X}
targets: {dev: {runtime: docker-compose, entries: {left: container, api: container}}}
`
	for _, c := range []struct {
		name, text    string
		first, clause []string // what is named before the group, and of what is beside it
	}{
		{name: "one asks for the name", text: one, clause: []string{`the entry "api"`, `the secret "d"`, `the secret "a"`}},
		{name: "one asks for the name, and it is left", text: strings.Replace(strings.Replace(one, "[d, a]", "[d, a, x]", 1), "secrets:\n", "secrets:\n  x: {from: env, path: FREE}\n", 1),
			clause: []string{`the entry "api"`, `the secret "d"`, `the secret "a"`}},
		{name: "two of them take it", text: two, first: []string{`the entry "api"`, `the secret "d"`, `the secret "e"`}, clause: []string{`the entry "api"`, `the secret "d"`, `the secret "a"`}},
		{name: "nobody asks", text: strings.Replace(one, "[d, a]", "[d]", 1)},
	} {
		t.Run(c.name, func(t *testing.T) {
			plain := hintAt(t, refusedNames(t, c.text), "fate.renamed", "/secrets/start/path")
			withheld := hintAt(t, refusedNames(t, version+c.text), "definition.unknown-key", "/secrets/start")
			for _, one := range []struct {
				hint   string
				hidden bool
			}{{plain, false}, {withheld, true}} {
				before, _, together := strings.Cut(one.hint, togetherWords)
				if !together {
					t.Errorf("that the names change together is not told: %s", one.hint)
				}
				if enough := !strings.Contains(one.hint, "not enough"); enough != (c.first == nil) {
					t.Errorf("that it is enough is told: %t: %s", enough, one.hint)
				}
				clause := besideClause(one.hint)
				if (clause != "") != (c.clause != nil) || clause != "" && !strings.Contains(clause, " gets another name as well, ") {
					t.Errorf("what is beside them is told as %q: %s", clause, one.hint)
				}
				if one.hidden {
					if strings.Contains(clause, `"`) {
						t.Errorf("an id is shown: %s", clause)
					}
					continue
				}
				for _, words := range c.first {
					if !strings.Contains(before, words) {
						t.Errorf("%s is not told first: %s", words, one.hint)
					}
				}
				for _, words := range c.clause {
					if !strings.Contains(clause, words) {
						t.Errorf("%s is not named beside them: %s", words, one.hint)
					}
				}
			}
		})
	}
}

// chainsToOneName has two chains of n secrets that each wait for the next one, and their last ones
// are to get one name, which x leaves, in each of n entries.
func chainsToOneName(n int) string {
	var entries, secrets strings.Builder
	entries.WriteString("name: s\nentries:\n")
	secrets.WriteString("secrets:\n  x: {from: env, path: FREE}\n")
	for _, side := range []string{"a", "b"} {
		var chain []string
		for i := range n {
			id, next := fmt.Sprintf("%s%d", side, i), fmt.Sprintf("%s%d", strings.ToUpper(side), i+1)
			if i == n-1 {
				next = "X"
			}
			fmt.Fprintf(&secrets, "  %s: {from: env, path: %s}\n", id, next)
			chain = append(chain, id)
		}
		fmt.Fprintf(&entries, "  %sentry: {uses: [%s]}\n", side, strings.Join(chain, ", "))
	}
	for i := range n {
		fmt.Fprintf(&entries, "  e%d: {uses: [a%d, b%d, x]}\n", i, n-1, n-1)
	}
	return entries.String() + secrets.String() + "targets: {dev: {runtime: docker-compose, entries: {aentry: container, bentry: container}}}\n"
}

// TestDecisionLoadLongChains: a file of 133 KB gets its advice, and not only that it is too large.
func TestDecisionLoadLongChains(t *testing.T) {
	const n = 1200
	text := chainsToOneName(n)
	if len(text) != 132_812 {
		t.Errorf("a file of %d bytes", len(text))
	}
	ds := refusedNames(t, text)
	got := codes(ds)
	if len(ds) != 100 || slices.Contains(got, "definition.too-large") || !slices.Contains(got, "fate.renamed") {
		t.Fatalf("%d diagnostics, %q", len(ds), slices.Compact(slices.Sorted(slices.Values(got))))
	}
	hint := hintAt(t, ds, "fate.renamed", "/secrets/a0/path")
	clause := besideClause(hint)
	for _, words := range []string{`the entry "e0"`, fmt.Sprintf(`the secret "a%d"`, n-1), fmt.Sprintf(`the secret "b%d"`, n-1)} {
		if !strings.Contains(clause, words) {
			t.Errorf("%s is not named beside the chain: %s", words, shortHint(hint))
		}
	}
}

// TestDecisionLoadLongChainsWithALongText: with a text of 200,000 letters a look at one thing of the
// file costs so much that the budget has 800 of them, and the file has 2,400 secrets.
func TestDecisionLoadLongChainsWithALongText(t *testing.T) {
	text := strings.Replace(chainsToOneName(1200), "entries:\n", "entries:\n  long: {path: "+strings.Repeat("a", 200_000)+"}\n", 1)
	if got := slices.Sorted(slices.Values(codes(refusedNames(t, text)))); !slices.Equal(got, []string{"definition.too-large", "definition.version-missing"}) {
		t.Errorf("diagnostics %q", got)
	}
}

// pairsBehindRoots has two secrets that leave one name for two others, in each of n entries, and n
// secrets that wait for both. The entries of the two come one after another, or by turns.
func pairsBehindRoots(n int, byTurns bool) string {
	var b strings.Builder
	b.WriteString("name: s\nentries:\n")
	for _, side := range []string{"a", "b"} {
		fmt.Fprintf(&b, "  side%s: {uses: [%s", side, side)
		for i := range n {
			fmt.Fprintf(&b, ", r%d", i)
		}
		b.WriteString("]}\n")
	}
	for i := range n {
		for _, side := range []string{"a", "b"} {
			name := fmt.Sprintf("e%s%04d", side, i)
			if byTurns {
				name = fmt.Sprintf("e%04d%s", i, side)
			}
			fmt.Fprintf(&b, "  %s: {uses: [%s, x%s]}\n", name, side, side)
		}
	}
	b.WriteString("secrets:\n  a: {from: env, name: MOVE, path: LEFT}\n  b: {from: env, name: MOVE, path: RIGHT}\n  xa: {from: env, path: LEFT}\n  xb: {from: env, path: RIGHT}\n")
	for i := range n {
		fmt.Fprintf(&b, "  r%d: {from: env, path: MOVE}\n", i)
	}
	return b.String() + "targets: {dev: {runtime: docker-compose, entries: {sidea: container, sideb: container}}}\n"
}

// TestDecisionLoadPairs: a file of 215 KB gets its advice, whatever its entries are called.
func TestDecisionLoadPairs(t *testing.T) {
	for _, byTurns := range []bool{false, true} {
		text := pairsBehindRoots(2200, byTurns)
		if len(text) != 214_771 {
			t.Errorf("a file of %d bytes", len(text))
		}
		ds := refusedNames(t, text)
		if got := codes(ds); len(ds) != 100 || slices.Contains(got, "definition.too-large") || !slices.Contains(got, "fate.renamed") {
			t.Errorf("by turns %t: %d diagnostics, %q", byTurns, len(ds), slices.Compact(slices.Sorted(slices.Values(got))))
			continue
		}
		if hint := hintAt(t, ds, "fate.renamed", "/secrets/r0/path"); besideClause(hint) == "" || strings.Contains(hint, "not enough") {
			t.Errorf("by turns %t: %s", byTurns, shortHint(hint))
		}
		if hint := hintAt(t, refusedNames(t, version+text), "definition.unknown-key", "/secrets/r0"); !strings.Contains(hint, togetherWords) || strings.Contains(hint, `"r0"`) {
			t.Errorf("by turns %t, with a version: %s", byTurns, shortHint(hint))
		}
	}
}

// TestDecisionLoadAtTheBudget: a longer text makes each look cost more. Up to one length the hints of a file
// with a version are whole, up to another one only the groups are not determined, and from there on they are
// the rules alone.
func TestDecisionLoadAtTheBudget(t *testing.T) {
	file := func(long int) string {
		return strings.Replace(chainsToOneName(60), "entries:\n", "entries:\n  long: {path: "+strings.Repeat("a", long)+"}\n", 1)
	}
	type tells struct{ group, open, other, all int }
	told := func(long int) (n tells) {
		for _, d := range refusedNames(t, version+file(long)) {
			if !strings.HasPrefix(d.Pointer, "/secrets/") {
				continue
			}
			n.all++
			switch {
			case strings.Contains(d.Hint, togetherWords):
				n.group++
			case strings.Contains(d.Hint, decNotDetermined):
				n.open++
			case strings.Contains(d.Hint, `"path"`):
				n.other++
			}
		}
		return n
	}
	const longest = 900_000
	most := told(1)
	whole, open, rules := most, tells{0, most.group + most.open, most.other, most.all}, tells{all: most.all}
	if at := told(longest); at != rules || most.all < 90 || most.group+most.other < 90 || most.group == 0 {
		t.Fatalf("%+v in a small file, and %+v in a large one", most, at)
	}
	// Where one way to tell them ends and the next begins, to within some letters: at the step itself the package looks.
	until := func(low int, is ...tells) int {
		for high := longest; high-low > 500; {
			at := (low + high) / 2
			switch n := told(at); {
			case slices.Contains(is, n):
				low = at
			case n == whole || n == open || n == rules:
				high = at
			default:
				t.Fatalf("with a text of %d letters the hints are %+v, and not %+v, %+v or %+v", at, n, whole, open, rules)
			}
		}
		return low
	}
	first := until(1, whole)
	last := until(first, whole, open)
	t.Logf("%+v up to a text of %d letters, and without the groups up to %d", most, first, last)
	if last == first {
		t.Error("at no length are only the groups gone")
	}
}

// decSuccessive writes n changes that follow one another: a wagon brings each s, and the w that has
// its name is to move unless that s has moved, which the w before it leads to through u. The name
// that w is to get is the one of its u, given by nameOf. It returns the entries and the secrets.
func decSuccessive(n int, nameOf func(int) string) (head, entries, secrets string, movers []string) {
	var e, s strings.Builder
	var brought []string
	for i := range n {
		fmt.Fprintf(&e, "  l%d: {uses: [w%d, u%d]}\n  m%d: {uses: [u%d, s%d]}\n", i, i, i, i, i, i+1)
		fmt.Fprintf(&s, "  s%d: {from: env, name: X%d, path: F%d}\n  w%d: {from: env, name: X%d, path: %s}\n  u%d: {from: env, name: %s, path: X%d}\n", i, i, i, i, i, nameOf(i), i, nameOf(i), i+1)
		brought, movers = append(brought, fmt.Sprintf("s%d", i)), append(movers, fmt.Sprintf("w%d", i))
	}
	fmt.Fprintf(&s, "  s%d: {from: env, name: X%d}\n", n, n)
	return "name: s\nseams: {W: {impl: x, path: a, uses: [" + strings.Join(brought, ", ") + "]}}\nentries:\n  api: {path: a, uses: [" + strings.Join(movers, ", ") + "]}\n", e.String(), s.String(), movers
}

// decWaysIntoARing has a ring of k into which some of the n lead. Without the last link it is a chain.
func decWaysIntoARing(n, k int, into func(int) bool, closed bool) string {
	head, entries, secrets, _ := decSuccessive(n, func(i int) string { return fmt.Sprintf("Z%d", i) })
	for i := range k {
		next := (i + 1) % k
		if i < n && into(i) {
			entries += fmt.Sprintf("  j%d: {uses: [w%d, p%d]}\n", i, i, i)
		}
		if closed || next > 0 {
			entries += fmt.Sprintf("  k%d: {uses: [p%d, p%d]}\n", i, i, next)
		} else {
			next = k
		}
		secrets += fmt.Sprintf("  p%d: {from: env, name: Z%d, path: Z%d}\n", i, i, next)
	}
	return head + entries + "secrets:\n" + secrets + namesTail
}

// decOneNameForMany has n that are to get one name, each in the entry of its u. With p, which leaves
// that name, they are in one entry more, or each is in one of its own.
func decOneNameForMany(n int, where string) string {
	head, entries, secrets, movers := decSuccessive(n, func(int) string { return "Z" })
	switch where {
	case "with p in one entry":
		entries += "  together: {uses: [p, " + strings.Join(movers, ", ") + "]}\n"
	case "with p in many":
		for i, w := range movers {
			entries += fmt.Sprintf("  b%d: {uses: [%s, p]}\n", i, w)
		}
	}
	return head + entries + "secrets:\n" + secrets + "  p: {from: env, name: Z, path: END}\n" + namesTail
}

// decLinksBack has a chain in which each link could be closed to a ring by a wagon of its own.
func decLinksBack(n int, lastFirst bool) string {
	var e, s, w strings.Builder
	secret := func(i int) { fmt.Fprintf(&s, "  x%04d: {from: env, name: X%d, path: X%d}\n", i, i+1, i) }
	if lastFirst {
		secret(n)
		secret(0)
	} else {
		secret(0)
		secret(n)
	}
	for i := 1; i < n; i++ {
		secret(i)
	}
	for i := range n + 1 {
		fmt.Fprintf(&e, "  l%d: {uses: [x%04d, d%d]}\n", i, i, i)
		fmt.Fprintf(&s, "  d%d: {from: env, name: X%d, path: X%d}\n", i, i, i+2)
		if i < n {
			fmt.Fprintf(&e, "  m%d: {uses: [d%d, x%04d]}\n  r%d: {path: r%d, uses: [x%04d]}\n", i, i, i+1, i, i, i)
			fmt.Fprintf(&w, "  W%d: {impl: x, path: r%d, uses: [x%04d]}\n", i, i, i+1)
		}
	}
	return "name: s\nsecrets:\n" + s.String() + "entries:\n" + e.String() + "seams:\n" + w.String() + "targets: {dev: {runtime: docker-compose, entries: {l0: container}}}\n"
}

// decOwnWaysBack has a chain that fills the text up to a size, and a hundred wagons. Each brings the
// entry of its own one that holds the name of a place near the end, and one that this place asks to
// move and that is to get the name of the start, which that entry has. So each wagon closes the chain
// for itself alone. With needs the end leads back to the start too, through as many that are each
// needed only if the one before is not, and what takes the need away comes with every wagon.
func decOwnWaysBack(size, needs int, turned bool) string {
	const wagons = 100
	of := func(n int) string {
		var seams, entries, secrets []string
		secret := func(id string, i int, name, path string) {
			if path != "" {
				path = ", path: " + path
			}
			secrets = append(secrets, fmt.Sprintf("  %s%d: {from: env, name: %s%s}\n", id, i, name, path))
		}
		entry := func(id string, i int, uses string) {
			entries = append(entries, fmt.Sprintf("  %s%d: {uses: [%s]}\n", id, i, uses))
		}
		x := func(i int) string { return fmt.Sprintf("X%d", i) }
		for i := range n {
			secret("c", i, x(i), x(i+1))
			if i > 0 {
				entry("l", i, fmt.Sprintf("c%d, c%d", i-1, i))
			}
		}
		movers, takers := "", ""
		for i := range needs {
			name, next, to := fmt.Sprintf("S%d", i), fmt.Sprintf("S%d", i+1), fmt.Sprintf("s%d", i+1)
			if i == 0 {
				name = x(n)
				entry("onward", 0, fmt.Sprintf("c%d, s0", n-1))
			}
			if i == needs-1 {
				next, to = x(0), "c0"
			}
			secret("s", i, name, fmt.Sprintf("F%d", i))
			secret("w", i, name, fmt.Sprintf("Z%d", i))
			secret("u", i, fmt.Sprintf("Z%d", i), next)
			entry("m", i, fmt.Sprintf("w%d, u%d", i, i))
			entry("o", i, fmt.Sprintf("u%d, %s", i, to))
			movers, takers = movers+fmt.Sprintf(", w%d", i), takers+fmt.Sprintf(", s%d", i)
		}
		for j := range wagons {
			place := n - 2 - j
			secret("a", j, x(place), "")
			secret("b", j, x(place+1), x(0))
			entry("r", j, fmt.Sprintf("c%d, b%d", place, j))
			entry("e", j, fmt.Sprintf("c0, c%d%s", place, movers))
			seams = append(seams, fmt.Sprintf("  W%d: {provider: e%d, uses: [a%d, b%d%s]}\n", j, j, j, j, takers))
		}
		if turned {
			slices.Reverse(seams)
			slices.Reverse(entries)
			slices.Reverse(secrets)
		}
		return "name: s\nseams:\n" + strings.Join(seams, "") + "entries:\n  api: {path: a}\n" + strings.Join(entries, "") + "secrets:\n" + strings.Join(secrets, "") + namesTail
	}
	least, more := len(of(1000)), len(of(1500))
	return of(max(wagons+2, 1000+(size-least)*500/(more-least)))
}

// TestDecisionLoadSuccessiveChanges: files in which one change after another has a part in something
// large get their hundred findings, with a version and without.
func TestDecisionLoadSuccessiveChanges(t *testing.T) {
	const eachWagon = "a way back for each wagon, "
	every := func(int) bool { return true }
	files := []struct{ name, text string }{
		{"a chain with several ways in", decWaysIntoARing(640, 640, every, false)},
		{"a ring with several ways in", decWaysIntoARing(640, 640, every, true)},
		{"a ring whose last way in goes", decWaysIntoARing(640, 640, func(i int) bool { return i%2 == 1 }, true)},
		{"one name in many entries", decOneNameForMany(2048, "")},
		{"one name in one entry", decOneNameForMany(1536, "with p in one entry")},
		{"one mover for many entries", decOneNameForMany(2048, "with p in many")},
		{"links back that are not made", decLinksBack(1024, false)},
		{"links back that are not made, the last one first", decLinksBack(1024, true)},
	}
	for _, needs := range []int{0, 13, 24} {
		for _, size := range decSizes {
			for _, turned := range []bool{false, true} {
				files = append(files, struct{ name, text string }{fmt.Sprintf(eachWagon+"%d needs, %d bytes, turned %t", needs, size, turned), decOwnWaysBack(size, needs, turned)})
			}
		}
	}
	for i, c := range files {
		if i%decOneFileIn != 0 {
			continue
		}
		t.Run(c.name, func(t *testing.T) {
			for how, text := range map[string]string{"without a version": c.text, "with a version": version + c.text} {
				ds := refusedNames(t, text)
				got := codes(ds)
				if len(ds) != 100 || slices.Contains(got, "definition.too-large") {
					t.Errorf("%s, %d bytes: %d diagnostics, %q", how, len(text), len(ds), slices.Compact(slices.Sorted(slices.Values(got))))
				}
				// A finding whose hint says neither has the rule alone: the work was given up for it.
				tells := func(d caravan.Diagnostic) bool {
					return strings.Contains(d.Hint, togetherWords) || strings.Contains(d.Hint, decNotDetermined)
				}
				if !slices.ContainsFunc(ds, tells) {
					t.Errorf("%s: no hint tells of names that change together", how)
				}
				if own := strings.HasPrefix(c.name, eachWagon); own && slices.ContainsFunc(ds, func(d caravan.Diagnostic) bool { return strings.HasSuffix(d.Pointer, "/uses") && !tells(d) }) {
					t.Errorf("%s: the hint of a wagon does not say what comes of its group", how)
				}
			}
		})
	}
}

const decNotDetermined = "; Caravan could not determine which changes belong together, so decide which of these bindings keeps the name, then check the definition again"

// decTurns has a ring of n in which each that moves takes the need away for the one before it. With
// a start it comes to rest after as many rounds as it is long, and without one never.
func decTurns(n int, starts bool) string {
	var e, s strings.Builder
	var brought, holds []string
	for i := range n {
		next := (i + 1) % n
		fmt.Fprintf(&e, "  l%d: {uses: [w%d, u%d]}\n  m%d: {uses: [u%d, s%d]}\n", i, i, i, i, i, next)
		fmt.Fprintf(&s, "  s%d: {from: env, name: Y%d, path: F%d}\n  w%d: {from: env, name: Y%d, path: Z%d}\n  u%d: {from: env, name: Z%d, path: Y%d}\n", i, i, i, i, i, i, i, i, next)
		brought, holds = append(brought, fmt.Sprintf("s%d", i)), append(holds, fmt.Sprintf("w%d", i))
	}
	if starts {
		brought = append(brought, "t")
		s.WriteString("  t: {from: env, name: Y0}\n")
	}
	return "name: s\nseams: {W: {impl: x, path: a, uses: [" + strings.Join(brought, ", ") + "]}}\nentries:\n  api: {path: a, uses: [" + strings.Join(holds, ", ") + "]}\n" + e.String() + "secrets:\n" + s.String() + namesTail
}

// TestDecisionLoadNotSettled: whatever the reason, a hint of a group that is not settled says so in one
// sentence, and nothing that only holds for a group.
func TestDecisionLoadNotSettled(t *testing.T) {
	for _, c := range []struct {
		name, text string
		open       bool
	}{
		{"no set", decTurns(1, false), true},
		{"two sets", decTurns(2, false), true},
		{"more than six in question", decTurns(3, false), true},
		{"more rounds than there are", decTurns(300, true), true},
		{"settled", decTurns(1, true), false},
		{"settled after some rounds", decTurns(3, true), false},
	} {
		t.Run(c.name, func(t *testing.T) {
			for how, text := range map[string]string{"without a version": c.text, "with a version": version + c.text} {
				ds := refusedNames(t, text)
				var hint string
				for _, d := range ds {
					if strings.HasPrefix(d.Pointer, "/seams/W") && len(d.Hint) > len(hint) {
						hint = d.Hint
					}
				}
				if slices.Contains(codes(ds), "definition.too-large") || hint == "" {
					t.Fatalf("%s: %d diagnostics, and none for the wagon", how, len(ds))
				}
				if c.open != (strings.Count(hint, decNotDetermined) == 1) || c.open == strings.Contains(hint, "changed together") {
					t.Errorf("%s: %s", how, shortHint(hint))
				}
				if c.open {
					// Each conflict ends with what is there now, and nothing but that there are more goes before the advice.
					told, rest, _ := strings.Cut(hint, decNotDetermined)
					more := rest != "" && (!strings.HasPrefix(rest, "; ") || strings.Contains(rest, " gets ") || strings.Contains(rest, "decide which")) // what the row says of itself can follow
					for _, one := range strings.Split(strings.TrimSuffix(told, ", and more names come twice in the same way"), ", and besides that ") {
						if !strings.HasSuffix(one, " now") || more {
							t.Errorf("%s, a conflict is told otherwise: %s", how, shortHint(hint))
							break
						}
					}
				}
				if c.open && (strings.Contains(hint, "not settled") || strings.Contains(hint, "not enough") || strings.Contains(hint, "the code reads") || strings.Contains(hint, " as well, ")) {
					t.Errorf("%s, and more is told: %s", how, shortHint(hint))
				}
			}
		})
	}
}

// decUpper is a file with a chain of n secrets that each take the name of the next one, and wagons that
// come into it near its end, each one step after the wagon before it, and go back over all these steps.
// With links the way back goes through as many changes that are each needed only if the one before is not.
func decUpper(n, wagons, links int) string {
	var seams, entries, secrets strings.Builder
	var held, brought string
	fmt.Fprintf(&entries, "  k: {uses: [c%d, w0]}\n  y0: {uses: [u%d, y]}\n  y1: {uses: [y, c%d]}\n", n-1, links-1, n-3)
	fmt.Fprintf(&secrets, "  y: {from: env, name: Y%d, path: X%d}\n", links, n-3)
	for i := range links {
		fmt.Fprintf(&secrets, "  w%d: {from: env, name: Y%d, path: V%d}\n  u%d: {from: env, name: V%d, path: Y%d}\n", i, i, i, i, i, i+1)
		fmt.Fprintf(&entries, "  m%d: {uses: [w%d, u%d]}\n", i, i, i)
		if i > 0 {
			fmt.Fprintf(&secrets, "  s%d: {from: env, name: Y%d, path: F%d}\n", i, i, i)
			fmt.Fprintf(&entries, "  n%d: {uses: [u%d, s%d]}\n", i, i-1, i)
			held, brought = held+fmt.Sprintf(", w%d", i), brought+fmt.Sprintf(", s%d", i)
		}
	}
	for i := range n {
		to := fmt.Sprintf("X%d", i+1)
		if i == n-1 {
			to = "Y0"
		} else {
			fmt.Fprintf(&entries, "  l%d: {uses: [c%d, c%d]}\n", i, i, i+1)
		}
		fmt.Fprintf(&secrets, "  c%d: {from: env, name: X%d, path: %s}\n", i, i, to)
	}
	step := func(k int) int { return n - 1 - 2*(wagons-k) }
	for j := range wagons {
		up, holds, to := "", fmt.Sprintf("c0, c%d", step(j)), 0
		if j > 0 {
			to = step(j - 1)
		}
		for k := range j + 1 {
			up += fmt.Sprintf(", d%d", k)
			if k < j {
				holds += fmt.Sprintf(", c%d", step(k))
			}
		}
		fmt.Fprintf(&secrets, "  z%d: {from: env, name: X%d}\n  d%d: {from: env, name: X%d, path: X%d}\n", j, step(j), j, step(j)+1, to)
		fmt.Fprintf(&entries, "  g%d: {uses: [c%d, d%d]}\n  b%d: {uses: [%s%s]}\n", j, step(j), j, j, holds, held)
		fmt.Fprintf(&seams, "  W%d: {provider: b%d, uses: [z%d%s%s]}\n", j, j, j, up, brought)
	}
	return "name: s\nseams:\n" + seams.String() + "entries:\n" + entries.String() + "secrets:\n" + secrets.String() +
		"targets: {dev: {runtime: docker-compose, entries: {b0: container}}}\n"
}

// decUpperOf is the largest of these files with no more than some bytes.
func decUpperOf(size, wagons, links int) string {
	from, to := 2*wagons+3, size/40
	for from < to {
		if n := (from + to + 1) / 2; len(decUpper(n, wagons, links)) <= size {
			from = n
		} else {
			to = n - 1
		}
	}
	return decUpper(from, wagons, links)
}

// TestDecisionLoadOptionalWork: files whose groups can take more work than there is keep their report, with
// and without a version. A hint tells what changes together or that it could not be determined, not both.
func TestDecisionLoadOptionalWork(t *testing.T) {
	for _, links := range decUpperLinks {
		for _, size := range decUpperSizes {
			t.Run(fmt.Sprintf("%d links, %d bytes", links, size), func(t *testing.T) {
				text := decUpperOf(size, 100, links)
				for how, text := range map[string]string{"without a version": text, "with a version": version + text} {
					ds := refusedNames(t, text)
					together, open := 0, 0
					for _, d := range ds {
						group, not := strings.Contains(d.Hint, togetherWords), strings.Contains(d.Hint, decNotDetermined)
						if group {
							together++
						}
						if not {
							open++
						}
						if group && not || strings.HasSuffix(d.Pointer, "/uses") && !group && !not {
							t.Errorf("%s, %s: %s", how, d.Pointer, shortHint(d.Hint))
						}
					}
					t.Logf("%s, %d bytes: %d findings, %d tell of a group and %d of none", how, len(text), len(ds), together, open)
					if len(ds) != 100 || slices.Contains(codes(ds), "definition.too-large") || together+open == 0 {
						t.Errorf("%s: %d findings, %d tell of a group and %d of none, %q", how, len(ds), together, open, slices.Compact(slices.Sorted(slices.Values(codes(ds)))))
					}
				}
			})
		}
	}
}

// TestDecisionLoadNamesAreCounted: a hint counts the names that come twice and not what gives them. The
// files are of two reviews. In the first there is one such name. In the others too, and the pair that has it
// is told, however many resources have a word of their own, and whether p can move; where q cannot, it keeps
// the name. In the last the default brings nothing alone. With a version the ids are withheld.
func TestDecisionLoadNamesAreCounted(t *testing.T) {
	const pointer = "/targets/dev/default_composition"
	for name, words := range map[string][]string{
		"one-name":                 {`the entry "api"`, `the secret "p"`},
		"control":                  {`the entry "api"`, `the resource "z"`, `the secret "q"`, togetherWords},
		"surviving-name":           {`the entry "api"`, `the resource "z"`, `the secret "q"`, togetherWords},
		"mixed":                    {`the entry "api"`, `the resource "z"`, `the secret "q"`, togetherWords},
		"fixed":                    {`the entry "api"`, `the resource "z"`, `already gets that name from the secret "q"`, "already gets that name from"},
		"one-name-many-conditions": {`the entry "api"`, `the secret "p"`, "if "},
		"three-by-id":              {`the entry "api"`, `the resource "b00"`, `the secret "p"`, "if "},
		"route-and-direct":         {`the entry "api"`, `the resource "z"`, `already gets that name from the secret "q"`, "already gets that name from", "there can be more "},
	} {
		t.Run(name, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join("testdata", "hints", name+".yaml"))
			if err != nil {
				t.Fatal(err)
			}
			for how, text := range map[string]string{"without a version": string(data), "with a version": version + string(data)} {
				var hints []string
				for _, d := range refusedNames(t, text) {
					if d.Pointer == pointer {
						hints = append(hints, d.Hint)
					}
				}
				if len(hints) != 1 {
					t.Errorf("%s: %d hints for the default", how, len(hints))
					continue
				}
				for _, one := range words {
					if text != string(data) && strings.Contains(one, `"`) {
						continue
					}
					if !strings.Contains(hints[0], one) {
						t.Errorf("%s: it does not say %s: %s", how, one, shortHint(hints[0]))
					}
				}
				for _, one := range []string{"another composition", "gets another name"} {
					if (name == "three-by-id" || name == "mixed") && strings.Contains(hints[0], one) {
						t.Errorf("%s: it says %q of a bucket that has to be provided: %s", how, one, shortHint(hints[0]))
					}
				}
				if name == "fixed" && strings.Contains(hints[0], togetherWords) {
					t.Errorf("%s: it tells of a change together, and q cannot change: %s", how, shortHint(hints[0]))
				}
				for _, one := range []string{"more names come twice", "each of these names"} {
					if strings.Contains(hints[0], one) && !strings.Contains(hints[0], ", and besides that if ") { // under a condition there can be another
						t.Errorf("%s: there is one name, and it says %q: %s", how, one, shortHint(hints[0]))
					}
				}
			}
		})
	}
}
