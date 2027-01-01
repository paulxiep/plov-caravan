package fate

import (
	"math/rand"
	"slices"
	"strings"
	"testing"
)

// TestDecisionOfRecipients counts as the review of an earlier decision did, over the same files: the first
// missing secret has no way to api, a wagon would bring it, or it is there. In files that begin
// without a name of two sources, each two that an end names have the name once the group is made.
func TestDecisionOfRecipients(t *testing.T) {
	for _, where := range []string{"absent", "proposed", "present"} {
		t.Run(where, func(t *testing.T) {
			r := rand.New(rand.NewSource(83))
			accepted, groups, stated, unsupported, first := 0, 0, 0, 0, ""
			for range filesOfDecisions {
				text := familyFile(r)
				id, uses := lacksAtFirst(text)
				if id == "" {
					continue
				}
				text = strings.Replace(text, "  api: {uses: [", "  api: {path: p, uses: [", 1)
				switch where {
				case "proposed":
					text += "seams: {W: {impl: x, path: p, uses: [" + id + "]}}\n"
				case "present":
					text = apiGets(text, uses, "uses: ["+with1(uses, id)+"]")
				}
				if formerPlan(text) == nil {
					continue
				}
				s := checked(t, text)
				if len(severalOf(originsOf(t, s.tree))) > 0 {
					continue
				}
				accepted++
				all := decideAll(t, s.tree)
				for _, id := range sortedKeys(all) {
					if all[id].standing != modelTogether {
						continue
					}
					v, n := namesHeld(told(t, s, pathOf(id)).verdict)
					if n != 1 || v.chain == nil {
						continue
					}
					groups++
					if v.chain.end != endsBlocked && v.chain.end != endsContested {
						continue
					}
					stated++
					hand := changesByHand(t, s)
					var group handSet
					for _, member := range all[id].group {
						group |= 1 << hand.numberOf("/secrets/"+member+"/path")
					}
					p := pairOf(v.chain.at)
					if from := hand.counted(group)[p.entry][p.setting]; p.taker == p.other || !slices.Contains(from, p.taker) || !slices.Contains(from, p.other) {
						if unsupported++; first == "" {
							first = text + "\n# " + id
						}
					}
				}
			}
			t.Logf("%s: %d files, %d groups, %d ends that name two, %d of them unsupported", where, accepted, groups, stated, unsupported)
			if filesOfDecisions > 1000 && stated == 0 || unsupported > 0 {
				t.Errorf("%d of %d are unsupported, as in\n%s", unsupported, stated, first)
			}
		})
	}
}
