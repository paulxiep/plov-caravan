package fate

import (
	"fmt"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
)

// A group that is not settled is told without anything that would need one, whatever the reason.
// One reason is that the rounds are at their limit. The files here come to rest just below it, at it
// and just above.

const decWagon = "/seams/W/uses"

// decAtLimit are files of the deep family by the rounds that the wagon's finding takes: the
// largest that are below the limit, those at it, and the smallest that are above.
func decAtLimit(t testing.TB) (files []decDeepFile) {
	t.Helper()
	limit, below := roundLimitOf(), decDeepFile{}
	for n := 1; n <= 1000; n++ {
		one := decDeepFile{n: n, text: decDeep(n, 2, false)}
		f := decOfTree(t, read(t, one.text).Tree)
		one.rounds = f.bounds(f.numberOf(t, decWagon), 0).rounds
		switch {
		case one.rounds < limit:
			below = one
		case one.rounds == limit:
			files = append(files, one)
		default:
			return append(append([]decDeepFile{below}, files...), one)
		}
	}
	t.Fatalf("no file takes more than %d rounds", limit)
	return nil
}

type decDeepFile struct {
	n, rounds int
	text      string
}

// decOwnConflict is how the finding of a wagon tells one conflict of its own before the clause.
func decOwnConflict(entry, holder string) string {
	return fmt.Sprintf(`the entry %q gets a name that this change would give it from the secret %q now`, entry, holder)
}

// TestDecisionAtTheRoundLimit: up to the limit there is the group, and above it the finding says that
// it could not be determined. The offers are the same on both sides.
func TestDecisionAtTheRoundLimit(t *testing.T) {
	files := decAtLimit(t)
	if len(files) < 2 || files[0].rounds == 0 {
		t.Fatalf("no file below the limit: %+v", files)
	}
	for _, c := range files {
		name := fmt.Sprintf("%d changes one after another, %d rounds of %d", c.n, c.rounds, roundLimitOf())
		t.Run(name, func(t *testing.T) {
			cut := c.rounds > roundLimitOf()
			s := checked(t, c.text)
			of := told(t, s, "wagon-uses dropped "+decWagon)
			v, _ := namesHeld(of.verdict)
			if v == nil || v.chain == nil {
				t.Fatalf("nothing is decided of a group: %s", of.hint())
			}
			if (v.chain.end == endsUnsettled) != cut || (openWhyOf(v.chain) == decOpenByLimit) != cut {
				t.Errorf("the end is %d, open for %d, and cut off is %t", v.chain.end, openWhyOf(v.chain), cut)
			}
			if took := roundsOf(v.chain); took != min(c.rounds, roundLimitOf()) {
				t.Errorf("it took %d rounds", took)
			}
			if len(of.offers) != 0 {
				t.Errorf("an offer that is withheld is shown: %+v", of.offers)
			}
			// With a limit of its own a call goes as many rounds as it needs, or as many as it may.
			for limit := max(1, c.rounds-2); limit <= c.rounds+2; limit++ {
				if m := groupMeasureOf(t, c.text, limit); m.rounds != min(c.rounds, limit) || m.steps > m.bound {
					t.Errorf("with a limit of %d: %+v", limit, m)
				} else if m.bound != decForm(m, limit) {
					t.Errorf("with a limit of %d %s: %d, and %d follows", limit, decNotTheForm, m.bound, decForm(m, limit))
				}
			}
			plain := unversionedOf(t, c.text)
			asks := newLoaderAsks(t, c.text)
			hidden := asks.answers(t)
			if codes(plain)[diag.DefinitionTooLarge.String()] > 0 || hidden[decWagon] == "" {
				t.Fatal("not the ordinary report")
			}
			for _, hint := range []string{hintIn(t, plain, decWagon), hidden[decWagon]} {
				if cut {
					for _, wrong := range decOpenWrong(hint) {
						t.Errorf("%s: %s", wrong, shortened(hint))
					}
				} else if !strings.Contains(hint, inOneGo) || strings.Contains(hint, "could not determine") {
					t.Errorf("a group that is settled is not told: %s", shortened(hint))
				}
			}
			if cut && !strings.HasPrefix(hintIn(t, plain, decWagon), `the entry "api" gets a name that this change would give it from the secret `) {
				t.Errorf("its own conflict is not told first: %s", shortened(hintIn(t, plain, decWagon)))
			}
			// Another group in the same file is told as it is alone, and so is this one, wherever it stands.
			beside := "  start: {from: env, path: HELD}\n  m: {from: env, name: HELD, path: OTHER}\n"
			alone := "name: s\nentries: {left: {uses: [start, m]}}\nsecrets:\n" + beside + placedAlike([]string{"left"})
			want := hintIn(t, unversionedOf(t, alone), "/secrets/start/path")
			for _, many := range []int{0, 60, 130} {
				filler := repeatedly("", "  filler#: {from: env, path: FILLED#}\n", many)
				text := strings.Replace(strings.Replace(c.text, "entries:\n", "entries:\n  left: {uses: [start, m]}\n", 1), "secrets:\n", "secrets:\n"+beside+filler, 1)
				found := unversionedOf(t, text)
				if hint := hintIn(t, found, "/secrets/start/path"); hint != want {
					t.Errorf("another group is told as %s\nand alone as %s", hint, want)
				}
				if hint := hintIn(t, found, decWagon); withoutAsked(hint) != withoutAsked(hintIn(t, plain, decWagon)) {
					t.Errorf("among %d others: %s", many, shortened(hint))
				}
			}
			if len(decChangesOf(s)) <= 60 {
				h := newHeldOutcomes()
				h.look(t, noRandom(), c.text, func(*handFile) string { return "deep" })
				h.report(t)
			}
		})
	}
}

func decChangesOf(s step) (out []string) {
	for _, f := range s.found {
		if knownRows[f.row.id] {
			out = append(out, label(f))
		}
	}
	return out
}

// decUnsettled are files with a finding for each reason that a group is not settled for.
func decUnsettled(t testing.TB) map[string]struct {
	text string
	why  int
} {
	t.Helper()
	type open = struct {
		text string
		why  int
	}
	files := map[string]open{}
	for _, c := range handGroups {
		if w := c.of[0]; w.end == endsUnsettled {
			files[c.name] = open{c.text, w.why}
		}
	}
	above := decAtLimit(t)
	files["the round limit"] = open{above[len(above)-1].text, decOpenByLimit}
	return files
}

// decWithMoreOfAPI gives the wagon n more things whose names others have in api, which are free to leave them.
func decWithMoreOfAPI(t testing.TB, text string, n int) string {
	t.Helper()
	out, wagon, api := []string{}, false, false
	for _, line := range strings.SplitAfter(text, "\n") {
		if strings.HasPrefix(line, "  W: {impl: x") || strings.HasPrefix(line, "seams: {W: {impl: x") {
			line, wagon = strings.Replace(line, "uses: [", "uses: ["+repeatedly("", "g#, ", n), 1), true
		}
		if strings.Contains(line, "api: {") && strings.Contains(line, "uses: [") {
			line, api = strings.Replace(line, "uses: [", "uses: ["+repeatedly("", "h#, ", n), 1), true
		}
		out = append(out, line)
		if strings.HasPrefix(line, "secrets:") {
			out = append(out, repeatedly("", "  g#: {from: env, name: G#}\n  h#: {from: env, name: G#, path: H#}\n", n))
		}
	}
	if !wagon || !api {
		t.Fatalf("no wagon to add to in\n%s", text)
	}
	return strings.Join(out, "")
}

// TestDecisionThatIsNotSettled: for each reason, and however many conflicts there are to tell and
// others to return, a hint says no word that needs a group.
func TestDecisionThatIsNotSettled(t *testing.T) {
	files := decUnsettled(t)
	reasons := map[int]bool{}
	for name, c := range files {
		reasons[c.why] = true
		t.Run(name, func(t *testing.T) {
			for _, more := range []int{0, 1, 2, 3, 9, 10, 11, 40} {
				text := strings.Replace(c.text, "secrets: {", "secrets:\n  {", 1)
				if strings.Contains(text, "secrets:\n  {") {
					text = decBlockSecrets(text)
				}
				text = decWithMoreOfAPI(t, text, more)
				if formerPlan(text) == nil {
					t.Fatalf("the old parser refuses\n%s", text)
				}
				of := told(t, checked(t, text), "wagon-uses dropped "+decWagon)
				v, _ := namesHeld(of.verdict)
				if v == nil || v.chain == nil || v.chain.end != endsUnsettled || openWhyOf(v.chain) != c.why || v.chain.at.cell != (cell{}) || besideOf(v.chain) != nil || len(mootOf(v.chain)) > 0 {
					t.Errorf("%d more: %+v", more, v)
				}
				for _, others := range []int{0, 60} {
					text := strings.Replace(text, "secrets:\n", "secrets:\n"+repeatedly("", "  filler#: {from: env, path: FILLED#}\n", others), 1)
					asks := newLoaderAsks(t, text)
					for how, hint := range map[string]string{"without a version": decHintAt(unversionedOf(t, text), decWagon), "without a cut": hintIn(t, checkOf(t, text), decWagon), "with a version": hintOf(t, text, decWagon), "with a version, among those returned": asks.answers(t)[decWagon]} {
						if hint == "" && more == 40 && others > 0 && how != "without a cut" {
							continue // it is not among those that are returned
						}
						for _, wrong := range decOpenWrong(hint) {
							t.Errorf("%d more, %d others, %s, %s: %s", more, others, how, wrong, shortened(hint))
						}
					}
				}
			}
		})
	}
	if len(reasons) != 4 {
		t.Errorf("only %d reasons", len(reasons))
	}
	// The smallest one is held to every word.
	const never = "no set can be the group"
	if hint := told(t, checked(t, files[never].text), "wagon-uses dropped "+decWagon).hint(); !strings.HasPrefix(hint, decOwnConflict("api", "v")+decOpenClause) {
		t.Errorf("%s", hint)
	}
}

// decHintAt is the hint of a finding, or nothing where it is not among those that are returned.
func decHintAt(found diag.Diagnostics, pointer string) string {
	for _, d := range found {
		if d.Pointer == pointer {
			return d.Hint
		}
	}
	return ""
}

// decBlockSecrets writes secrets that stand in one line in a line for each.
func decBlockSecrets(text string) string {
	head, rest, _ := strings.Cut(text, "secrets:\n  {")
	list, tail, _ := strings.Cut(rest, "}}\n")
	return head + "secrets:\n  " + strings.ReplaceAll(list, "}, ", "}\n  ") + "}\n" + tail
}

// TestDecisionRoundsOfDeepFiles: how many rounds the deep family takes grows with its size, one for
// each two that follow one another, and a chain behind it adds none.
func TestDecisionRoundsOfDeepFiles(t *testing.T) {
	for _, n := range []int{3, 5, 9, 17, 33, 65, 129, 257} {
		text := decDeep(n, 0, false)
		f := decOfTree(t, read(t, text).Tree)
		b := f.bounds(f.numberOf(t, decWagon), 0)
		others := -1 // not counted
		for i := range f.changes {
			if i != f.numberOf(t, decWagon) && n <= 33 && f.waits(i) {
				others = max(others, f.bounds(i, 0).rounds)
			}
		}
		t.Logf("%d one after another, %d bytes: %d rounds in a part of %d changes; other findings of it take up to %d (-1 is not counted)", n, len(text), b.rounds, b.largest, others)
		behind := decOfTree(t, read(t, decDeep(n, 20, false)).Tree)
		if b.rounds != (n+3)/2 || behind.bounds(behind.numberOf(t, decWagon), 0).rounds != b.rounds {
			t.Errorf("%d one after another: %d rounds", n, b.rounds)
		}
	}
}
