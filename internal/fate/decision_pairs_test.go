package fate

import (
	"fmt"
	"math/rand"
	"slices"
	"testing"
)

// TestDecisionComparesPairs: a name that has two sources already can get a pair of others by one change
// more. Each thing that was said to be beside a group on the grounds of its name alone is one of
// those pairs, and is still told, whatever else has that name.
func TestDecisionComparesPairs(t *testing.T) {
	r := rand.New(rand.NewSource(83))
	var groups, statements, byName, exact, lost, later int
	first := ""
	for range filesOfDecisions {
		text := familyFile(r)
		if formerPlan(text) == nil {
			continue
		}
		s := checked(t, text)
		c := newRecount(t, s.tree)
		for _, id := range sortedKeys(c.gives) {
			if leave, keeps := c.needs(id); len(leave) == 0 || len(keeps) > 0 {
				continue
			}
			groups++
			g := c.resultOf(id)
			if g.beside != nil {
				exact++
			}
			// The statement as it was: a name that one of the group takes, and that another one asks for.
			var gets []nameIn
			for _, member := range g.group {
				gets = append(gets, c.gives[member]...)
			}
			slices.SortFunc(gets, compareNamesIn)
			var one *pairAt
			for _, at := range slices.Compact(gets) {
				var takers []origin
				for _, o := range originsInOrder(g.now[at.entry][at.setting]) {
					if o.section == "secrets" && slices.Contains(g.group, o.id) {
						takers = append(takers, o)
					}
				}
				for _, other := range sortedKeys(c.gives) {
					if one == nil && len(takers) == 1 && !slices.Contains(g.group, other) && slices.Contains(c.gives[other], at) {
						one = &pairAt{at, secretOrigin(other), takers[0]}
					}
				}
			}
			if one == nil {
				continue
			}
			statements++
			alone, both := c.after(one.taker.id), c.after(append([]string{one.taker.id}, g.group...)...)
			if len(g.now[one.entry][one.setting]) > 1 || len(alone[one.entry][one.setting]) > 1 {
				byName++
			}
			if !hasPair(both, *one) || hasPair(g.now, *one) || hasPair(alone, *one) {
				t.Fatalf("%v is no pair of its own in\n%s", *one, text)
			}
			var has *conflict
			if v, _ := namesHeld(told(t, s, pathOf(id)).verdict); v != nil && v.chain != nil {
				has = besideOf(v.chain)
			}
			switch {
			case has == nil:
				if lost++; first == "" {
					first = fmt.Sprintf("%s\n# %s: %v", text, id, *one)
				}
			case compareNamesIn(nameIn(has.cell), one.nameIn) > 0:
				later++
			}
		}
	}
	t.Logf("%d groups; %d statements by the name, of which a comparison of names would drop %d; %d groups with an exact pair; of the statements %d are lost and %d stand at a later name", groups, statements, byName, exact, lost, later)
	if lost+later > 0 {
		t.Errorf("%d are lost and %d stand at a later name, as in\n%s", lost, later, first)
	}
	if filesOfDecisions == 4000 && (statements != 699 || byName != 346) {
		t.Errorf("%d statements and %d, where the review of the design counted 699 and 346", statements, byName)
	}
}
