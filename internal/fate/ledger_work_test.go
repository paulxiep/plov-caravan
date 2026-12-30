package fate

import (
	"strings"
	"testing"
)

// TestManySourcesOfOneName: many things that give one entry one name, and many offers that
// ask for it, are looked at once each.
func TestManySourcesOfOneName(t *testing.T) {
	pairs := func(n int) (secrets, uses string) {
		return repeatedly("secrets:\n", "  a#: {name: N#}\n  b#: {name: N#}\n", n/2), "[" + repeatedly("", "a#, b#, ", n/2) + "]"
	}
	for _, shape := range someOf([]struct {
		name string
		text func(n int) string
	}{
		{"wagons that lend one queue, and secrets that ask for its name", func(n int) string {
			return "name: s\nresources: {r: {type: queue, settings: {url: SAME}}}\n" + repeatedly("secrets:\n", "  k#: {from: env, path: SAME}\n", n) +
				"entries: {api: {path: a, uses: " + items("k#", n) + "}}\n" + repeatedly("seams:\n", "  W#: {path: a, uses: [r]}\n", n)
		}},
		{"a wagon that lends queues of one name, and secrets that ask for it", func(n int) string {
			return "name: s\n" + repeatedly("resources:\n", "  r#: {type: queue, settings: {url: SAME}}\n", n) + repeatedly("secrets:\n", "  k#: {from: env, path: SAME}\n", n) +
				"entries: {api: {path: a, uses: " + items("k#", n) + "}}\nseams: {W: {path: a, uses: " + items("r#", n) + "}}\n"
		}},
		{"names that come twice, and targets that place their entry", func(n int) string {
			secrets, uses := pairs(n)
			return "name: s\n" + secrets + "entries: {api: {uses: " + uses + "}}\n" + repeatedly("targets:\n", "  t#: {runtime: docker-compose, entries: {api: lambda}}\n", n)
		}},
		{"secrets that ask for the name of one", func(n int) string {
			return repeatedly("name: s\nsecrets:\n  z: {name: SAME}\n", "  k#: {from: env, path: SAME}\n", n) + "entries: {api: {uses: [z, " + items("k#", n)[1:] + "}}\n"
		}},
		{"secrets that all have one name, and ask for another", func(n int) string {
			return repeatedly("name: s\nsecrets:\n", "  k#: {from: env, name: SAME, path: OTHER}\n", n) + "entries: {api: {uses: " + items("k#", n) + "}}\n"
		}},
		{"a queue that wagons add and a trigger gives", func(n int) string {
			return "name: s\nresources: {jobs: {type: queue}}\nsecrets: {key: {name: QUEUE_URL}}\nentries: {api: {uses: [key], triggers: [{queue: {from: jobs}}]}}\n" + repeatedly("seams:\n", "  W#: {uses: [jobs]}\n", n)
		}},
	}) {
		last := 0
		for _, n := range []int{750, 1500, 3000, 6000} {
			c := costOf(t, shape.text(n))
			t.Logf("%s, %d: %d KB, %d steps", shape.name, n, len(shape.text(n))>>10, c.steps)
			if tooLarge(c.found) || last > 0 && float64(c.steps) > 2.3*float64(last) {
				t.Errorf("%s, %d: %d steps after %d", shape.name, n, c.steps, last)
			}
			last = c.steps
		}
	}
}

// TestWorkOfTargetsThatStay: a target costs the entries that it runs, however many others use
// what gives the entry a name twice.
func TestWorkOfTargetsThatStay(t *testing.T) {
	const most = 3.0 // for twice the file
	file := func(n int, path string) string {
		return "name: s\nsecrets: {k-k: {from: env}, z: {from: env, name: K_K}}\n" + repeatedly("entries:\n", "  e#: {uses: [k-k, z]}\n", 2*n) + "  long: {path: " + path + "}\n" +
			repeatedly("targets:\n", "  t#: {runtime: fargate, region: r, backend: {bucket: b, lock_table: l}, entries: {e#: container}}\n", n)
	}
	steps := map[int]int{}
	for _, n := range []int{250, 500, 1000, 1500} {
		one := costOf(t, file(n, "p"))
		if tooLarge(one.found) {
			t.Errorf("%d targets are too large", n)
		}
		steps[n] = one.steps
		if before := steps[n/2]; before > 0 && float64(one.steps)/float64(before) > most {
			t.Errorf("%d targets take %d steps, and half as many %d", n, one.steps, before)
		}
	}
	if grown := float64(steps[1500]) / float64(steps[1000]); grown > most/2 {
		t.Errorf("half as many targets more take %.2f times the steps", grown)
	}
	long := file(1000, strings.Repeat("p", 150))
	if formerPlan(long) == nil {
		t.Error("the old parser refuses the file")
	}
	if one := costOf(t, long); tooLarge(one.found) {
		t.Errorf("%d KB are too large", len(long)>>10)
	} else {
		t.Logf("%v, and %d for %d KB with a long path", steps, one.steps, len(long)>>10)
	}
}
