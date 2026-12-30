package fate

import (
	"fmt"
	"math/rand"
	"os"
	"slices"
	"strings"
	"testing"
)

// The work for the groups of a file is held to a bound that follows from what the file has, and not
// to files that were slow once. The product says what it counted, and here that is held to the form
// that the bound has to have and to a count of its own.

// decForm is the bound as it is ruled, worked out from the measure: no two sizes of the file are
// multiplied, only one with the rounds. Each size is summed over the batches, and what is open is
// summed over the tries of each finding.
func decForm(m groupMeasure, limit int) int {
	return 16*(m.nodes+m.deps) + 4*m.ringDeps + 4*limit*m.mixedDeps + 6*m.openDeps + 4*m.knotDeps
}

const decNotTheForm = "the bound is not the one that follows from the measure"
const decNotThoseThatWait = "the findings that are worked out are not those that wait for another change"

// decBatches is over how many batches the sizes of a measure are summed: 128 findings are in one.
func decBatches(m groupMeasure) int { return max(1, (m.roots+127)/128) }

// decMostPerThing is how much there can be in the graph of a batch for each thing of the count here. A
// receipt stands at one name of one entry and has one source. So besides itself there can be that the
// source reaches the entry, what is asked for at that name, and what leaves it: four, with a link from
// each to the next. What brings, names or ends it is stored with it and once more where it is asked
// for. That is no more than 4 + 4 + 2 for each such change, and here it counts as 2 + 1 for each.
const decMostPerThing = 4

// decShare is how much of the graph of a batch there is for each thing of the count here.
func decShare(m groupMeasure, f *decFile) float64 {
	nodes, deps := f.size()
	return float64(m.nodes+m.deps) / float64(decBatches(m)*max(1, nodes+deps))
}

// decMeasureWrong says what cannot be of a measure, where the rounds are those that are counted here.
func decMeasureWrong(m groupMeasure, f *decFile, rounds int) (wrong []string) {
	waiting := 0
	for i := range f.changes {
		if f.waits(i) {
			waiting++
		}
	}
	nodes, deps := f.size()
	switch {
	case (m.roots > 0) != (waiting > 0) || m.roots > waiting:
		return []string{decNotThoseThatWait}
	case waiting == 0:
		return nil
	case m.steps <= 0 || m.bound <= 0 || m.nodes <= 0 || m.deps <= 0:
		return []string{"nothing is measured"}
	}
	if m.steps > m.bound {
		wrong = append(wrong, "the steps are more than the bound")
	}
	if m.bound != decForm(m, roundLimitOf()) {
		wrong = append(wrong, decNotTheForm)
	}
	if m.rounds != min(rounds, roundLimitOf()) {
		wrong = append(wrong, "the most rounds are others")
	}
	if m.nodes+m.deps > decMostPerThing*decBatches(m)*(nodes+deps) {
		wrong = append(wrong, "what is gone through is far more than the file has")
	}
	if m.ringDeps+m.mixedDeps > m.nodes+m.deps {
		wrong = append(wrong, "the rings have more than all has")
	}
	return wrong
}

// mostRounds are the most that a finding of a file takes, without the limit.
func (f *decFile) mostRounds() (rounds int) {
	for i := range f.changes {
		if f.waits(i) {
			rounds = max(rounds, f.bounds(i, 0).rounds)
		}
	}
	return rounds
}

// TestDecisionBoundOfEveryFile: the bound holds for the files of the searches that do not ask for a
// measure themselves, and for those that are made by hand.
func TestDecisionBoundOfEveryFile(t *testing.T) {
	for _, g := range []struct {
		name string
		seed int64
		text func(*rand.Rand) string
	}{
		{"any names", 71, familyFile}, {"any names, others", 83, familyFile}, {"branches that meet", 97, wovenFile},
		{"wagons", 105, wagonFile}, {"wagons, others", 106, wagonFile}, {"rings", 107, decRingFile},
	} {
		t.Run(g.name, func(t *testing.T) {
			t.Parallel()
			r, faults, held, most := rand.New(rand.NewSource(g.seed)), wrongs{}, 0, 0.0
			for range filesOfDecisions {
				text := g.text(r)
				if formerPlan(text) == nil {
					continue
				}
				held++
				f, m := decOfText(t, text), groupMeasureOf(t, text, 0)
				most = max(most, decShare(m, f))
				for _, wrong := range decMeasureWrong(m, f, f.mostRounds()) {
					faults.add(fmt.Sprintf("%s\n# %+v", text, m), "%s", wrong)
				}
			}
			t.Logf("%d files, and at most %.2f in the graph for each thing here", held, most)
			faults.report(t)
		})
	}
	t.Run("by hand", func(t *testing.T) {
		faults := wrongs{}
		for _, text := range filesToAsk(t) {
			f, m := decOfText(t, text), groupMeasureOf(t, text, 0)
			for _, wrong := range decMeasureWrong(m, f, f.mostRounds()) {
				faults.add(fmt.Sprintf("%s\n# %+v", text, m), "%s", wrong)
			}
		}
		faults.report(t)
	})
}

// TestDecisionBoundOfLargeFiles: it holds for each large family, and what it grows with is in the
// file and not made of two of its sizes.
func TestDecisionBoundOfLargeFiles(t *testing.T) {
	type large struct {
		name  string
		texts []string // each larger than the first
	}
	var files []large
	for _, f := range decFamilies {
		one := large{name: f.name}
		for _, at := range f.atFour() {
			one.texts = append(one.texts, f.text(at[0]/2, at[1]/2, false))
		}
		files = append(files, one)
	}
	for _, g := range slices.Concat(filesOfGroups, sharedFiles, growingFiles) {
		files = append(files, large{g.name, []string{g.text(g.n / 2), g.text(g.n)}})
	}
	some := someOf(files)
	for _, one := range some[:min(len(some), filesOfTheBound)] {
		t.Run(one.name, func(t *testing.T) {
			var first groupMeasure
			for i, text := range one.texts {
				m := groupMeasureOf(t, text, 0)
				t.Logf("%d bytes: %+v", len(text), m)
				f := decOfTree(t, read(t, text).Tree)
				waiting := slices.ContainsFunc(decIndexes(f.changes), f.waits)
				if (m.roots > 0) != waiting {
					t.Errorf("%d findings are worked out, and that some wait is %t", m.roots, waiting)
				}
				if m.steps > m.bound {
					t.Errorf("%d steps, and the bound is %d", m.steps, m.bound)
				}
				if m.bound != decForm(m, roundLimitOf()) {
					t.Errorf("%s: it is %d, and %d follows", decNotTheForm, m.bound, decForm(m, roundLimitOf()))
				}
				nodes, deps := f.size()
				t.Logf("%.2f in the graph for each thing here, in %d batches", decShare(m, f), decBatches(m))
				if decShare(m, f) > decMostPerThing {
					t.Errorf("%d nodes and %d dependences, and the file has %d and %d", m.nodes, m.deps, nodes, deps)
				}
				if i == 0 {
					first = m
					continue
				}
				times := float64(len(text)) / float64(len(one.texts[0]))
				if float64((m.nodes+m.deps)*decBatches(first)) > 1.35*times*float64((first.nodes+first.deps)*decBatches(m)) {
					t.Errorf("%.2f times the text has %d nodes and %d dependences, and before %d and %d", times, m.nodes, m.deps, first.nodes, first.deps)
				}
			}
		})
	}
}

func decIndexes[T any](all []T) []int {
	out := make([]int, len(all))
	for i := range out {
		out[i] = i
	}
	return out
}

// decRingFile makes a ring that goes to and fro, some of whose links go somewhere else.
func decRingFile(r *rand.Rand) string {
	n := 2 + r.Intn(4)
	d := decText{turned: r.Intn(2) == 0}
	name := func() string { return []string{"X", "Z"}[r.Intn(2)] + decimal(r.Intn(n)) }
	or := func(chance int, one, other string) string {
		if r.Intn(100) < chance {
			return other
		}
		return one
	}
	var brought, holds []string
	for i := range n {
		next := (i + 1) % n
		s, w, u := d.id("s", i), d.id("w", i), d.id("u", i)
		l, m := []string{w, u}, []string{u, d.id("s", next)}
		if r.Intn(4) == 0 {
			l = append(l, d.id("s", r.Intn(n)))
		}
		if r.Intn(4) == 0 {
			m = append(m, d.id("w", r.Intn(n)))
		}
		slices.Sort(l)
		slices.Sort(m)
		d.entry(d.id("l", i), slices.Compact(l)...)
		d.entry(d.id("m", i), slices.Compact(m)...)
		d.secret(s, "X"+decimal(i), or(25, "F"+decimal(i), name()))
		d.secret(w, "X"+decimal(i), or(15, "Z"+decimal(i), name()))
		d.secret(u, "Z"+decimal(i), or(15, "X"+decimal(next), name()))
		brought = append(brought, s)
		if r.Intn(8) > 0 {
			holds = append(holds, w)
		}
	}
	if r.Intn(2) == 0 {
		d.secret("t", "X"+decimal(r.Intn(n)), "")
		brought = append(brought, "t")
	}
	d.wagon("W", "api", brought...)
	d.entry("api", holds...)
	return d.text("api")
}

// TestDecisionInRings holds files with such rings to the editor, the count and all sets there are.
func TestDecisionInRings(t *testing.T) {
	const parts = 4
	for part := range parts {
		t.Run(fmt.Sprintf("part %d", part+1), func(t *testing.T) {
			t.Parallel()
			r, h, accepted := rand.New(rand.NewSource(int64(111+part))), newHeldOutcomes(), 0
			for range filesOfDecisions / (2 * parts) {
				if text := decRingFile(r); formerPlan(text) != nil {
					accepted++
					h.look(t, r, text, func(*handFile) string { return "rings" })
				}
			}
			t.Logf("the old parser accepts %d of %d files", accepted, filesOfDecisions/(2*parts))
			h.report(t)
			n := h.way("rings")
			if filesOfDecisions > 1000 && (n.why[decOpenForNone] == 0 || n.why[decOpenForSeveral] == 0 || n.why[decOpenForMany] == 0 || len(n.rounds) < 4) {
				t.Error("too few to show anything")
			}
		})
	}
}

// TestDecisionRoundsOfRealFiles: how many rounds the findings of files that people wrote take.
func TestDecisionRoundsOfRealFiles(t *testing.T) {
	texts := map[string]string{}
	for _, name := range []string{"invoice-parse-bootstrap", "invoice-parse-two-seams"} {
		data, err := os.ReadFile("../resolve/testdata/unversioned/" + name + ".yaml")
		if err != nil {
			t.Fatal(err)
		}
		texts[name] = string(data)
	}
	for _, name := range sortedKeys(texts) {
		f := decOfTree(t, read(t, texts[name]).Tree)
		waiting := 0
		for i := range f.changes {
			if f.waits(i) {
				waiting++
			}
		}
		t.Logf("%s: %d changes %q, %d wait for others, the most rounds are %d", name, len(f.changes), f.changes, waiting, f.mostRounds())
		if f.mostRounds() > roundLimitOf() {
			t.Errorf("%s: a finding is cut off", name)
		}
	}
}

// decOfText reads a file of any size, or a small one from its findings where its resources take names.
func decOfText(t testing.TB, text string) *decFile {
	t.Helper()
	if strings.Contains(text, "type: cache") || strings.Contains(text, "type: bucket") {
		return changesByHand(t, checked(t, text)).byParts()
	}
	return decOfTree(t, read(t, text).Tree)
}
