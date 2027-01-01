package fate

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
)

// dockerRuns places some entries in a target.
func dockerRuns(entries ...string) string {
	return "targets: {dev: {runtime: docker-compose, entries: {" + strings.Join(entries, ": container, ") + ": container}}}\n"
}

// broughtAndTaken has a wagon that brings mid to api, where start and other are to change
// together, and mid with them. After that both mid and other would give the name X there.
var broughtAndTaken = `name: s
entries: {main: {path: m, uses: [start, mid]}, api: {path: a, uses: [other, start]}}
secrets:
  start: {from: env, path: MID}
  mid: {from: env, path: X}
  other: {from: env, name: MID, path: X}
seams: {W: {impl: x, path: a, uses: [mid]}}
` + dockerRuns("main", "api")

// replacedOnTheWay has a wagon that brings s and t to api. For t the secret w has to leave its
// name, for w the secret u, and for u the secret s. With that s does not need the name of v.
var replacedOnTheWay = `name: s
entries: {api: {path: a, uses: [v, w, k]}, left: {path: b, uses: [w, u]}, right: {path: c, uses: [u, s]}}
secrets:
  v: {from: env, name: X, path: TAKEN}
  w: {from: env, name: Y, path: Z}
  u: {from: env, name: Z, path: X}
  s: {from: env, name: X, path: FREE}
  t: {from: env, name: Y}
  k: {from: env, name: TAKEN}
seams: {Render: {impl: x, path: a, uses: [s, t]}}
` + dockerRuns("api", "left", "right")

// neverSettled has a wagon that brings s to api. For s the secret w has to leave its name, and
// in the end s itself, and then w has not to.
var neverSettled = `name: s
entries: {api: {path: a, uses: [w]}, left: {path: b, uses: [w, u]}, right: {path: c, uses: [u, s]}}
secrets:
  w: {from: env, name: X, path: Z}
  u: {from: env, name: Z, path: X}
  s: {from: env, name: X, path: FREE}
seams: {Render: {impl: x, path: a, uses: [s]}}
` + dockerRuns("api", "left", "right")

const wagonUses = "wagon-uses dropped /seams/%/uses"

// namesOf is how the names of a finding stand.
func namesOf(t *testing.T, s step, finding string) *nameVerdict {
	t.Helper()
	c := told(t, s, finding)
	if len(c.reasons) != 1 || c.reasons[0].names == nil {
		t.Fatalf("%s: %+v", finding, c.reasons)
	}
	return c.reasons[0].names
}

func secretsAt(c conflict) string {
	return fmt.Sprint(c.cell, " ", c.standing, " ", c.taker.id, " ", c.owner().id)
}

func TestGroupIsWhatIsStillNeeded(t *testing.T) {
	for _, c := range []struct {
		name, text, finding string
		end                 ending
		beside              string // or ""
		with                act
		asked               bool
		moot                []cell
		says, never         []string
	}{
		{"a name that a brought secret takes with it", broughtAndTaken, pathOf("start"), endsFree,
			fmt.Sprint(cell{"api", "X"}, " ", isContested, " mid other"), act{true, source{"secrets", "mid", ""}, "api", false}, false, nil,
			[]string{`, and if the secret "mid" is added to "uses" of the entry "api" as well, the entry "api" gets one name from the secret "mid" and from the secret "other", so decide which of them the code reads under that name; `,
				`the entry "api" gets a name that this change would give it from the secret "other" now`, `the entry "main" gets a name that this change would give it from the secret "mid" now`},
			[]string{"enough", "asks for"}},
		{"a name that is replaced on the way", replacedOnTheWay, strings.ReplaceAll(wagonUses, "%", "Render"), endsFree, "", act{}, false, []cell{{"api", "X"}},
			[]string{`the names of the secret "t" and the secret "w" have to be changed together`}, []string{"enough", `"v"`, `"k"`, ", and if "}},
		{"a need that takes itself away", neverSettled, strings.ReplaceAll(wagonUses, "%", "Render"), endsOpen, "", act{}, false, nil,
			[]string{`the entry "api" gets a name that this change would give it from the secret "w" now; Caravan could not determine which changes belong together, so decide which of these bindings keeps the name, then check the definition again`}, []string{"enough", ", and if ", "changed together"}},
		{"another pair for a name that comes twice already", "name: s\nentries: {api: {uses: [a, b, c]}}\nsecrets: {a: {from: env, path: B}, b: {from: env, path: FREE}, c: {from: env, path: B}}\n" + dockerRuns("api"),
			pathOf("a"), endsFree, fmt.Sprint(cell{"api", "B"}, " ", isContested, " c a"), act{source: source{"secrets", "c", ""}}, false, nil,
			[]string{`, and if the secret "c" gets another name as well, the entry "api" gets one name from the secret "a" and from the secret "c", so decide which`}, []string{"enough"}},
		{"what keeps its name beside what is brought", "name: s\nentries: {main: {path: m, uses: [start, mid]}, api: {path: a, uses: [other]}}\nsecrets: {start: {from: env, path: MID}, mid: {from: env, path: X}, other: {from: env, name: X}}\n" +
			"seams: {W: {impl: x, path: a, uses: [mid]}}\n" + dockerRuns("main", "api"), pathOf("start"), endsFree,
			fmt.Sprint(cell{"api", "X"}, " ", hasFixedOwner, " mid other"), act{true, source{"secrets", "mid", ""}, "api", false}, true, nil,
			[]string{`, and if the secret "mid" is added to "uses" of the entry "api" as well, which another finding asks for, the entry "api" gets a name from the secret "mid" that the secret "other" keeps, so decide which of these bindings changes; `}, []string{"enough"}},
	} {
		if formerPlan(c.text) == nil {
			t.Errorf("%s: the old parser refuses it", c.name)
		}
		s := checked(t, c.text)
		v := namesOf(t, s, c.finding)
		if v.standing != needsTogether || v.chain == nil {
			t.Errorf("%s: %+v", c.name, v)
			continue
		}
		is, with, asked := "", act{}, false
		if b := v.chain.beside; b != nil {
			is, with, asked = secretsAt(b.conflict), b.does, b.asked
		}
		if v.chain.end != c.end || is != c.beside || with != c.with || asked != c.asked || !slices.Equal(v.chain.moot, c.moot) {
			t.Errorf("%s: %+v, beside %s with %+v, asked %t", c.name, v.chain, is, with, asked)
		}
		wants(t, told(t, s, c.finding), c.name, 0, c.says, c.never)
	}
}

// A proposal that meets something only where another change brings it is told with that, and
// nothing changes together with it.
func TestNameThatNeedsAWay(t *testing.T) {
	text := "name: s\nentries: {main: {path: m, uses: [b]}, api: {path: a, uses: [o]}}\nsecrets: {b: {from: env, path: HELD}, o: {from: env, name: HELD}}\n" +
		"seams: {W: {impl: x, path: a, uses: [b]}}\n" + dockerRuns("main", "api")
	const clause = `if the secret "b" is added to "uses" of the entry "api"%s, the entry "api" would get one setting name from the secret "b", and it already gets that name from the secret "o"`
	s := checked(t, text)
	v := namesOf(t, s, pathOf("b"))
	if v.standing != hasFixedOwner || v.chain != nil || v.decisive.via == nil || *v.decisive.via != (act{true, source{"secrets", "b", ""}, "api", false}) {
		t.Errorf("%+v", v)
	}
	wants(t, told(t, s, pathOf("b")), "with the wagon told", 0, []string{fmt.Sprintf(clause, ", which another finding asks for")}, nil)

	// Told alone, no other finding asks for it.
	var hits []hit
	of := 0
	for i, one := range s.found {
		if hits = append(hits, one.hit); label(one) == pathOf("b") {
			of = i
		}
	}
	alone := s.f.met(hits).counsels([]int{of})[0]
	wants(t, alone, "alone", 0, []string{fmt.Sprintf(clause, "")}, []string{"asks for"})

	// What it meets in an entry that gets it now counts alone.
	both := strings.Replace(text, "uses: [b]}, api", "uses: [b, x]}, api", 1)
	both = strings.Replace(both, "o: {", "x: {from: env, name: HELD, path: FREE}, o: {", 1)
	v = namesOf(t, checked(t, both), pathOf("b"))
	if v.standing != needsTogether || v.chain == nil || v.decisive.entry != "main" || len(v.conflicts) != 2 {
		t.Errorf("with something in the way in both entries: %+v", v)
	}
}

// What comes of a proposal does not depend on what is worked out with it.
func TestGroupsDoNotDependOnTheBatch(t *testing.T) {
	most := 0
	for name, text := range map[string]string{
		"rungs": rungs(50, true), "crossed": crossed(40), "a shared pair": sharedPair(140, 20, true), "a ring": ringOf(140), "a shared chain": sharedChain(140),
		"wagons": wagonsOnAChain(140), "layers": layered(20), "rings": besideRings(12), "rings that are left": ringThatIsLeft(9), "settled by choice": settledByChoice, "one name": manyForOneName(140),
		"brought": broughtAndTaken, "replaced": replacedOnTheWay, "never settled": neverSettled,
	} {
		f := fileOf(t, text)
		var hits []hit
		for _, one := range f.findings() {
			hits = append(hits, one.hit)
		}
		names := f.met(hits).names
		var roots []ref
		for r, v := range names.found {
			if v.needsGroup() {
				roots = append(roots, r)
			}
		}
		slices.SortFunc(roots, compareRefs)
		most = max(most, len(roots))
		asked := func(r ref) bool { return r.finding%2 == 0 }
		in := func(size int, roots []ref) map[ref]*chain {
			out := map[ref]*chain{}
			for some := range slices.Chunk(roots, size) {
				for r, v := range names.outcomes(some, asked) {
					out[r] = v.chain
				}
			}
			return out
		}
		alone := in(1, roots)
		if len(alone) != len(roots) || len(roots) == 0 {
			t.Errorf("%s: %d of %d", name, len(alone), len(roots))
		}
		reversed := slices.Clone(roots)
		slices.Reverse(reversed)
		for _, size := range []int{7, 64, 65, 130, len(roots)} {
			for _, order := range [][]ref{roots, reversed} {
				for r, c := range in(size, order) {
					if !reflect.DeepEqual(c, alone[r]) {
						t.Fatalf("%s: %v by %d: %+v, and alone %+v", name, r, size, c, alone[r])
					}
				}
			}
		}
	}
	if most < 130 {
		t.Errorf("at most %d proposals", most)
	}
}

// Where several changes do the same, one that is told is enough to say that a finding asks
// for it.
func TestAnyOfSeveralChangesIsAskedFor(t *testing.T) {
	text := "name: s\nentries: {main: {path: m, uses: [start, mid]}, api: {path: a, uses: [other]}}\nsecrets: {start: {from: env, path: MID}, mid: {from: env, path: X}, other: {from: env, name: X}}\n" +
		"seams: {V: {impl: x, path: a, uses: [mid]}, W: {impl: x, path: a, uses: [mid]}}\n" + dockerRuns("main", "api")
	s := checked(t, text)
	var hits []hit
	number := map[string]int{}
	for i, one := range s.found {
		hits, number[label(one)] = append(hits, one.hit), i
	}
	of := func(id string) int { return number[strings.ReplaceAll(wagonUses, "%", id)] }
	for _, c := range []struct {
		name  string
		with  []int
		asked bool
	}{{"none", nil, false}, {"the first", []int{of("V")}, true}, {"the second", []int{of("W")}, true}, {"both", []int{of("V"), of("W")}, true}} {
		for _, finding := range []string{pathOf("start"), pathOf("mid")} {
			told := whenReturned(s, hits, append([]int{number[finding]}, c.with...))
			if got := strings.Contains(told.hint(), "which another finding asks for"); got != c.asked {
				t.Errorf("%s, %s: %s", c.name, finding, told.hint())
			}
		}
	}
}

// whenReturned is what the first of some findings is told, where these are returned.
func whenReturned(s step, hits []hit, returned []int) counsel {
	return s.f.met(hits).counsels(returned)[0]
}

// grpBucket is a bucket whose names are all stated, so that only its key can get in the way.
func grpBucket(id, more, key string) string {
	return "  " + id + ": {type: bucket" + more + ", settings: {access_key_id: " + key + ", bucket: " + id + "_B, region: " + id + "_R, endpoint_url: " + id + "_E, secret_access_key: " + id + "_S}}\n"
}

// TestGroupWithNoneOfItsOwnNames: where nothing gives the names of a change any more once its group
// is changed, no names are told that have to be changed with it. What is beside it, and what is in
// the way of the group, is told.
func TestGroupWithNoneOfItsOwnNames(t *testing.T) {
	const byDefault = "default-by-id not-carried /targets/dev/default_composition"
	const reserved = "the format reserves the word by-id, and has nothing in its place"
	secrets := func(h, k, b string) string {
		return "secrets: {h: {from: env, " + h + "}, k: {from: env, " + k + "}, b: {from: env, " + b + "}}\n"
	}
	for _, c := range []struct {
		name, text string
		end        ending
		own        int // the names of its own that are left
		hint       string
	}{
		{"a pair with one that has the name now", "name: s\nentries: {api: {uses: [f, h]}}\nsecrets: {h: {from: env, name: F_KEY, path: AWAY}}\nresources:\n" + grpBucket("f", "", "F_KEY") +
			"targets: {dev: {runtime: docker-compose, default_composition: by-id, composition: {f: by-id}}}\n", endsFree, 0,
			`if the resource "f" comes to use "oss-local" through a change of composition as well, which another finding asks for, the entry "api" gets one name from the resource "f" and from the secret "h", so decide which of them the code reads under that name; ` + reserved},
		{"nothing else either", "name: s\nentries: {api: {path: a, uses: [g, k, h]}, web: {path: w, uses: [h, f]}}\n" + secrets("name: A, path: C", "name: D, path: D", "name: C, path: A") +
			"resources:\n" + grpBucket("f", ", composition: by-id", "B") + grpBucket("g", ", composition: by-id", "A") +
			"seams: {W: {impl: x, path: a, uses: [k, g]}}\ntargets: {dev: {runtime: docker-compose, default_composition: by-id, composition: {g: by-id}}}\n", endsFree, 0, reserved},
		// The word is over two resources: the one that this target has a word for as well is not given, and the other one is.
		{"one of two resources is given", "name: s\nentries: {api: {path: a, uses: [k, b, g]}, web: {path: w, uses: [b, f, h]}}\n" + secrets("name: C, path: D", "name: D, path: D", "name: A, path: D") +
			"resources:\n" + grpBucket("f", "", "C") + grpBucket("g", "", "A") +
			"seams: {W: {impl: x, path: a, uses: [g, b, f]}}\ntargets: {dev: {runtime: docker-compose, default_composition: by-id, composition: {f: by-id}}}\n", endsBlocked, 1,
			`to change together what follows is not enough, since the entry "api" would then get a name from the secret "b" that the secret "k" keeps, so decide which of these bindings changes: ` +
				`the entry "api" gets a name that this change would give it from the secret "b" now, which is to get another name itself: the names of the resource "g" and the secret "b" have to be changed together, by hand, and ` +
				`if the resource "f" comes to use "oss-local" through a change of composition as well, which another finding asks for, the entry "web" gets one name from the resource "f" and from the secret "h", so decide which of them the code reads under that name; ` + reserved},
	} {
		if formerPlan(c.text) == nil {
			t.Errorf("%s: the old parser refuses it", c.name)
		}
		s := checked(t, c.text)
		v := namesOf(t, s, byDefault)
		own := 0
		for _, one := range v.conflicts {
			if one.via == nil && v.chain != nil && !v.chain.isMoot(one.cell) {
				own++
			}
		}
		if v.standing != needsTogether || v.chain == nil || v.chain.end != c.end || own != c.own {
			t.Errorf("%s: %+v, %+v", c.name, v, v.chain)
		}
		if hint := told(t, s, byDefault).hint(); hint != c.hint {
			t.Errorf("%s: %s", c.name, hint)
		}
	}
}

// TestGroupOfAWord: of what speaks against taking out the word by-id the change is told of what
// needs no second change first, and two words that only do it together are held against a name.
func TestGroupOfAWord(t *testing.T) {
	text := "name: s\nentries: {api: {path: a, uses: [g, b]}}\nsecrets: {a: {from: env, name: Q}, b: {from: env, name: T, path: Z}}\nresources:\n" + grpBucket("f", "", "Q") + grpBucket("g", "", "T") +
		"seams: {W: {impl: x, path: a, uses: [f, a]}}\ntargets: {dev: {runtime: docker-compose, default_composition: by-id}}\n"
	if formerPlan(text) == nil {
		t.Fatal("the old parser refuses it")
	}
	const byDefault = "default-by-id not-carried /targets/dev/default_composition"
	s := checked(t, text)
	if v := namesOf(t, s, byDefault); v.standing != needsTogether || v.chain == nil || v.chain.end != endsFree || v.chain.beside == nil {
		t.Errorf("%+v", v)
	}
	wants(t, told(t, s, byDefault), "several buckets", 0, []string{`the names of the resource "g" and the secret "b" have to be changed together, by hand, and if the resource "f" is added to "uses" of the entry "api" as well`}, nil)

	text = "name: s\nentries: {api: {uses: [f, b]}}\nsecrets: {b: {from: env, name: N, path: F_KEY}}\nresources:\n" + grpBucket("f", ", composition: by-id", "F_KEY") +
		"targets: {dev: {runtime: docker-compose, composition: {f: by-id}}}\n"
	if formerPlan(text) == nil {
		t.Fatal("the old parser refuses it")
	}
	s = checked(t, text)
	wants(t, told(t, s, "resource-by-id not-carried /resources/f/composition"), "the word of the resource", 1, nil, []string{"one setting name"})
	wants(t, told(t, s, "override-by-id not-carried /targets/dev/composition/f"), "the word of the target", 0,
		[]string{`the entry "api" would get one setting name from the resource "f" and from the secret "b"`}, nil)
}

// Where the budget does not reach for the groups, all else that is found stays, with the same
// offers, and it is said that they are not settled.
func TestGroupsPastTheBudget(t *testing.T) {
	text := "name: s\nentries: {api: {path: a, uses: [g, b]}}\nsecrets: {a: {from: env, name: Q}, b: {from: env, name: T, path: Z}}\nresources:\n" + grpBucket("f", "", "Q") + grpBucket("g", "", "T") +
		"seams: {W: {impl: x, path: a, uses: [f, a]}}\ntargets: {dev: {runtime: docker-compose, default_composition: by-id}}\n"
	before, groups := groupStepsOf(t, text)
	if groups == 0 {
		t.Fatal("no group")
	}
	whole := unversionedWithin(t, text, before+groups)
	for _, steps := range []int{before, before + groups - 1} {
		cut, open := unversionedWithin(t, text, steps), 0
		if len(cut) != len(whole) {
			t.Fatalf("%d steps: %d findings, want %d", steps, len(cut), len(whole))
		}
		for i := range cut {
			a, b := cut[i], whole[i]
			if strings.Contains(a.Hint, notSettled) {
				open++
				a.Hint, b.Hint = "", ""
			}
			if !reflect.DeepEqual(a, b) {
				t.Errorf("%d steps: %+v, want %+v", steps, a, b)
			}
		}
		if open == 0 {
			t.Errorf("%d steps: nothing is said not to be settled", steps)
		}
	}
	if codes(unversionedWithin(t, text, before-1))[diag.DefinitionTooLarge.String()] != 1 {
		t.Error("one step less than all else takes is enough")
	}

	f := fileOf(t, text)
	f.work = newWork(before + groups - 1)
	r, why := f.report(), 0
	for _, c := range r.met.counsels(r.returned) {
		for _, one := range c.reasons {
			if one.names != nil && one.names.chain != nil {
				if why++; openWhyOf(one.names.chain) != 5 {
					t.Errorf("%+v", one.names.chain)
				}
			}
		}
	}
	if why == 0 || f.work.out {
		t.Errorf("%d not settled, out %t", why, f.work.out)
	}
}

// The word for all resources of a target tells of each of them, and what follows from taking it
// out is said with what else decides.
func TestWordOfSeveralResources(t *testing.T) {
	const byDefault = "default-by-id not-carried /targets/dev/default_composition"
	text := "name: s\nentries: {api: {path: a, uses: [f, g, p, q]}}\nsecrets: {p: {from: env, name: P}, q: {from: env, name: Q}}\nresources:\n" + grpBucket("f", "", "P") + grpBucket("g", "", "Q") +
		"targets: {dev: {runtime: docker-compose, default_composition: by-id}}\n"
	if formerPlan(text) == nil {
		t.Fatal("the old parser refuses it")
	}
	s := checked(t, text)
	if v := namesOf(t, s, byDefault); v.standing != hasFixedOwner || len(v.conflicts) != 2 || v.partly {
		t.Errorf("%+v", v)
	}
	c := told(t, s, byDefault)
	wants(t, c, "two resources", 0, []string{
		`from the resource "f", and it already gets that name from the secret "p"`, `from the resource "g", and it already gets that name from the secret "q"`,
	}, []string{"more names"})
	t.Log(c.hint())

	text = "name: s\nentries: {api: {path: a, uses: [f, b]}}\nsecrets: {b: {from: env, name: R, path: Q}}\nresources:\n" + grpBucket("f", ", composition: by-id", "Q") +
		"targets: {dev: {runtime: docker-compose, entries: {api: container}, composition: {f: by-id}}}\n"
	if formerPlan(text) == nil {
		t.Fatal("the old parser refuses it")
	}
	c = told(t, checked(t, text), "resource-by-id not-carried /resources/f/composition")
	wants(t, c, "the target has the word as well", 1, []string{`on a target that states none for the resource`, `where that is not "by-id" as well`}, nil)
	t.Log(c.hint())
}

// What is told of many things that one offer changes counts their names. Another source of a name is no
// other name, on either side of what is looked at, and a name that is not looked at is not claimed and
// not passed over in silence.
func TestNamesOfManyThings(t *testing.T) {
	const more, each = "more names come twice", "for each of these names"
	f := fileOf(t, "name: s\nentries: {api: {path: a}}\n")
	things := func(n int, setting string, late bool) (out []heldPart) {
		for i := range n {
			c := conflict{cell: cell{"api", setting}, standing: hasFixedOwner, taker: source{"resources", fmt.Sprintf("%s%04d", strings.ToLower(setting), i), "d"}, owners: []source{{"secrets", "of_" + strings.ToLower(setting), ""}}}
			v := &nameVerdict{conflicts: []conflict{c}}
			v.settle()
			out = append(out, heldPart{v, late})
		}
		return out
	}
	for _, c := range []struct {
		name            string
		all             []heldPart
		first           string // the name that is told first
		groups          int
		further, partly bool
	}{
		{"one name, one less than are looked at", things(mostExamined, "P", false), "P", 1, false, false},
		{"one name, as many as are looked at", things(mostExamined+1, "P", false), "P", 1, false, false},
		{"one name, one more", things(mostExamined+2, "P", false), "P", 1, false, true},
		{"one name, many more", things(3*mostExamined, "P", false), "P", 1, false, true},
		{"a second name that is looked at", append(things(mostExamined, "P", false), things(1, "Q", false)...), "P", 2, false, false},
		{"a second name that is not", append(things(mostExamined+1, "P", false), things(1, "Q", false)...), "P", 1, false, true},
		{"a name behind many that take another offer", append(things(2*mostExamined, "P", true), things(1, "Q", false)...), "Q", 1, false, true},
		{"four names", slices.Concat(things(9, "P", false), things(9, "Q", false), things(9, "R", false), things(9, "S", false)), "P", 3, true, false},
		{"three, and one that takes another offer", slices.Concat(things(9, "A", true), things(9, "Q", false), things(9, "R", false), things(9, "S", false)), "Q", 3, false, true},
	} {
		w := &judging{proposals: &proposals{f: f}}
		v := w.merged(c.all, &knownJoins{map[heldPart]int{}, map[string]*nameVerdict{}})
		is, said := f.tellConflicts(v, shown), f.sayNames(v, shown)
		if len(is.groups) != c.groups || is.groups[0].cells[0].setting != c.first || is.further != c.further || is.partly != c.partly {
			t.Errorf("%s: %d groups, further %t, partly %t: %+v", c.name, len(is.groups), is.further, is.partly, is.groups[0].cells)
		}
		if strings.Contains(said, more) != c.further || strings.Contains(said, each) != (c.groups > 1) || strings.Contains(said, notAllTold) != (c.partly && !c.further) {
			t.Errorf("%s: %s", c.name, said)
		}
	}

	// A weaker reason at another name behind many is said to be there on both sides of what is looked at.
	weaker := func(as standing) *nameVerdict {
		q := things(1, "Q", false)[0].conflicts[0]
		q.standing = as
		v := &nameVerdict{conflicts: []conflict{q}}
		v.settle()
		return v
	}
	for _, n := range []int{mostExamined, mostExamined + 1} {
		w := &judging{proposals: &proposals{f: f}}
		v := w.merged(append(things(n, "P", false), heldPart{weaker(needsTogether), false}), &knownJoins{map[heldPart]int{}, map[string]*nameVerdict{}})
		said := f.sayNames(v, shown)
		if v.partly != (n > mostExamined) || !strings.Contains(said, notAllTold) || strings.Contains(said, more) || strings.Contains(said, each) {
			t.Errorf("%d fixed parts, cut %t: %s", n, v.partly, said)
		}
	}

	// Where nothing that was looked at is left, that something was not is said all the same.
	v := &nameVerdict{standing: needsTogether, partly: true, conflicts: []conflict{{cell: cell{"api", "P"}, standing: needsTogether}}, chain: &chain{moot: []cell{{"api", "P"}}}}
	if said := f.sayNames(v, shown); said != notAllLookedAt {
		t.Error(said)
	}

	// What was looked at and is only not told is not said to be left out of the looking.
	v = &nameVerdict{conflicts: append(weaker(isContested).conflicts, conflict{cell: cell{"api", "P"}, standing: needsTogether}), chain: &chain{moot: []cell{{"api", "P"}}}}
	v.settle()
	if said := f.sayNames(v, shown); said != "there can be more than is told here" {
		t.Error(said)
	}
}

// What the removal of the default brings about by itself decides, and not what takes the removal of
// another word as well, whoever has the name that this is about.
func TestConflictsOfThisEditAlone(t *testing.T) {
	const byDefault = "default-by-id not-carried /targets/dev/default_composition"
	for _, c := range []struct {
		p, q string
		as   standing
	}{
		{", path: NEXT_P", ", path: NEXT_Q", needsTogether}, {"", ", path: NEXT_Q", needsTogether}, {", path: NEXT_P", "", hasFixedOwner}, {"", "", hasFixedOwner},
	} {
		text := "name: s\nentries: {api: {path: a, uses: [b00, z, p, q]}}\nsecrets: {p: {from: env, name: P" + c.p + "}, q: {from: env, name: Q" + c.q + "}}\nresources:\n" + grpBucket("b00", "", "P") + grpBucket("z", "", "Q") +
			"targets: {dev: {runtime: docker-compose, entries: {api: container}, default_composition: by-id, composition: {b00: by-id}}}\n"
		s := checked(t, text)
		v := namesOf(t, s, byDefault)
		if v.standing != c.as || v.decisive.taker.id != "z" || v.decisive.owner().id != "q" || v.decisive.premise() != byItself || (v.chain != nil) != (c.as == needsTogether) || len(v.conflicts) != 2 {
			t.Errorf("%+v: %+v", c, v)
		}
		hint := told(t, s, byDefault)
		wants(t, hint, fmt.Sprint(c), 0, []string{`the resource "z"`, `the secret "q"`}, []string{"more names", "each of these names"})
		// The bucket that keeps its word is there only under a condition, beside the group.
		own, _, _ := strings.Cut(hint.hint(), `, and if the resource "b00" comes to use "oss-local" through a change of composition as well`)
		if strings.Contains(own, `"b00"`) || strings.Contains(own, `the secret "p"`) {
			t.Errorf("%+v: %s", c, own)
		}
		t.Logf("%+v: %s", c, hint.hint())
	}

	// Where nothing comes about by itself, what else it takes is said.
	text := "name: s\nentries: {api: {path: a, uses: [b00, p]}}\nsecrets: {p: {from: env, name: P}}\nresources:\n" + grpBucket("b00", "", "P") +
		"targets: {dev: {runtime: docker-compose, entries: {api: container}, default_composition: by-id, composition: {b00: by-id}}}\n"
	c := told(t, checked(t, text), byDefault)
	const alone = `if the resource "b00" comes to use "oss-local" through the changes of composition, the entry "api" would get one setting name from the resource "b00", and it already gets that name from the secret "p"`
	wants(t, c, "both words", 0, []string{alone}, nil)
	t.Log(c.hint())

	// The same where two others have to go, and it does not say that one is enough.
	text = strings.Replace(text, "b00: {type: bucket", "b00: {type: bucket, composition: by-id", 1)
	c = told(t, checked(t, text), byDefault)
	wants(t, c, "all three words", 0, []string{alone}, []string{"a change of composition", "another composition"})
	t.Log(c.hint())
}

// Of two names that one change brings about, the one that a fixed owner has decides. That there is another
// one, which could be changed together, is not passed over in silence.
func TestOtherNameOfThisEditIsNotSilent(t *testing.T) {
	text := "name: s\nentries: {api: {path: a, uses: [b00, z, p, q]}}\nsecrets: {p: {from: env, name: P}, q: {from: env, name: Q, path: NEXT_Q}}\nresources:\n" + grpBucket("b00", "", "P") + grpBucket("z", "", "Q") +
		"targets: {dev: {runtime: docker-compose, entries: {api: container}, default_composition: by-id}}\n"
	c := told(t, checked(t, text), "default-by-id not-carried /targets/dev/default_composition")
	const whole = `the entry "api" would get one setting name from the resource "b00", and it already gets that name from the secret "p", and there can be more than is told here, and an entry can have a name from one source only: decide which of these bindings changes`
	wants(t, c, "two names", 0, []string{whole}, []string{"more names", "each of these names", `"z"`, `"q"`})
	t.Log(c.hint())
}

// What is there at a second name is said to be there, whatever keeps it from being told, but for what the
// group takes back itself.
func TestOmissionIsSaidForEveryReason(t *testing.T) {
	f := fileOf(t, "name: s\nentries: {api: {path: a}}\nsecrets: {a: {from: env, name: A}, b: {from: env, name: B}, c: {from: env, name: C}, d: {from: env, name: D}}\n")
	at := func(setting, taker, owner string, as standing) conflict {
		return conflict{cell: cell{"api", setting}, standing: as, taker: source{"secrets", taker, ""}, owners: []source{{"secrets", owner, ""}}}
	}
	weaker, late, routed := at("Q", "c", "d", isContested), at("Q", "c", "d", needsTogether), at("Q", "c", "d", needsTogether)
	late.late, routed.via = true, &act{brings: true, source: source{"secrets", "c", ""}, entry: "api"}
	for name, second := range map[string]conflict{"weaker": weaker, "composition": late, "route": routed} {
		for _, moot := range []bool{false, true} {
			v := &nameVerdict{conflicts: []conflict{at("P", "a", "b", needsTogether), second}, chain: &chain{}}
			if moot {
				v.chain.moot = []cell{second.cell}
			}
			v.settle()
			said := f.sayNames(v, shown)
			if !strings.Contains(said, `the secret "b"`) || strings.Contains(said, notAllTold) == moot || strings.Contains(said, "more names") || strings.Contains(said, `the secret "d"`) {
				t.Errorf("%s, moot %t: %s", name, moot, said)
			}
		}
	}

	// What is told beside the group is not left out.
	v := &nameVerdict{conflicts: []conflict{at("P", "a", "b", needsTogether), routed}, chain: &chain{beside: &beside{conflict: routed, does: *routed.via}}}
	v.settle()
	if said := f.sayNames(v, shown); !strings.Contains(said, `the secret "d"`) || strings.Contains(said, notAllTold) {
		t.Error(said)
	}
}

// Many conditions of one name are looked at once each, and a name behind them is still found.
func TestConditionsOfOneName(t *testing.T) {
	f := fileOf(t, "name: s\nentries: {api: {path: a}}\n")
	verdict := func(of map[string]int) *nameVerdict {
		v := &nameVerdict{}
		for setting, n := range of {
			for i := range n {
				taker := source{"resources", fmt.Sprintf("%s%04d", strings.ToLower(setting), i), "d"}
				v.conflicts = append(v.conflicts, conflict{cell: cell{"api", setting}, standing: hasFixedOwner, taker: taker, owners: []source{{"secrets", "p", ""}}, via: &act{true, taker, "api", false}})
			}
		}
		v.settle()
		return v
	}
	for _, c := range []struct {
		of              map[string]int
		further, partly bool
	}{
		{map[string]int{"P": 3}, false, false}, {map[string]int{"P": 1000}, false, true}, {map[string]int{"P": 1000, "Q": 1}, true, true}, {map[string]int{"P": 1000, "Q": 1000}, true, true},
	} {
		v := verdict(c.of)
		is, said := f.tellConflicts(v, shown), f.sayNames(v, shown)
		if is.visits > len(v.conflicts) || len(is.groups) != 3 || is.further != c.further || is.partly != c.partly {
			t.Errorf("%v: %d visits of %d, %d groups, further %t, partly %t", c.of, is.visits, len(v.conflicts), len(is.groups), is.further, is.partly)
		}
		if strings.Contains(said, "more names come twice") != c.further || strings.Contains(said, "for each of these names") != c.further || strings.Contains(said, notAllTold) != (c.partly && !c.further) {
			t.Errorf("%v: %s", c.of, said)
		}
	}

	// The same of a file: a wagon that brings five buckets, which all take the name of one secret.
	text, err := os.ReadFile(filepath.Join("..", "..", "testdata", "hints", "one-name-many-conditions.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	c := told(t, checked(t, string(text)), "default-by-id not-carried /targets/dev/default_composition")
	wants(t, c, "five buckets", 0, []string{`if the resource "b00" is added to "uses" of the entry "api"`, notAllTold}, []string{"more names", "each of these names"})
	t.Log(c.hint())
}
