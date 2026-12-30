package fate

import (
	"math/rand"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
)

// One file is one answer: what a call costs is a count of what the file holds, and not of the
// order in which a map of Go is walked, which is another one each time.

// answersOf asks about a file several times within a budget, each time read anew, and returns
// the numbers of steps and the answers that there were, each once.
func answersOf(t testing.TB, text string, budget, times int) (steps []int, answers []string) {
	t.Helper()
	for range times {
		r, w := read(t, text), newWork(budget)
		answer := unversioned(newFile("caravan.yaml", r.Tree, r.Places, w)).Text()
		if taken := budget - w.left; !slices.Contains(steps, taken) {
			steps = append(steps, taken)
		}
		if !slices.Contains(answers, answer) {
			answers = append(answers, answer)
		}
	}
	slices.Sort(steps)
	return steps, answers
}

// databasesWithTwoDetails is a file with resources that nothing uses, each with two names, and
// one that has one name for two details. The path is as long as asked, and so is each look.
func databasesWithTwoDetails(n, long int) string {
	return "name: s\nentries: {api: {path: " + strings.Repeat("a", long) + "}}\n" +
		"targets: {prod: {runtime: fargate, region: eu-west-1, backend: {bucket: b, lock_table: l}, entries: {api: container}}}\n" +
		repeatedly("resources:\n  db: {type: db.sql, database: app, settings: {host: SAME, url: SAME}}\n", "  r#: {type: db.sql, database: d, settings: {host: H, url: U}}\n", n)
}

// asksForQueues is a file whose entries each use things and have triggers that name one of
// those, none of them a queue, so that each trigger asks which queue is meant. Every target
// runs every entry.
func asksForQueues(entries, targets, things, asks int) string {
	uses := "    uses: " + items("r#", things) + "\n    triggers:\n"
	for i := range asks {
		uses += "      - queue: {from: r" + decimal(i%things) + "}\n"
	}
	return "name: s\n" + repeatedly("resources:\n  jobs: {type: queue}\n", "  r#: {type: kv}\n", things) +
		repeatedly("entries:\n", "  e#:\n"+uses, entries) +
		repeatedly("targets:\n", "  t#: {runtime: docker-compose, entries: "+eachPlaced(entries)+"}\n", targets)
}

// eachPlaced lists the entries e0 and on of a target.
func eachPlaced(entries int) string {
	var out []string
	for i := range entries {
		out = append(out, "e"+decimal(i)+": container")
	}
	return "{" + strings.Join(out, ", ") + "}"
}

// TestDecisionWorkIsReproducible asks about each file many times: with the whole budget, and
// with one that is just enough, or just not enough, for what the call took.
func TestDecisionWorkIsReproducible(t *testing.T) {
	for _, c := range []struct{ name, text string }{
		{"names of resources that nothing uses", databasesWithTwoDetails(128, 1)},
		{"the same with a long text", databasesWithTwoDetails(128, 60_000)},
		{"many of them", databasesWithTwoDetails(2048, 3920)},
		{"questions of one entry", asksForQueues(1, 1, 250, 250)},
		{"questions of many entries", asksForQueues(6, 4, 40, 40)},
		{"names that change together", decisionExample},
		{"a long chain of names", chainOf(40, tailKept)},
		{"two chains to one name", twoChainsToOneName(60, 60)},
		{"a ladder that one waits for", twoSidesOfALadder(60, true)},
		{"diamonds", chainOfDiamonds(40, true, true)},
		{"one name that many leave", layouts[1].text(60, map[int]tailOfBinding{31: tailKept})},
		{"a file with all of it", textOfTree(t, maker{rand.New(rand.NewSource(30))}.large(30))},
	} {
		t.Run(c.name, func(t *testing.T) {
			steps, answers := answersOf(t, c.text, maxWork, timesAsked)
			t.Logf("%d bytes, %d times: from %d to %d steps, %d numbers of steps, %d answers", len(c.text), timesAsked, steps[0], steps[len(steps)-1], len(steps), len(answers))
			if len(steps) > 1 {
				t.Errorf("one file takes from %d to %d steps", steps[0], steps[len(steps)-1])
			}
			if len(answers) > 1 {
				t.Errorf("one file gets %d answers", len(answers))
			}
			most := steps[len(steps)-1]
			for _, budget := range []int{most, most - 1, (steps[0] + most) / 2, most * 9 / 10} {
				if _, answers := answersOf(t, c.text, budget, timesAsked); len(answers) > 1 {
					t.Errorf("with a budget of %d steps one file gets %d answers", budget, len(answers))
				}
			}
		})
	}
}

// TestDecisionWorkOfEveryOldFile does the same for the files of the rows and of testdata.
func TestDecisionWorkOfEveryOldFile(t *testing.T) {
	const times = timesOfAnOldFile
	varies, files := 0, 0
	for _, file := range oldFiles(t) {
		files++
		steps, answers := answersOf(t, file.text, maxWork, times)
		if len(steps) > 1 || len(answers) > 1 {
			if varies++; varies <= 10 {
				t.Errorf("%s: from %d to %d steps, %d answers", file.name, steps[0], steps[len(steps)-1], len(answers))
			}
		}
	}
	t.Logf("%d files, each asked about %d times: %d vary", files, times, varies)
}

// isTheOverrun says whether an answer is the one for a file that takes too much work, and
// nothing beside.
func isTheOverrun(found diag.Diagnostics) bool {
	got := codes(found)
	return len(found) == 2 && got[diag.DefinitionVersionMissing.String()] == 1 && got[diag.DefinitionTooLarge.String()] == 1 &&
		found[0].Severity == diag.SeverityError && found[1].Severity == diag.SeverityError
}

// TestDecisionWorkThatRunsOver: a file that is over the budget gets the two errors, every time.
func TestDecisionWorkThatRunsOver(t *testing.T) {
	texts := map[string]string{
		"targets that pass credentials for many streams": repeatedly("resources:\n", "  r#: {type: stream}\n", 9000) + repeatedly("targets:\n", "  t#: {runtime: docker-compose, creds_passthrough: true}\n", 9000),
		"many findings and one very long name":           withKind(9000) + "  ? " + strings.Repeat("a", 200_000) + "\n  : {}\n",
	}
	for _, name := range someOf(sortedKeys(texts)) {
		text := texts[name]
		for range timesOver {
			if c := costOf(t, text); !isTheOverrun(c.found) {
				t.Fatalf("%s: %d steps, found %v", name, c.steps, codes(c.found))
			}
		}
		if _, answers := answersOf(t, text, maxWork, timesOver); len(answers) != 1 {
			t.Errorf("%s: %d answers", name, len(answers))
		}
	}
}

// growing is a kind of file that grows with n.
type growing struct {
	name string
	n    int
	text func(n int) string
}

// growingFiles have questions and bindings that grow apart and together. Twice the n still fits
// a file of 200 KB.
var growingFiles = []growing{
	{"questions of an entry that stays", 2500, func(n int) string { return asksForQueues(1, 1, 50, n) }},
	{"an entry with questions that stay", 3000, func(n int) string { return asksForQueues(1, 1, n, 5) }},
	{"an entry and its questions", 1500, func(n int) string { return asksForQueues(1, 1, n, n) }},
	{"an entry and its questions on five targets", 1500, func(n int) string { return asksForQueues(1, 5, n, n) }},
	{"five entries and their questions", 430, func(n int) string { return asksForQueues(5, 1, n, n) }},
	{"five entries and their questions on five targets", 430, func(n int) string { return asksForQueues(5, 5, n, n) }},
	{"entries with questions", 280, func(n int) string { return asksForQueues(n, 2, 20, 5) }},
	{"targets that run five entries with questions", 600, func(n int) string { return asksForQueues(5, n, 20, 20) }},
	{"bindings that leave one name", 1100, func(n int) string { return layouts[1].text(n, nil) }},
	{"bindings that leave one name, the last blocked", 1100, func(n int) string { return layouts[1].text(n, map[int]tailOfBinding{n: tailKept}) }},
	{"entries that each have a binding of the name", 600, func(n int) string { return layouts[0].text(n, map[int]tailOfBinding{n: tailKept}) }},
	{"secrets that take one name and others that leave it", 800, func(n int) string {
		return "name: s\nentries: {e0: {uses: [" + repeatedly("last", ", a#, b#", n) + "]}}\n" +
			repeatedly("secrets:\n  last: {from: env, name: HELD}\n", "  a#: {from: env, path: HELD}\n  b#: {from: env, name: HELD, path: NEXT#}\n", n) + placedAlike([]string{"e0"})
	}},
	{"secrets that take one name from one another", 1200, func(n int) string { return chainOf(n, tailInRing) }},
	{"wagons that ask for their entry", 1300, func(n int) string {
		return "name: s\n" + repeatedly("resources:\n", "  r#: {type: kv}\n", n) + "entries:\n  e0: {uses: " + items("r#", n) + "}\n  e1: {uses: [r0]}\n  e2: {}\n" +
			repeatedly("seams:\n", "  S#: {impl: x, uses: [r#]}\n", n) + "targets: {dev: {runtime: docker-compose, entries: " + eachPlaced(3) + "}}\n"
	}},
}

// TestDecisionWorkGrowsWithTheFile: twice the file takes no more than two and a half times the
// steps, and not much more memory than twice.
func TestDecisionWorkGrowsWithTheFile(t *testing.T) {
	for _, g := range someOf(growingFiles) {
		t.Run(g.name, func(t *testing.T) { growsWithTheFile(t, g) })
	}
}

func growsWithTheFile(t *testing.T, g growing) {
	t.Helper()
	const mostText = 200 << 10
	if formerPlan(g.text(6)) == nil {
		t.Errorf("the old parser refuses\n%s", g.text(6))
	}
	if size := len(g.text(2 * g.n)); size > mostText {
		t.Errorf("a file of %d bytes", size)
	}
	one, two := costOf(t, g.text(g.n)), costOf(t, g.text(2*g.n))
	t.Logf("%d and twice that, %d and %d bytes of text: %d and %d steps, %.2f times; %d and %d KB made, %.2f times; %v and %v", g.n, len(g.text(g.n)), len(g.text(2*g.n)),
		one.steps, two.steps, float64(two.steps)/float64(one.steps), one.bytes>>10, two.bytes>>10, float64(two.bytes)/float64(one.bytes), one.took, two.took)
	if tooLarge(one.found) || tooLarge(two.found) {
		t.Errorf("more than the budget: at %d %t, at twice that %t", g.n, tooLarge(one.found), tooLarge(two.found))
		return
	}
	if float64(two.steps) > 2.5*float64(one.steps) {
		t.Errorf("%d steps, and %d for twice the file", one.steps, two.steps)
	}
	if float64(two.bytes) > 2.7*float64(one.bytes) {
		t.Errorf("%d bytes are made, and %d for twice the file", one.bytes, two.bytes)
	}
}
