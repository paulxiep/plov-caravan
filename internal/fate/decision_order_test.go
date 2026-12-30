package fate

import (
	"maps"
	"math/rand"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/bound"
	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/load"
	"github.com/paulxiep/caravan/internal/structure"
)

// An answer is the same whatever else is asked, in which order, and however often.

// loaderAsks are the parts of a file with a version that the loader asks to be advised about, and those
// are the ones it returns.
type loaderAsks struct {
	value    any
	plain    func(string, bool) bool
	pointers []string
}

func newLoaderAsks(t testing.TB, text string) loaderAsks {
	t.Helper()
	var asks loaderAsks
	var rules *Hints
	_, found := load.Definition("caravan.yaml", []byte("caravan: '0.1'\n"+text), func(a structure.Asked) (hint, key string) {
		if rules == nil {
			rules = HintsOf(a.Value, a.Plain)
		}
		if a.Advise {
			asks.value, asks.plain, asks.pointers = a.Value, a.Plain, append(asks.pointers, a.Pointer)
		}
		return rules.Hint(a.Pointer, false)
	})
	if len(found) == 0 || len(asks.pointers) == 0 {
		t.Fatalf("the loader finds %d faults and asks about %d in\n%.500s", len(found), len(asks.pointers), text)
	}
	return asks
}

// hints is the source of the answers that the loader has, with a budget.
func (a loaderAsks) hints(budget int) *Hints {
	h := HintsOf(a.value, a.plain)
	returnedAre(h, a.pointers)
	budgetOf(h, budget)
	return h
}

func (a loaderAsks) answers(t testing.TB) map[string]string {
	t.Helper()
	return answersIn(a.hints(maxWork), a.pointers)
}

func answersIn(h *Hints, pointers []string) map[string]string {
	out := map[string]string{}
	for _, pointer := range pointers {
		out[pointer], _ = h.Hint(pointer, true)
	}
	return out
}

func withoutAsked(hint string) string { return strings.ReplaceAll(hint, wordsOfAsked, "") }

// filesToAsk have groups of all kinds.
func filesToAsk(t testing.TB) map[string]string {
	t.Helper()
	files := map[string]string{"a wagon that another finding asks for": brings(0, 0), "more than are returned": brings(10, 150), "a pair for each of many": sharedPairFile(40, 40, true)}
	for _, c := range handGroups {
		files[c.name], files[c.name+", turned round"] = c.text, turnedRound(c.text, c.ids)
	}
	for _, c := range decAtLimit(t) {
		files["rounds "+decimal(c.rounds)+" and changes "+decimal(c.n)] = c.text
	}
	r := rand.New(rand.NewSource(106))
	for i := range 200 / oneIn {
		if text := wagonFile(r); formerPlan(text) != nil {
			files["wagons "+decimal(i)] = text
		}
	}
	return files
}

// TestDecisionInAnyOrder asks for the hints of a file with a version forward, backward and twice, one
// alone and one that is not among those returned.
func TestDecisionInAnyOrder(t *testing.T) {
	groups, compared := 0, 0
	for name, text := range filesToAsk(t) {
		asks := newLoaderAsks(t, text)
		forward := asks.answers(t)
		back, h := slices.Clone(asks.pointers), asks.hints(maxWork)
		slices.Reverse(back)
		for _, turn := range [][]string{back, asks.pointers, back} {
			if again := answersIn(h, turn); !maps.Equal(forward, again) {
				t.Errorf("%s: other hints in another order or the second time\n%s", name, text)
			}
		}
		for _, pointer := range asks.pointers {
			compared++
			if strings.Contains(forward[pointer], inOneGo) {
				groups++
			}
			one := asks
			one.pointers = []string{pointer}
			none := HintsOf(asks.value, asks.plain)
			outside, _ := none.Hint(pointer, true)
			for who, hint := range map[string]string{"returned alone": one.answers(t)[pointer], "with nothing known to be returned": outside} {
				if hint != withoutAsked(forward[pointer]) {
					t.Errorf("%s, %s %s:\n%s\nand among all\n%s\nof\n%s", name, pointer, who, hint, forward[pointer], text)
				}
			}
		}
		if t.Failed() {
			return
		}
	}
	t.Logf("%d hints, %d of groups", compared, groups)
	if groups < 50/oneIn {
		t.Error("too few to show anything")
	}
}

// TestDecisionAmongOthers: a hint is the same where 1 or 99 others are returned with it, or more are not.
func TestDecisionAmongOthers(t *testing.T) {
	for _, pointer := range []string{"/secrets/start/path", "/secrets/m/path"} {
		var plain, withheld string
		for i, others := range []int{0, 1, 30, 95, 96, 97, 300} {
			text := brings(0, others)
			hint, hidden := withoutAsked(hintIn(t, unversionedOf(t, text), pointer)), withoutAsked(newLoaderAsks(t, text).answers(t)[pointer])
			if i == 0 {
				plain, withheld = hint, hidden
			}
			if hint != plain || hidden != withheld || hint == "" || hidden == "" {
				t.Errorf("%s with %d others:\n%s\n%s\nand alone\n%s\n%s", pointer, others, hint, hidden, plain, withheld)
			}
		}
	}
	// The findings before it take its place among those that are worked out together.
	alone := hintIn(t, unversionedOf(t, brings(0, 0)), "/secrets/start/path")
	for _, before := range []int{1, 62, 63, 64, 65, 90} {
		if hint := hintIn(t, unversionedOf(t, brings(before, 0)), "/secrets/start/path"); hint != alone {
			t.Errorf("behind %d others: %s\nand alone %s", before, hint, alone)
		}
	}
}

// TestDecisionOfBothCalls: Check and Unversioned say the same of a finding that both return.
func TestDecisionOfBothCalls(t *testing.T) {
	both := 0
	for name, text := range filesToAsk(t) {
		type at struct{ code, pointer, message string }
		all := map[at]string{}
		for _, d := range checkOf(t, text) {
			all[at{d.Code, d.Pointer, d.Message}] = d.Hint
		}
		found := unversionedOf(t, text)
		for _, d := range found {
			hint, there := all[at{d.Code, d.Pointer, d.Message}]
			if !there {
				if d.Code != diag.DefinitionVersionMissing.String() && d.Code != diag.DefinitionFindingsCut.String() {
					t.Errorf("%s: only one of the calls has %s %s", name, d.Code, d.Pointer)
				}
				continue
			}
			both++
			if withoutAsked(hint) != withoutAsked(d.Hint) || len(found) < bound.Most && hint != d.Hint {
				t.Errorf("%s, %s:\n%s\nand\n%s", name, d.Pointer, hint, d.Hint)
			}
		}
	}
	t.Logf("%d findings of both calls", both)
}

// TestDecisionWithTheIdsTurnedRound: with the ids in the other order a hint names the same things, for
// files in which no choice goes by the order.
func TestDecisionWithTheIdsTurnedRound(t *testing.T) {
	named := func(hint string) []string {
		var ids []string
		for i, part := range strings.Split(hint, `"`) {
			if i%2 == 1 {
				ids = append(ids, part)
			}
		}
		slices.Sort(ids)
		return ids
	}
	for _, c := range handGroups {
		if c.ids == "" || slices.ContainsFunc(c.of, func(g handGroup) bool { return g.end == endsUnsettled }) {
			continue
		}
		turned := turnedRound(c.text, c.ids)
		one, other := checked(t, withNames(c.text)), checked(t, turned)
		for _, w := range c.of {
			rowOf := func(s step, pointer string) string {
				i := slices.IndexFunc(s.found, func(f finding) bool { return f.diagnostic.Pointer == pointer })
				if i < 0 {
					t.Fatalf("no finding at %s", pointer)
				}
				return s.told[i].hint()
			}
			hint, back := rowOf(one, w.root), turnedRound(rowOf(other, turnedRound(w.root, c.ids)), c.ids)
			if !slices.Equal(named(hint), named(back)) {
				t.Errorf("%s, %s:\n%s\nand turned round\n%s", c.name, w.root, hint, back)
			}
		}
	}
}

// decGroupTold says whether a hint tells of what changes together, or that this could not be determined.
func decGroupTold(hint string) bool {
	return slices.ContainsFunc([]string{inOneGo, toldNotEnough, toldNotKnown, decOpenClause}, func(words string) bool { return strings.Contains(hint, words) })
}

// decWithoutGroups says what is wrong with a hint of a call that had no work left for the groups, by the
// one that it has with work to spare: only the group is gone.
func decWithoutGroups(full, hint string) string {
	switch {
	case !decGroupTold(full) && hint != full:
		return "a hint that needs no group is another one"
	case decGroupTold(full) && len(decOpenWrong(hint)) > 0:
		return strings.Join(decOpenWrong(hint), ", ")
	}
	return ""
}

// decAtTheBudget are files in which findings wait for others, and some that only ask much.
func decAtTheBudget() map[string]string {
	return map[string]string{
		"a pair for each of many": sharedPairFile(200, 200, true), "chains to one name": twoChainsToOneName(60, 60),
		"more than are returned": brings(10, 150), "wagons": wagonsBehindAChain(30),
	}
}

// TestDecisionAtTheBudget: with a version every hint that is asked for is the whole one as long as the
// work lasts. Where it ends in that for the groups only these are gone, all of them, and where it ends
// before, every hint is the rule alone. The order in which they are asked for is nothing to that.
func TestDecisionAtTheBudget(t *testing.T) {
	for name, text := range decAtTheBudget() {
		asks := newLoaderAsks(t, text)
		h := asks.hints(maxWork)
		full := answersIn(h, asks.pointers)
		taken, rules := maxWork-leftOf(h), map[string]string{}
		for _, pointer := range asks.pointers {
			rules[pointer], _ = h.Hint(pointer, false)
		}
		if maps.Equal(full, rules) || taken <= 0 {
			t.Errorf("%s: %d steps, and no hint is more than its rule", name, taken)
			continue
		}
		// The least budget with which more than the rules is told: all that has to be decided is, and nothing is left.
		low, high := 0, taken
		for high-low > 1 {
			if at := (low + high) / 2; maps.Equal(answersIn(asks.hints(at), asks.pointers), rules) {
				low = at
			} else {
				high = at
			}
		}
		back := slices.Clone(asks.pointers)
		slices.Reverse(back)
		for _, budget := range []int{taken + 1, taken, taken - 1, (high + taken) / 2, high, high - 1, 1} {
			for _, turn := range [][]string{asks.pointers, back} {
				h := asks.hints(budget)
				for range 2 {
					wrong, example := 0, ""
					for pointer, hint := range answersIn(h, turn) {
						var what string
						switch {
						case budget >= taken && hint != full[pointer]:
							what = "it is not the whole one"
						case budget < high && hint != rules[pointer]:
							what = "it is not the rule"
						case budget < taken && budget >= high:
							what = decWithoutGroups(full[pointer], hint)
						}
						if what != "" {
							wrong++
							example = pointer + ": " + what + ": " + hint
						}
					}
					if wrong > 0 {
						t.Errorf("%s: it takes %d steps, %d of them not for groups, and with %d %d of %d hints are others, as %.900s", name, taken, high, budget, wrong, len(turn), example)
					}
				}
				if budget < taken && budget >= high {
					decOpenByBudget(t, name, text, h)
				}
			}
		}
		t.Logf("%s: %d hints take %d steps, and %d without the groups", name, len(asks.pointers), taken, high)
	}
}

// decOpenByBudget holds the results themselves: what waits for others is open because the work ran out.
func decOpenByBudget(t *testing.T, name, text string, h *Hints) {
	t.Helper()
	seen := 0
	s := checked(t, text)
	for i, f := range s.found {
		of, there := counselOfHint(h, f.row, f.diagnostic.Pointer)
		if v, _ := namesHeld(of.verdict); there && v != nil && v.standing == needsTogether && v.decisive.via == nil {
			seen++
			if v.chain == nil || v.chain.end != endsUnsettled || openWhyOf(v.chain) != decOpenByWork || besideOf(v.chain) != nil || len(mootOf(v.chain)) > 0 || v.chain.at.cell != (cell{}) || !reflect.DeepEqual(of.offers, s.told[i].offers) {
				t.Errorf("%s: %s is not open because the work ran out, or its offers are others: %+v, %+v", name, label(f), v.chain, of.offers)
				return
			}
		}
	}
	if seen == 0 {
		t.Errorf("%s: no result is looked at", name)
	}
}

// TestDecisionBudgetOfTheReport is the same without a version: the report is kept with nothing left for the
// groups, and lost only where the work ends before it is made.
func TestDecisionBudgetOfTheReport(t *testing.T) {
	bare := func(found diag.Diagnostics) (out diag.Diagnostics) {
		for _, d := range found {
			d.Hint = ""
			out = append(out, d)
		}
		return out
	}
	withGroups := 0
	for name, text := range decAtTheBudget() {
		before, groups := groupStepsOf(t, text)
		full := unversionedWithin(t, text, maxWork)
		t.Logf("%s: %d findings, %d steps and %d for the groups", name, len(full), before, groups)
		if before <= 0 || tooLarge(full) {
			t.Errorf("%s: nothing is measured", name)
			continue
		}
		if groups > 0 {
			withGroups++
		}
		for _, budget := range []int{before, before + groups - 1, before + groups, before + groups + 1} {
			if budget < before {
				continue
			}
			found := unversionedWithin(t, text, budget)
			if !reflect.DeepEqual(bare(found), bare(full)) {
				t.Errorf("%s: with %d steps, of %d and %d, there are %d findings and not the same %d", name, budget, before, groups, len(found), len(full))
				continue
			}
			for i, d := range found {
				what := ""
				if budget >= before+groups && d.Hint != full[i].Hint {
					what = "it is not the whole one"
				} else if budget < before+groups {
					what = decWithoutGroups(full[i].Hint, d.Hint)
				}
				if what != "" {
					t.Errorf("%s: with %d steps, of %d and %d, the hint of %s: %s: %s", name, budget, before, groups, d.Pointer, what, d.Hint)
					break
				}
			}
		}
		if found := unversionedWithin(t, text, before-1); !tooLarge(found) || len(found) != 2 {
			t.Errorf("%s: with one step too few for the report there are %d findings, too large %t", name, len(found), tooLarge(found))
		}
	}
	if withGroups == 0 {
		t.Error("no file has groups")
	}
}
