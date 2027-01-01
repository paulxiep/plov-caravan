package fate

import (
	"cmp"
	"fmt"
	"math/rand"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/paulxiep/caravan/internal/diag"
)

// repeatedly is one line n times after a head, with # standing for the number.
func repeatedly(head, line string, n int) string {
	var b strings.Builder
	b.WriteString(head)
	for i := range n {
		b.WriteString(strings.ReplaceAll(line, "#", strconv.Itoa(i)))
	}
	return b.String()
}

// items is a list of n names in one line.
func items(name string, n int) string {
	return "[" + strings.TrimPrefix(repeatedly("", ","+name, n), ",") + "]"
}

// cost is what one call takes.
type cost struct {
	steps int
	bytes uint64
	took  time.Duration
	found diag.Diagnostics
}

func costOf(t testing.TB, text string) cost {
	t.Helper()
	r := read(t, text)
	w := newWork(maxWork)
	f := newFile("caravan.yaml", r.Tree, r.Places, w)
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	start := time.Now()
	found := unversioned(f)
	took := time.Since(start)
	runtime.ReadMemStats(&after)
	return cost{maxWork - w.left, after.TotalAlloc - before.TotalAlloc, took, found}
}

// keepsPace says whether twice the file takes no more than three times as long, or little in any
// case. On a busy machine one run can take long for no reason of its own, so the best of up to
// twelve runs of each size counts. It returns these too.
func keepsPace(one, two time.Duration, again func() (one, two cost)) (bool, time.Duration, time.Duration) {
	fits := func() bool { return two <= 300*time.Millisecond || two <= 3*one }
	for run := 1; run < 12 && !fits(); run++ {
		a, b := again()
		one, two = min(one, a.took), min(two, b.took)
	}
	return fits(), one, two
}

func tooLarge(found diag.Diagnostics) bool {
	return codes(found)[diag.DefinitionTooLarge.String()] > 0
}

// shapes are files in which many findings rest on the same part of the file. Each is one
// that the old format read, and grows with n in two of its parts at once.
var shapes = append([]shape{
	{"wagons with the path of many entries", 4000, func(n int) string {
		return repeatedly("targets: {t: {runtime: docker-compose}}\nentries:\n  z: {}\n", "  e#: {path: a}\n", n) + repeatedly("seams:\n", "  S#: {path: a}\n", n)
	}},
	{"a cloud target with every entry a function", 12_000, func(n int) string {
		return repeatedly("entries:\n", "  e#: {}\n", n) + repeatedly("seams: {S: {impl: x}}\ntargets:\n  t:\n    runtime: fargate\n    region: r\n    backend: {bucket: b, lock_table: l}\n    seams: {S: container}\n    entries:\n", "      e#: lambda\n", n)
	}},
	{"functions beside wagons in containers", 4500, func(n int) string {
		return repeatedly("entries:\n", "  e#: {path: p#}\n", n) + repeatedly("seams:\n", "  S#: {path: q#, impl: x}\n", n) +
			repeatedly("targets:\n  t:\n    runtime: docker-compose\n    entries:\n", "      e#: lambda\n", n) + repeatedly("    seams:\n", "      S#: container\n", n)
	}},
	{"many databases of one entry", 12_000, func(n int) string {
		return repeatedly("resources:\n", "  r#: {type: db.sql, database: x}\n", n) + "entries: {api: {uses: " + items("r#", n) + "}}\n"
	}},
	{"many databases of an entry on many targets", 5000, func(n int) string {
		return repeatedly("resources:\n", "  r#: {type: bucket}\n", n) + "entries: {api: {uses: " + items("r#", n) + "}}\n" +
			repeatedly("targets:\n", "  t#: {runtime: docker-compose, entries: {api: container}}\n", n)
	}},
	{"wagons that lend one entry the same names", 5000, func(n int) string {
		return "resources: {db: {type: db.sql, database: x}, hits: {type: cache, settings: {url: DATABASE_URL}}}\nentries: {api: {path: a}}\n" +
			repeatedly("seams:\n", "  S#: {path: a, uses: [db, hits]}\n", n)
	}},
	{"streams that wagons use", 5000, func(n int) string {
		return repeatedly("resources:\n", "  r#: {type: stream}\n", n) + "entries: {api: {path: a, uses: " + items("r#", n) + "}}\n" + repeatedly("seams:\n", "  S#: {uses: [r#]}\n", n)
	}},
	{"triggers that lend names to an entry", 5000, func(n int) string {
		return repeatedly("resources:\n", "  r#: {type: queue}\n", n) + repeatedly("entries:\n  api:\n    triggers:\n", "      - queue: {from: r#}\n", n) + repeatedly("seams:\n", "  S#: {uses: [r#]}\n", n)
	}},
	{"targets that list an entry with two names", 4000, func(n int) string {
		return "resources: {db: {type: db.sql, database: x, settings: {url: A}}, two: {type: db.sql, database: x, settings: {url: A}}}\nentries: {api: {uses: [db, two]}}\n" +
			repeatedly("targets:\n", "  t#: {runtime: docker-compose, entries: {api: lambda}}\n", n)
	}},
	{"one wagon that uses many things", 40_000, func(n int) string {
		return "entries: {api: {path: a, uses: []}}\nseams: {R: {path: a, uses: " + items("k#", n) + "}}\n"
	}},
	{"secrets with a path each", 22_500, func(n int) string { return repeatedly("secrets:\n", "  k#: {path: K#}\n", n) }},
	{"a long wagon beside a use that goes", 8000, longWagon},
	{"seven long wagons beside a use that goes", 1400, func(n int) string {
		return "resources: {ev: {type: stream}}\nentries: {api: {path: a, uses: [ev, " + items("u#", n)[1:] + "}}\n" +
			repeatedly("seams:\n", "  S#: {path: a, uses: "+items("a-long-name-of-what-is-used-#", n/7)+"}\n", 7)
	}},
	{"triggers that all go with one resource", 5000, func(n int) string {
		return "resources: {ev: {type: stream}}\n" + repeatedly("entries:\n  api:\n    triggers:\n", "      - queue: {from: ev}\n", n)
	}},
	{"one resource with many keys", 5000, func(n int) string {
		return "entries: {api: {uses: [db]}}\n" + repeatedly("resources:\n  db:\n    type: db.sql\n    kind: postgres\n    dbname: x\n", "    k#: 1\n", n)
	}},
	{"one wagon with many callers", 9000, func(n int) string {
		return repeatedly("entries:\n", "  e#: {path: a}\n", n) + "seams: {S: {path: a, callers: " + items("e#", n) + ", impl: x}}\n"
	}},
	{"a target that leaves many entries out", 9000, func(n int) string {
		return repeatedly("resources: {ev: {type: stream}}\nentries:\n  z: {uses: [ev]}\n", "  e#: {}\n", n) + "targets: {t: {runtime: docker-compose, entries: {z: batch}}}\n"
	}},
	{"wagons beside a stream that every entry uses", 3500, func(n int) string {
		return repeatedly("resources: {ev: {type: stream}}\nentries:\n", "  e#: {path: p#, uses: [ev]}\n", n) + repeatedly("seams:\n", "  S#: {path: p#, uses: [c, d]}\n", n)
	}},
	{"targets that list nothing beside one that lists every entry", 3000, listNothing},
	{"buckets whose entries are told of on many targets", 15_000, toldOnMany},
	{"entries that get different names of one bucket", 8000, manyOfOne},
	{"entries of one bucket on targets that all differ", 1500, manyThatDiffer},
	{"buckets that no target provides yet", 4000, func(n int) string {
		return repeatedly("resources:\n", "  r#: {type: bucket}\n", n) + repeatedly("entries:\n", "  e#: {uses: [r#]}\n", n) +
			repeatedly("targets:\n", "  t#: {runtime: docker-compose, default_composition: by-id}\n", n)
	}},
	{"secrets that each take the name of the next", 2000, func(n int) string { return namesInTurn(n, n) }},
	{"queues of triggers that all give one name", 4000, func(n int) string {
		return repeatedly("resources:\n", "  r#: {type: queue, settings: {url: SAME}}\n", n) + repeatedly("entries:\n  api:\n    triggers:\n", "      - queue: {from: r#}\n", n)
	}},
	{"entries that get one name from many wagons and their own", 3000, func(n int) string {
		return repeatedly("secrets:\n", "  k#: {name: SAME}\n", n) + repeatedly("entries:\n", "  e#: {path: a, uses: [k1]}\n", n) + repeatedly("seams:\n", "  S#: {path: a, uses: [k#]}\n", n) + "targets: {t: {runtime: docker-compose}}\n"
	}},
	{"entries with a local bucket beside a managed queue", 4000, func(n int) string {
		return repeatedly(bucketAndQueue+"entries:\n", "  e#: {uses: [f, q]}\n", n) + "targets: {t: {runtime: docker-compose}}\n"
	}},
	{"targets that have a local bucket beside a managed queue", 4000, func(n int) string {
		return repeatedly(bucketAndQueue+"entries: {api: {uses: [f, q]}}\ntargets:\n", "  t#: {runtime: docker-compose}\n", n)
	}},
	{"entries with a bucket each beside one managed queue", 3000, func(n int) string {
		return repeatedly(bucketAndQueue, "  r#: {type: bucket}\n", n) + repeatedly("entries:\n", "  e#: {uses: [r#, q]}\n", n) + "targets: {t: {runtime: docker-compose}}\n"
	}},
	{"targets that each list one entry and provide its bucket", 1500, func(n int) string {
		return repeatedly(bucketAndQueue, "  r#: {type: bucket}\n", n) + repeatedly("entries:\n", "  e#: {uses: [r#, q]}\n", n) +
			repeatedly("targets:\n", "  t#: {runtime: docker-compose, default_composition: cloud-managed, composition: {r#: oss-local}, entries: {e#: container}}\n", n)
	}},
	{"secrets with the name of the region beside a managed queue", 4000, func(n int) string {
		return repeatedly(bucketAndQueue+"secrets:\n", "  k#: {path: AWS_REGION}\n", n) + "entries: {api: {uses: [f, q, " + items("k#", n)[1:] + "}}\ntargets: {t: {runtime: docker-compose}}\n"
	}},
	{"wagons that bring a queue beside a local bucket", 4000, func(n int) string {
		return bucketAndQueue + "entries: {api: {path: a, uses: [f]}}\n" + repeatedly("seams:\n", "  S#: {path: a, uses: [q]}\n", n) + "targets: {t: {runtime: docker-compose}}\n"
	}},
	{"streams that a target passes credentials for", 5000, func(n int) string {
		return repeatedly("resources:\n", "  r#: {type: stream}\n", n) + "entries: {api: {}}\n" +
			"targets: {t: {runtime: docker-compose, creds_passthrough: true, default_composition: cloud-managed, aws_profile: x}}\n"
	}},
}, slices.Concat(alike, twiceAlike(alike))...)

const bucketAndQueue = "resources:\n  f: {type: bucket}\n  q: {type: queue, composition: cloud-managed}\n"

// shape is a file that grows with n.
type shape struct {
	name string
	n    int
	text func(n int) string
}

// alike are files in which many things say the same of one: targets that provide one bucket
// in one way, and entries that share one list by an alias.
var alike = []shape{
	{"targets that say one thing of a bucket, and wagons that use it", 1000, func(n int) string {
		return repeatedly("resources: {f: {type: bucket}}\nentries: {api: {}}\nseams:\n", "  W#: {impl: x, uses: [f]}\n", n) + targetsAlike(n)
	}},
	{"targets that say one thing of a bucket, and entries that use it", 1000, func(n int) string {
		return repeatedly("resources: {f: {type: bucket}}\nentries:\n", "  e#: {uses: [f]}\n", n) + targetsAlike(n)
	}},
	{"targets that say one thing of a bucket and have a default", 1000, func(n int) string {
		return repeatedly("resources: {f: {type: bucket}}\nentries: {api: {}}\nseams:\n", "  W#: {impl: x, uses: [f]}\n", n) + strings.ReplaceAll(targetsAlike(n), "docker-compose,", "docker-compose, default_composition: by-id,")
	}},
	{"triggers that two entries share by an alias", 1000, func(n int) string { return triggersAlike(2, n) }},
	{"triggers that ten entries share by an alias", 500, func(n int) string { return triggersAlike(10, n) }},
}

// twiceAlike are the same shapes, from twice the size on.
func twiceAlike(shapes []shape) []shape {
	var out []shape
	for _, s := range shapes {
		out = append(out, shape{s.name, 2 * s.n, s.text})
	}
	return out
}

func targetsAlike(n int) string {
	return repeatedly("targets:\n", "  t#: {runtime: docker-compose, composition: {f: by-id}}\n", n)
}

func triggersAlike(entries, n int) string {
	return repeatedly("resources: {a: {type: queue}}\nentries:\n  api:\n    triggers: &t\n", "      - http: {port: 1, path: /x}\n", n) + repeatedly("", "  e#: {triggers: *t}\n", entries-1)
}

// TestWorkGrowsWithTheFile: twice the file is about twice the steps and twice the memory,
// and no file of these takes much of either. A fact that is worked out for each finding
// would make both four times as large.
func TestWorkGrowsWithTheFile(t *testing.T) {
	largest := func(s shape) bool { return s.name == "buckets that no target provides yet" }
	if !slices.ContainsFunc(shapes, largest) {
		t.Error("the shape that the bound is for is gone")
	}
	for _, shape := range someOf(shapes, largest) {
		// The largest of these takes 289 MB, and a build with the race detector allocates about
		// a sixth more, so the bound leaves room for that. Growth is held by the ratios below.
		mostBytes := uint64(350 << 20)
		if shape.n > 20_000 {
			// Twice this is nearly all the values that a text can hold, and each of them is
			// asked about, so what holds is the most that any file may take.
			mostBytes = 1 << 30
		}
		one, two := costOf(t, shape.text(shape.n)), costOf(t, shape.text(2*shape.n))
		t.Logf("%s, %d and twice that: %d and %d steps, %d and %d MB, %v and %v", shape.name, shape.n, one.steps, two.steps, one.bytes>>20, two.bytes>>20, one.took, two.took)
		if tooLarge(one.found) || tooLarge(two.found) {
			t.Errorf("%s: more than the budget", shape.name)
		}
		if float64(two.steps) > 2.5*float64(one.steps) || float64(two.bytes) > 2.7*float64(one.bytes) || two.bytes > mostBytes {
			t.Errorf("%s: the work does not grow with the file", shape.name)
		}
		// What is done and not counted shows in the time alone.
		again := func() (one, two cost) { return costOf(t, shape.text(shape.n)), costOf(t, shape.text(2*shape.n)) }
		if fits, one, two := keepsPace(one.took, two.took, again); !fits {
			t.Errorf("%s: %v, and %v for twice the file", shape.name, one, two)
		}
	}
}

// TestWorkIsBounded: a file that needs more than the budget costs no more than a file that
// uses it up.
func TestWorkIsBounded(t *testing.T) {
	const mostBytes = 1 << 30
	texts := map[string]string{
		"wagons whose lists are tried in a copy of the file": repeatedly("entries:\n  z: {}\n", "  e#: {path: a}\n", 9000) + repeatedly("seams:\n", "  S#: {path: a, uses: [x], dockerfile: b}\n", 9000),
		"targets that override every resource":               repeatedly("resources:\n", "  r#: {type: db.sql, database: x}\n", 9000) + "entries: {api: {uses: " + items("r#", 9000) + "}}\n" + repeatedly("targets:\n", "  t#: {runtime: aws, composition: {r1: oss-local}}\n", 9000),
		"targets that pass credentials for many streams":     repeatedly("resources:\n", "  r#: {type: stream}\n", 9000) + repeatedly("targets:\n", "  t#: {runtime: docker-compose, creds_passthrough: true}\n", 9000),
	}
	for _, name := range someOf(sortedKeys(texts)) {
		c := costOf(t, texts[name])
		t.Logf("%s: %d steps, %d MB, %v, too large: %v", name, c.steps, c.bytes>>20, c.took, tooLarge(c.found))
		if len(c.found) != 2 || !tooLarge(c.found) {
			t.Errorf("%s: %v", name, codes(c.found))
		}
		if c.bytes > mostBytes {
			t.Errorf("%s: %d MB", name, c.bytes>>20)
		}
	}
}

// TestWorkOfManyFindings: a file of the generator, with thousands of each thing, has every
// kind of finding at once.
func TestWorkOfManyFindings(t *testing.T) {
	const mostBytes = 1 << 30
	for _, n := range []int{50, 100, 200} {
		m := maker{rand.New(rand.NewSource(int64(n)))}
		c := costOf(t, textOfTree(t, m.large(n)))
		t.Logf("%d of each: %d steps, %d MB, %v, %d findings, too large: %v", n, c.steps, c.bytes>>20, c.took, len(c.found), tooLarge(c.found))
		if c.bytes > mostBytes || c.steps > maxWork {
			t.Errorf("%d of each: %d steps, %d MB", n, c.steps, c.bytes>>20)
		}
	}
}

// namesInTurn is a file with secrets that each would get the name of the next one, where that
// of the last is taken. One entry uses them, and other things.
func namesInTurn(n, others int) string {
	var secrets, uses strings.Builder
	for i := range n {
		fmt.Fprintf(&secrets, "  k%d: {from: env, path: K%d}\n", i+1, i+2)
		fmt.Fprintf(&uses, "k%d, ", i+1)
	}
	return "secrets:\n" + secrets.String() + fmt.Sprintf("  last: {name: K%d}\n", n+1) + "entries: {api: {uses: [last, " + uses.String() + items("u#", others)[1:] + "}}\n"
}

// TestWorkOfNamesInTurn: however many offers wait for one another, an entry is looked at a
// fixed number of times.
func TestWorkOfNamesInTurn(t *testing.T) {
	few, many := costOf(t, namesInTurn(5, 20_000)), costOf(t, namesInTurn(90, 20_000))
	t.Logf("%d steps for 5 and %d for 90", few.steps, many.steps)
	if many.steps > 2*few.steps {
		t.Error("the entry is looked at once for each offer")
	}
}

// longWagon is a file in which a wagon adds many things to the many that an entry uses, and
// one that it uses goes.
func longWagon(n int) string {
	return "resources: {ev: {type: stream}}\nentries: {api: {path: a, uses: [ev, " + items("u#", n)[1:] + "}}\nseams: {R: {path: a, uses: " + items("k#", n) + "}}\n"
}

// TestWorkOfHintsGrowsWithTheFile: the hints for a file that states its version take as
// much as the findings of one that does not.
func TestWorkOfHintsGrowsWithTheFile(t *testing.T) {
	costOf := func(s shape, n int, pointer string) cost {
		tree := fileOf(t, "caravan: '0.1'\n"+s.text(n)).tree
		var before, after runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&before)
		start := time.Now()
		h := HintsOf(tree, nil)
		if hint, _ := h.Hint(pointer, true); hint == "" {
			t.Errorf("%s: there is no hint", s.name)
		}
		took := time.Since(start)
		runtime.ReadMemStats(&after)
		if h.work.out {
			t.Errorf("%s, %d: more than the budget", s.name, n)
		}
		return cost{steps: maxWork - h.work.left, bytes: after.TotalAlloc - before.TotalAlloc, took: took}
	}
	asked := map[string]string{"": "/seams/R/uses", "targets": "/targets/t0/composition/f", "triggers": "/entries/api/triggers/0/http/path"}
	for _, s := range someOf(slices.Concat([]shape{{"a long wagon beside a use that goes", 8000, longWagon}}, alike, twiceAlike(alike))) {
		about, _, _ := strings.Cut(s.name, " ")
		pointer := cmp.Or(asked[about], asked[""])
		one, two := costOf(s, s.n, pointer), costOf(s, 2*s.n, pointer)
		t.Logf("%s, %d and twice that: %d and %d steps, %d and %d MB, %v and %v", s.name, s.n, one.steps, two.steps, one.bytes>>20, two.bytes>>20, one.took, two.took)
		if float64(two.steps) > 2.5*float64(one.steps) || two.bytes > 300<<20 {
			t.Errorf("%s: the work does not grow with the file", s.name)
		}
		again := func() (one, two cost) { return costOf(s, s.n, pointer), costOf(s, 2*s.n, pointer) }
		if fits, one, two := keepsPace(one.took, two.took, again); !fits {
			t.Errorf("%s: %v, and %v for twice the file", s.name, one, two)
		}
	}
}

// TestHintsPastTheBudget: what a file that states its version gets once the budget is used up
// is the rule of each key, wherever that was, and no hint that rests on half of the file.
func TestHintsPastTheBudget(t *testing.T) {
	const pointer, parts = "/seams/R/uses", 50
	tree := fileOf(t, "caravan: '0.1'\n"+longWagon(100)).tree
	hints := func(budget int) (h *Hints, hint, rule string) {
		h = HintsOf(tree, nil)
		h.work.left = budget
		hint, _ = h.Hint(pointer, true)
		rule, _ = h.Hint(pointer, false)
		return h, hint, rule
	}
	whole, hint, rule := hints(maxWork)
	if whole.work.out || hint == rule || rule == "" {
		t.Fatalf("within the budget: %q, the rule %q", hint, rule)
	}
	takes := maxWork - whole.work.left
	for i := range parts {
		if h, hint, rule := hints(takes * i / parts); !h.work.out || hint != rule {
			t.Errorf("%d of %d steps: %q", takes*i/parts, takes, hint)
		}
	}
}

// TestTrialsHaveAShare: where offers are too large to be tried against each other, one of
// them is shown and the file is not too large for that.
func TestTrialsHaveAShare(t *testing.T) {
	const n = 60_000
	names := items("a-long-name-of-what-is-used-#", n/7)
	text := "resources: {ev: {type: stream}}\nentries: {api: {path: a, uses: [ev]}}\n" + repeatedly("seams:\n", "  S#: {path: a, uses: "+names+"}\n", 7)
	c := costOf(t, text)
	if t.Logf("%d steps, %d MB, %v", c.steps, c.bytes>>20, c.took); tooLarge(c.found) {
		t.Error("the file is too large")
	}
	shown, waiting := 0, 0
	for _, d := range c.found {
		if d.Pointer == "" || !strings.HasSuffix(d.Pointer, "/uses") {
			continue
		}
		if strings.HasPrefix(d.Hint, ofKind[needsTurn]) {
			waiting++
		} else {
			shown++
		}
	}
	if shown+waiting != 7 || waiting == 0 {
		t.Errorf("%d of the offers are shown and %d wait", shown, waiting)
	}

	// Of many parts each is small enough, and all of them together are not.
	text = "resources: {ev: {type: stream}}\n" + repeatedly("entries:\n", "  e#: {path: p#, uses: [ev]}\n", 100)
	wagons := "seams:\n"
	for i := range 7 {
		wagons += repeatedly("", "  S"+decimal(i)+"x#: {path: p#, uses: "+items("u#", 110)+"}\n", 100)
	}
	c = costOf(t, text+wagons)
	if t.Logf("%d steps, %d MB, %v", c.steps, c.bytes>>20, c.took); tooLarge(c.found) {
		t.Error("the file with many parts is too large")
	}
}
