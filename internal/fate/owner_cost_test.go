package fate

import (
	"testing"
)

// TestWorkOfOneNameFromManyThings: the steps grow with the file, and not with its square,
// where very many things give an entry one name or would give it.
func TestWorkOfOneNameFromManyThings(t *testing.T) {
	const most = 3.0 // for twice the file
	for _, c := range someOf([]struct {
		name, pointer string
		sizes         []int
		text          func(n int) string
	}{
		{"one queue that many wagons lend, and secrets that would get its name", "/secrets/k0/path", []int{750, 1500, 3000}, func(n int) string {
			return "resources: {r: {type: queue, settings: {url: SAME}}}\n" + repeatedly("secrets:\n", "  k#: {from: env, path: SAME}\n", n) +
				"entries: {api: {path: a, uses: " + items("k#", n) + "}}\n" + repeatedly("seams:\n", "  W#: {path: a, uses: [r]}\n", n)
		}},
		{"queues with one name that a wagon lends, and secrets that would get it", "/secrets/k0/path", []int{750, 1500, 3000}, func(n int) string {
			return repeatedly("resources:\n", "  r#: {type: queue, settings: {url: SAME}}\n", n) + repeatedly("secrets:\n", "  k#: {from: env, path: SAME}\n", n) +
				"entries: {api: {path: a, uses: " + items("k#", n) + "}}\nseams: {W: {path: a, uses: " + items("r#", n) + "}}\n"
		}},
		{"pairs of secrets with one name, and targets that list the entry", "/targets/t0/entries/api", []int{1500, 3000, 6000}, func(n int) string {
			return repeatedly("secrets:\n", "  a#: {from: env, name: N#}\n  b#: {from: env, name: N#}\n", n/2) + repeatedly("entries:\n  api:\n    uses:\n", "      - a#\n      - b#\n", n/2) +
				repeatedly("targets:\n", "  t#: {runtime: docker-compose, entries: {api: lambda}}\n", n)
		}},
	}) {
		without, with := 0, 0
		for _, n := range c.sizes {
			text := "name: s\n" + c.text(n)
			one := costOf(t, text)
			h := HintsOf(fileOf(t, "caravan: '0.1'\n"+text).tree, nil)
			if hint, _ := h.Hint(c.pointer, true); hint == "" {
				t.Errorf("%s, %d: there is no hint", c.name, n)
			}
			steps := maxWork - h.work.left
			t.Logf("%s, %d, %d KB: %d steps, and %d with a version", c.name, n, len(text)>>10, one.steps, steps)
			if tooLarge(one.found) || h.work.out {
				t.Errorf("%s, %d: too large: %v, and %v with a version", c.name, n, tooLarge(one.found), h.work.out)
			}
			if without > 0 && (float64(one.steps) >= most*float64(without) || float64(steps) >= most*float64(with)) {
				t.Errorf("%s, %d: %d steps after %d for half of it, and %d after %d with a version", c.name, n, one.steps, without, steps, with)
			}
			without, with = one.steps, steps
		}
	}
}
