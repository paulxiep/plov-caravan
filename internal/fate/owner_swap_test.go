package fate

import (
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/edit"
)

const swapInWeb = "b: {from: env, path: D}, d: {from: env, path: B}"

// The entry web has a swap, and api, which shares nothing with it, a question. The answer to
// that question changes nothing of what is said for web.
func TestSwapBesideAQuestionOfAnotherEntry(t *testing.T) {
	const text = "name: s\nentries: {api: {uses: [a, c, last]}, web: {uses: [b, d]}}\n" +
		"secrets: {a: {from: env, path: T}, last: {from: env, name: T}, c: {from: vault, path: A}, " + swapInWeb + "}\n" + twoPlaced
	all := []decision{changedWith("b"), changedWith("d"), ownedBy("a", `the secret "last"`)}
	before := ruledSo(t, "before the answer", text, all...)
	after := before.next(t, []edit.Edit{{Action: edit.Set, Pointer: "/secrets/c/from", Value: "env"}})
	for _, d := range append(all, changedWith("c")) {
		wants(t, told(t, after, d.finding), "after the answer, "+d.finding, d.offers, d.says, d.never)
	}
	for _, id := range []string{"b", "d"} {
		if was, is := told(t, before, pathOf(id)).hint(), told(t, after, pathOf(id)).hint(); was != is {
			t.Errorf("%s: before the answer\n%s\nand after it\n%s", id, was, is)
		}
	}
	followedSafely(t, "with the question", text)

	// The author changes both names by hand, before the answer or after it.
	swapped := func(s step) step {
		return s.next(t, []edit.Edit{
			remove("/secrets/b/path"), {Action: edit.Set, Pointer: "/secrets/b/name", Value: "D"},
			remove("/secrets/d/path"), {Action: edit.Set, Pointer: "/secrets/d/name", Value: "B"},
		})
	}
	first := swapped(before).next(t, []edit.Edit{{Action: edit.Set, Pointer: "/secrets/c/from", Value: "env"}})
	second := swapped(after)
	if where := differ(first.tree, second.tree); where != "" {
		t.Errorf("the two ways differ in %s", where)
	}
	if got, want := strings.Join(hintsOf(first), "\n"), strings.Join(hintsOf(second), "\n"); got != want {
		t.Errorf("the two ways are told\n%s\nand\n%s", got, want)
	}
	if twice := twiceIn(first.f); len(twice) > 0 {
		t.Errorf("twice are %v", twice)
	}
}

// Nor does a chain in api, however long it is and whether or not its end is free.
func TestSwapBesideAChainOfAnotherEntry(t *testing.T) {
	var said string
	for _, c := range []struct {
		name, uses, secrets string
		decisions           []decision
	}{
		{"no chain", "last", "last: {from: env, name: END}", nil},
		{"one before an owner", "l, last", "l: {from: env, path: END}, last: {from: env, name: END}", []decision{ownedBy("l", `the secret "last"`)}},
		{"two before an owner", "k, l, last", "k: {from: env, path: L}, l: {from: env, path: END}, last: {from: env, name: END}", []decision{changedWith("k"), ownedBy("l", `the secret "last"`)}},
		{"three before an owner", "j, k, l, last", "j: {from: env, path: K}, k: {from: env, path: L}, l: {from: env, path: END}, last: {from: env, name: END}", []decision{changedWith("j"), changedWith("k"), ownedBy("l", `the secret "last"`)}},
		{"three before a free name", "j, k, l", "j: {from: env, path: K}, k: {from: env, path: L}, l: {from: env, path: END}", []decision{changedWith("j"), changedWith("k"), offered("l")}},
	} {
		text := "name: s\nentries: {api: {uses: [" + c.uses + "]}, web: {uses: [b, d]}}\nsecrets: {" + swapInWeb + ", " + c.secrets + "}\n" + twoPlaced
		s := ruledSo(t, c.name, text, append(c.decisions, changedWith("b"), changedWith("d"))...)
		saysAlike(t, c.name, text, append(c.decisions, changedWith("b"), changedWith("d"))...)
		now := told(t, s, pathOf("b")).hint() + "\n" + told(t, s, pathOf("d")).hint()
		if said == "" {
			said = now
		} else if now != said {
			t.Errorf("%s: web is told\n%s\nand without a chain\n%s", c.name, now, said)
		}
		followedSafely(t, c.name, text)
	}
}
