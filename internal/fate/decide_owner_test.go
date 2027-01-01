package fate

import (
	"strings"
	"testing"
)

// What keeps a name is told, however many others that have it are to leave it, and wherever it
// stands among them. None of those that leave it is told as what keeps it.
func TestKeeperAmongManyThatLeave(t *testing.T) {
	for _, n := range []int{0, 1, 10, 11, 12, 50} {
		for _, keeper := range []string{"a-keeper", "z-keeper"} {
			for _, isLast := range []bool{false, true} {
				uses := []string{keeper}
				for i := range n {
					uses = append(uses, "s"+decimal(i))
				}
				if isLast {
					uses = append(uses[1:], keeper)
				}
				text := "name: s\nentries: {api: {uses: [ask, " + strings.Join(uses, ", ") + "]}}\n" +
					"secrets:\n  ask: {from: env, path: HELD}\n" + repeatedly("", "  s#: {from: env, name: HELD, path: FREE_#}\n", n) +
					"  " + keeper + ": {from: env, name: HELD}\ntargets: {dev: {runtime: docker-compose, entries: {api: container}}}\n"
				never := []string{`rename "path"`}
				if n > 0 {
					never = append(never, `"s0"`, "have to be changed together")
				}
				ruledSo(t, keeper+" beside "+decimal(n), text, decision{pathOf("ask"), 0, []string{`already gets that name from the secret "` + keeper + `"`}, never})
			}
		}
	}
}
