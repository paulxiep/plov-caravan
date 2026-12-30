package fate

import (
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/bound"
	"github.com/paulxiep/caravan/internal/diag"
)

// grpLines is a file whose lines can stand in either order, and whose ids go up or down.
type grpLines struct {
	down, last             bool
	seams, entries, others []string
	secrets, wagon, holds  []string
}

func (f *grpLines) n(i int) string {
	if f.down {
		i = 99_999 - i
	}
	return fmt.Sprintf("%05d", i)
}

func (f *grpLines) entry(id string, uses ...string) {
	f.entries = append(f.entries, "  "+id+": {uses: ["+strings.Join(uses, ", ")+"]}\n")
}

func (f *grpLines) secret(id, name, path string) {
	if path != "" {
		path = ", path: " + path
	}
	f.secrets = append(f.secrets, "  "+id+": {from: env, name: "+name+path+"}\n")
}

// successive has changes w of which each one is needed only if the one before it is not.
func (f *grpLines) successive(m int, path func(i int) string) {
	for i := range m {
		a, b := f.n(i), f.n(i+1)
		f.entry("l"+a, "w"+a, "u"+a)
		f.entry("m"+a, "u"+a, "s"+b)
		f.secret("s"+a, "X"+a, "F"+a)
		f.secret("w"+a, "X"+a, path(i))
		f.secret("u"+a, path(i), "X"+b)
		f.wagon, f.holds = append(f.wagon, "s"+a), append(f.holds, "w"+a)
	}
	f.secret("s"+f.n(m), "X"+f.n(m), "")
}

// feeds has a change of what a name goes to, which is in the way in k entries of something else.
func (f *grpLines) feeds(k int, id string) {
	for j := range k {
		f.entry("f"+f.n(j), id, "h"+f.n(j))
		f.secret("h"+f.n(j), "END", "O"+f.n(j))
	}
}

func (f *grpLines) text() string {
	for _, lines := range [][]string{f.seams, f.entries, f.secrets, f.others, f.wagon, f.holds} {
		if f.last {
			slices.Reverse(lines)
		}
	}
	text := "name: s\nseams:\n" + strings.Join(f.seams, "")
	if len(f.wagon) > 0 {
		text += "  W: {impl: x, path: a, uses: [" + strings.Join(f.wagon, ", ") + "]}\n"
		f.entries = append(f.entries, "  api: {path: a, uses: ["+strings.Join(f.holds, ", ")+"]}\n")
	}
	return text + "entries:\n" + strings.Join(f.entries, "") + "secrets:\n" + strings.Join(f.secrets, "") + "targets: {dev: {runtime: docker-compose, entries: {" + strings.Fields(f.entries[0])[0] + " container}}}\n"
}

// ring has k secrets that each take the name of the next one.
func (f *grpLines) ring(k int) {
	for j := range k {
		next := (j + 1) % k
		f.entry("r"+f.n(j), "p"+f.n(j), "p"+f.n(next))
		f.secret("p"+f.n(j), "P"+f.n(j), "P"+f.n(next))
	}
}

// grpFamilies are files in which m changes come one after another, and what they feed has the
// size k.
var grpFamilies = []struct {
	name string
	make func(f *grpLines, m, k int)
}{
	{"one name that all take, in one entry", func(f *grpLines, m, k int) {
		f.successive(m, func(int) string { return "Z" })
		f.entry("together", append([]string{"p"}, f.holds...)...)
		f.secret("p", "Z", "END")
		f.feeds(k, "p")
	}},
	{"one name that all take, in two entries", func(f *grpLines, m, k int) {
		f.successive(m, func(int) string { return "Z" })
		for half := range 2 {
			of := []string{"p"}
			for i := half; i < m; i += 2 {
				of = append(of, f.holds[i])
			}
			f.entry("together"+decimal(half), of...)
		}
		f.secret("p", "Z", "END")
		f.feeds(k, "p")
	}},
	{"one change that all need, each in an entry", func(f *grpLines, m, k int) {
		f.successive(m, func(int) string { return "Z" })
		for i := range m {
			f.entry("b"+f.n(i), f.holds[i], "p")
		}
		f.secret("p", "Z", "END")
		f.feeds(k, "p")
	}},
	{"a ring with many ways in", func(f *grpLines, m, k int) {
		f.successive(m, func(i int) string { return "P" + f.n(i%k) })
		f.ring(k)
		for i := range m {
			f.entry("b"+f.n(i), f.holds[i], "p"+f.n(i%k))
		}
	}},
	{"a ring whose last way in is not needed", func(f *grpLines, m, k int) {
		f.successive(m, func(i int) string {
			if i == m-1 {
				return "P" + f.n(0)
			}
			return "Z" + f.n(i)
		})
		f.ring(k)
		f.entry("in", f.holds[m-1], "p"+f.n(0))
	}},
	{"a chain that would be a ring with other wagons", func(f *grpLines, m, k int) {
		grpDormant(f, m, true)
		f.secret("p", "X"+f.n(0), "END")
		f.feeds(k, "p")
	}},
	{"a ring beside a chain that is none", func(f *grpLines, m, k int) {
		grpDormant(f, m, true)
		f.ring(k)
		f.secret("in", "I", "P"+f.n(0))
		f.entry("in", "in", "p"+f.n(0))
		f.entry("on", "b"+f.n(0), "p"+f.n(0))
	}},
	{"links of a ring broken from before it", func(f *grpLines, m, k int) { grpBroken(f, m, k, true) }},
	{"links of a ring broken from the ring", func(f *grpLines, m, k int) { grpBroken(f, m, k, false) }},
	{"swaps, each with the next one", func(f *grpLines, m, k int) {
		grpSwaps(f, m, func(i int) []int { return []int{i + 1} })
	}},
	{"swaps, each with the next one and with one further on", func(f *grpLines, m, k int) {
		grpSwaps(f, m, func(i int) []int { return []int{i + 1, i + 21} })
	}},
	{"swaps in a tree", func(f *grpLines, m, k int) {
		grpSwaps(f, m, func(i int) []int { return []int{2*i + 1, 2*i + 2} })
	}},
	{"few names for many", func(f *grpLines, m, k int) { grpFewNames(f, m, m+k, 2) }},
	{"three names for many", func(f *grpLines, m, k int) { grpFewNames(f, m, m+k, 3) }},
	{"many wagons that bring the same", func(f *grpLines, m, k int) {
		f.entries = append(f.entries, "  api: {path: a, uses: [o]}\n")
		for i := range m {
			f.entry("e"+f.n(i), "a"+f.n(i), "c", "d")
			f.secret("a"+f.n(i), "A"+f.n(i), "C")
		}
		f.secret("c", "C", "Y")
		f.secret("d", "D", "Y")
		f.secret("o", "Y", "")
		for j := range k {
			f.seams = append(f.seams, "  V"+f.n(j)+": {impl: x, path: a, uses: [c, d]}\n")
		}
	}},
	{"targets that each state a composition", func(f *grpLines, m, k int) { grpTargets(f, m, k, ", composition: {f: {mode: by-id}}") }},
	{"defaults of targets", func(f *grpLines, m, k int) { grpTargets(f, m, k, ", default_composition: by-id") }},
	{"both", func(f *grpLines, m, k int) {
		grpTargets(f, m, k, ", default_composition: by-id, composition: {f: {mode: by-id}}")
	}},
}

// grpSwaps has m secrets with one of two names that each take the other one, and an entry for each
// two that are in the way of each other.
func grpSwaps(f *grpLines, m int, to func(i int) []int) {
	other := make([]bool, m)
	for i := range m {
		for _, j := range to(i) {
			if j < m {
				other[j] = !other[i]
				f.entry("e"+f.n(i)+"q"+f.n(j), "p"+f.n(i), "p"+f.n(j))
			}
		}
	}
	for i := range m {
		name, path := "P", "Q"
		if other[i] {
			name, path = path, name
		}
		f.secret("p"+f.n(i), name, path)
	}
}

// grpFewNames has m secrets that take one of a few names, and k entries that each have two of them
// which are near each other.
func grpFewNames(f *grpLines, m, k, names int) {
	random := rand.New(rand.NewSource(7))
	name := make([]int, m)
	for i := range m {
		name[i] = random.Intn(names)
		f.secret("p"+f.n(i), "N"+decimal(name[i]), "N"+decimal((name[i]+1+random.Intn(names-1))%names))
	}
	for i := range k {
		a := i % m
		if b := min(a+1+random.Intn(3), m-1); name[a] != name[b] {
			f.entry("e"+f.n(i), "p"+f.n(a), "p"+f.n(b))
		}
	}
}

// grpDormant is the chain of the design review: a link back for each one that needs a wagon.
func grpDormant(f *grpLines, m int, wagons bool) {
	for i := range m + 1 {
		a, b, c := f.n(i), f.n(i+1), f.n(i+2)
		f.secret("b"+a, "X"+b, "X"+a)
		f.secret("d"+a, "X"+a, "X"+c)
		f.entry("l"+a, "b"+a, "d"+a)
		if i == m {
			break
		}
		f.entry("m"+a, "d"+a, "b"+b)
		f.entries = append(f.entries, "  g"+a+": {path: g"+a+", uses: [b"+a+"]}\n")
		if wagons {
			f.seams = append(f.seams, "  V"+a+": {impl: x, path: g"+a+", uses: [b"+b+"]}\n")
		}
	}
}

// grpBroken has a ring in which each change is needed only if the one before it is not, and what
// breaks k of these links: a change that is needed anyway, or the first of the ring itself.
func grpBroken(f *grpLines, m, k int, before bool) {
	link := func(id, name, to string) {
		f.entry("m"+id, "w"+name, "u"+id)
		f.entry("n"+id, "u"+id, "s"+to)
		f.secret("u"+id, "Z"+name, "X"+to)
	}
	node := func(a string) {
		f.secret("s"+a, "X"+a, "F"+a)
		f.secret("w"+a, "X"+a, "Z"+a)
		f.wagon, f.holds = append(f.wagon, "s"+a), append(f.holds, "w"+a)
	}
	for i := range m {
		node(f.n(i))
		link(f.n(i), f.n(i), f.n((i+1)%m))
	}
	first := f.n(0)
	if before {
		first = f.n(m)
		node(first)
	}
	f.secret("t", "X"+first, "")
	f.wagon = append(f.wagon, "t")
	for j := 1; j <= min(k, m-1); j++ {
		link(f.n(50_000+j), first, f.n(j))
	}
}

// grpTargets has a resource with names that only a local engine gives, for which m targets each
// state something, in k entries where a secret has one of these names.
func grpTargets(f *grpLines, m, k int, states string) {
	for j := range k {
		f.entry("e"+f.n(j), "f", "key", "o")
	}
	f.secret("key", "AWS_ACCESS_KEY_ID", "MOVED")
	f.secret("o", "MOVED", "ELSE")
	for i := range m {
		f.others = append(f.others, "  t"+f.n(i)+": {runtime: docker-compose"+states+"}\n")
	}
}

func grpText(make func(f *grpLines, m, k int), m, k int, down, last bool) string {
	f := &grpLines{down: down, last: last}
	make(f, m, k)
	text := f.text()
	if len(f.others) > 0 {
		text = strings.Replace(text, "targets: {dev: {runtime: docker-compose, ", "resources: {f: {type: bucket}}\ntargets:\n"+strings.Join(f.others, "")+"  dev: {runtime: docker-compose, default_composition: cloud-managed, ", 1)
		text = strings.TrimSuffix(text, "}\n") + "\n"
	}
	return strings.Replace(text, "seams:\nentries", "entries", 1)
}

// TestGroupsStayInTheBound: the work for the groups is held to the size of what they are worked
// out from, in each way that the sizes can grow, and is about the same in each order of the file.
func TestGroupsStayInTheBound(t *testing.T) {
	for i, family := range grpFamilies {
		if i%grpEachFamily > 0 {
			continue
		}
		t.Run(family.name, func(t *testing.T) {
			for _, size := range grpSizes {
				var steps [4]int
				for order := range 4 {
					text := grpText(family.make, size[0], size[1], order&1 > 0, order&2 > 0)
					if order == 0 && formerPlan(text) == nil {
						t.Fatal("the old parser refuses it: " + text[:min(len(text), 2000)])
					}
					m := groupMeasureOf(t, text, 0)
					if steps[order] = m.steps; order == 0 {
						t.Logf("%v: %d bytes, %.1f steps for each of %d, %.0f%% of the bound: %+v", size, len(text), float64(m.steps)/float64(m.nodes+m.deps+1), m.nodes+m.deps, 100*float64(m.steps)/float64(m.bound+1), m)
					}
					if m.steps > m.bound || m.roots == 0 {
						t.Errorf("%v, order %d: %+v", size, order, m)
					}
				}
				// The ids say which findings are worked out together, so only the order of the lines is to
				// change nothing.
				for ids := range 2 {
					if a, b := steps[ids], steps[ids+2]; 100*max(a, b) > 101*min(a, b) {
						t.Errorf("%v: by the order of the lines and the ids %v steps", size, steps)
					}
				}
				t.Log(steps)
			}
		})
	}
}

// grpMany has a ring of n names in each of which one change is needed only if the one before it is
// not, with wide entries that each have holders of all names of their own, and as many wagons that
// bring what takes these names to each of the entries.
func grpMany(n, wide, wagons int) string {
	var entries, secrets, seams strings.Builder
	brought, holds := []string{"t"}, make([][]string, wide)
	secrets.WriteString("  t: {from: env, name: H0}\n")
	for i := range n {
		next := (i + 1) % n
		fmt.Fprintf(&secrets, "  s%d: {from: env, name: H%d, path: F%d}\n  u%d: {from: env, name: Z%d, path: H%d}\n", i, i, i, i, i, next)
		fmt.Fprintf(&entries, "  m%d: {uses: [u%d, s%d]}\n", i, i, next)
		brought = append(brought, "s"+decimal(i))
		for k := range wide {
			id := "w" + decimal(i) + "q" + decimal(k)
			fmt.Fprintf(&secrets, "  %s: {from: env, name: H%d, path: Z%d}\n", id, i, i)
			fmt.Fprintf(&entries, "  l%dq%d: {uses: [%s, u%d]}\n", i, k, id, i)
			holds[k] = append(holds[k], id)
		}
	}
	for k := range wide {
		fmt.Fprintf(&entries, "  api%d: {path: a%d, uses: [%s]}\n", k, k, strings.Join(holds[k], ", "))
		for j := range wagons {
			fmt.Fprintf(&seams, "  W%dq%d: {impl: x, path: a%d, uses: [%s]}\n", k, j, k, strings.Join(brought, ", "))
		}
	}
	return "name: s\nseams:\n" + seams.String() + "entries:\n" + entries.String() + "secrets:\n" + secrets.String() + dockerRuns("api0")
}

// grpDense is a ring of n names with links side by side, one after another round it.
func grpDense(n, links int) string {
	var all [][2]int
	for k := range links {
		all = append(all, [2]int{k % n, (k + 1) % n})
	}
	return grpLinks(n, all, []int{0})
}

// grpTurned has the lines of each section in the other order.
func grpTurned(text string) string {
	lines := strings.Split(text, "\n")
	for from := 0; from < len(lines); from++ {
		to := from
		for to < len(lines) && strings.HasPrefix(lines[to], "  ") {
			to++
		}
		slices.Reverse(lines[from:to])
		from = max(from, to)
	}
	return strings.Join(lines, "\n")
}

// grpReturned is the measure for the findings that one call returns, or for those of only, and
// which findings these are.
func grpReturned(t *testing.T, text string, only map[string]bool) (effort, map[string]bool) {
	t.Helper()
	f := fileOf(t, text)
	f.work = unlimited()
	var hits []hit
	var found []diag.Diagnostic
	for _, one := range f.findings() {
		hits, found = append(hits, one.hit), append(found, one.diagnostic)
	}
	order := make([]int, len(hits))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int { return publicly(found[a], hits[a], found[b], hits[b]) })
	list, sorted := bound.Bounded{}, []hit{}
	for _, i := range order {
		list.Add(found[i])
		sorted = append(sorted, hits[i])
	}
	m := f.met(sorted)
	numbers := list.Numbers()
	if only != nil {
		numbers = nil
	}
	those := map[string]bool{}
	for i, h := range sorted {
		if id := h.row.id + " " + h.exact(); only[id] {
			numbers = append(numbers, i)
		} else if only == nil && slices.Contains(numbers, i) {
			those[id] = true
		}
	}
	m.concluded(numbers)
	var all effort
	for _, e := range m.names.efforts {
		all = all.plus(e)
	}
	all.steps += m.names.sorting
	return all, those
}

// TestGroupsOfLargeFiles: files of 240 KB in which groups are as costly as they are known to be,
// for what one call returns and for all findings, in both orders of the lines.
func TestGroupsOfLargeFiles(t *testing.T) {
	for i, c := range []struct {
		name string
		text string
	}{
		{"depth", grpRing(1181)}, {"dense, 255 names", grpDense(255, 2098)}, {"dense, 31 names", grpDense(31, 2385)},
		{"4 meetings for each name", grpMany(499, 4, 1)}, {"16 meetings for each name", grpMany(155, 16, 1)},
		{"50 wagons", grpMany(486, 1, 50)}, {"25 wagons, 2 meetings for each name", grpMany(416, 2, 25)},
	} {
		if i >= grpLargeFiles {
			break
		}
		t.Run(c.name, func(t *testing.T) {
			var returned, whole [2]int
			var same map[string]bool
			for order, text := range []string{c.text, grpTurned(c.text)} {
				if found := codes(unversionedOf(t, text)); found[diag.DefinitionTooLarge.String()] > 0 {
					t.Errorf("too large: %v", found)
				}
				some, those := grpReturned(t, text, nil)
				all := groupMeasureOf(t, text, 0)
				t.Logf("%d bytes, order %d: returned %.2f of the bound, %+v; all %.2f, %+v", len(text), order, float64(some.steps)/float64(some.bound()), some, float64(all.steps)/float64(all.bound), all)
				if some.steps > some.bound() || all.steps > all.bound || some.roots == 0 {
					t.Error("more than the bound")
				}
				// Other lines are the first ones then, so for the order the same findings are looked at.
				if order > 0 {
					some, _ = grpReturned(t, text, same)
				}
				same = those
				returned[order], whole[order] = some.steps, all.steps
			}
			t.Logf("by the order of the lines: the same findings %v, all findings %v", returned, whole)
			for _, steps := range [][2]int{returned, whole} {
				if 100*max(steps[0], steps[1]) > 101*min(steps[0], steps[1]) {
					t.Errorf("by the order of the lines %v steps", steps)
				}
			}
		})
	}
}
