package fate

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// A hint counts names and not what they come from. The three files are of a review, and the others here
// have the shape of them, with more buckets or fewer.

// decNotExamined is in what a hint says where not all that could be told was looked at.
const decNotExamined = "there can be more "

// decToldLess is how that is said behind conflicts that are told.
const decToldLess = ", and there can be more than is told here"

// decManyBuckets has k buckets b, z and some secrets, all used by one entry. The default of the target
// says by-id, and with overridden so it does of each b.
func decManyBuckets(k int, zKey, secrets string, overridden bool) string {
	var ids, resources, of []string
	bucket := func(id, key string) {
		upper := strings.ToUpper(id)
		ids = append(ids, id)
		resources = append(resources, fmt.Sprintf("  %s: {type: bucket, settings: {bucket: %[2]s_B, endpoint: %[2]s_E, region: %[2]s_R, access_key_id: %[3]s, secret_access_key: %[2]s_S}}\n", id, upper, key))
	}
	for i := range k {
		bucket(fmt.Sprintf("b%02d", i), "P")
		of = append(of, fmt.Sprintf("b%02d: by-id", i))
	}
	bucket("z", zKey)
	for _, line := range strings.Split(strings.TrimSuffix(secrets, "\n"), "\n") {
		ids = append(ids, line[2:3])
	}
	text := "name: s\nentries:\n  api: {path: a, uses: [" + strings.Join(ids, ", ") + "]}\nsecrets:\n" + secrets + "resources:\n" + strings.Join(resources, "") +
		"targets:\n  dev:\n    runtime: docker-compose\n    entries: {api: container}\n    default_composition: by-id\n"
	if overridden {
		text += "    composition: {" + strings.Join(of, ", ") + "}\n"
	}
	return text
}

func decSourcesOfOneName(k int) string {
	return decManyBuckets(k, "P", "  p: {from: env, name: P}\n", false)
}

func decOverridden(k int) string { return decPaths(k, true, true) }

// decPaths is the same file with a path for each of the two secrets or without.
func decPaths(k int, p, q bool) string {
	path := func(has bool, name string) string {
		if has {
			return ", path: NEXT_" + name
		}
		return ""
	}
	return decManyBuckets(k, "Q", "  p: {from: env, name: P"+path(p, "P")+"}\n  q: {from: env, name: Q"+path(q, "Q")+"}\n", true)
}

// decOneNameWrong says what is wrong with a hint for a file in which one name comes twice, and the secret
// p has it.
func decOneNameWrong(hint string) (wrong []string) {
	if !decHasAll(hint, `the entry "api"`, `the secret "p"`) || !strings.Contains(hint, `the resource "b00"`) && !strings.Contains(hint, `the resource "z"`) {
		wrong = append(wrong, "the entry, the secret and one of the buckets are not named")
	}
	return append(wrong, decSeveralNames(hint)...)
}

// decSeveralNames says which words of a hint are for more than one name.
func decSeveralNames(hint string) (wrong []string) {
	for _, words := range []string{moreNames, "each of these names", besidesThat} {
		if strings.Contains(hint, words) {
			wrong = append(wrong, fmt.Sprintf("there is one name, and it says %q", words))
		}
	}
	return wrong
}

var decBucketOrP = regexp.MustCompile(`the resource "b\d\d"|the secret "p"`)

var decIf = regexp.MustCompile(`\bif `)

// decByItself is what a hint says without a condition: of each part of it, what stands before the first.
func decByItself(hint string) string {
	var own []string
	for _, part := range strings.Split(hint, "; ") {
		if at := decIf.FindStringIndex(part); at != nil {
			part = strings.TrimSuffix(part[:at[0]], besidesThat)
		}
		own = append(own, part)
	}
	return strings.Join(own, "; ")
}

// decPairWrong is the same where the one name is that of z, which the secret q has and can leave. The other
// buckets keep a word that decides before the default, so they have a part only in what another change would do.
func decPairWrong(hint string) (wrong []string) {
	if own := decByItself(hint); !decHasAll(own, `the entry "api"`, `the resource "z"`, `the secret "q"`, inOneGo) {
		wrong = append(wrong, "it does not tell that z and q change together")
	}
	return append(wrong, decOthersTold(hint)...)
}

// decKeptWrong is the same where q has nowhere to go, and keeps the name.
func decKeptWrong(hint string) (wrong []string) {
	own := decByItself(hint)
	if !decHasAll(own, `the entry "api"`, `the resource "z"`, hasAnOwner+` the secret "q"`) {
		wrong = append(wrong, "it does not tell that q keeps the name that z needs")
	}
	if strings.Contains(own, inOneGo) {
		wrong = append(wrong, "it tells of a change together, and q cannot change")
	}
	return append(wrong, decOthersTold(hint)...)
}

// decOthersTold says what of the other buckets and of p is told as if it came about by this change alone.
func decOthersTold(hint string) (wrong []string) {
	own := decByItself(hint)
	if other := decBucketOrP.FindString(own); other != "" {
		wrong = append(wrong, other+" is told as if this change alone gave it a name")
	}
	return append(wrong, decSeveralNames(own)...)
}

var decAdded = regexp.MustCompile(`if the resource "(b\d\d)" is added to "uses" of the entry "api"`)

// decConditionsWrong is the same where the default alone brings nothing, and each of five buckets the name of
// p once it is added to the entry: it is one name, and what is not told of the five is said to be left out.
func decConditionsWrong(hint string) (wrong []string) {
	told := map[string]bool{}
	for _, one := range decAdded.FindAllStringSubmatch(hint, -1) {
		told[one[1]] = true
	}
	if len(told) == 0 || !strings.Contains(hint, `the secret "p"`) {
		wrong = append(wrong, "no bucket is told with its condition and p")
	}
	if left := strings.Contains(hint, decNotExamined); left != (len(told) < 5) {
		wrong = append(wrong, fmt.Sprintf("%d of 5 conditions are told, and that some are left out is %t", len(told), left))
	}
	if other := decBucketOrP.FindString(decByItself(hint)); other != "" {
		wrong = append(wrong, other+" is told without a condition")
	}
	for _, words := range []string{moreNames, "each of these names"} {
		if strings.Contains(hint, words) {
			wrong = append(wrong, fmt.Sprintf("there is one name, and it says %q", words))
		}
	}
	return wrong
}

// TestDecisionNamesAreCounted holds the hint of the default in the files to what the editor makes
// of them.
func TestDecisionNamesAreCounted(t *testing.T) {
	for _, c := range []struct {
		name, made string
		then       map[string][]string // which of its names the entry has from several once the default is gone
		wrong      func(string) []string
	}{
		{"one-name", decSourcesOfOneName(32), map[string][]string{"P": {"p", "z"}}, decOneNameWrong},
		{"control", decOverridden(1), map[string][]string{"Q": {"q", "z"}}, decPairWrong},
		{"surviving-name", decOverridden(32), map[string][]string{"Q": {"q", "z"}}, decPairWrong},
		{"mixed", decPaths(1, false, true), map[string][]string{"Q": {"q", "z"}}, decPairWrong},
		{"fixed", decPaths(1, false, false), map[string][]string{"Q": {"q", "z"}}, decKeptWrong},
		{"one-name-many-conditions", "", map[string][]string{}, decConditionsWrong},
	} {
		t.Run(c.name, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "hints", c.name+".yaml"))
			if err != nil {
				t.Fatal(err)
			}
			text := string(data)
			if c.made != "" && text != c.made {
				t.Errorf("the files that are made here have another shape:\n%s", c.made)
			}
			if formerPlan(text) == nil {
				t.Fatal("the old parser refuses it")
			}
			s := checked(t, text)
			hand := changesByHand(t, s)
			several := map[string][]string{}
			for name, from := range hand.counted(1 << hand.numberOf(decTheDefault))["api"] {
				if len(from) < 2 {
					continue
				}
				for _, o := range from {
					if c.name != "one-name" || !strings.HasPrefix(o.id, "b") { // there each b gives what z gives
						several[name] = append(several[name], o.id)
					}
				}
				slices.Sort(several[name])
			}
			if fmt.Sprint(several) != fmt.Sprint(c.then) {
				t.Errorf("without the default the entry has twice %v, and not %v", several, c.then)
			}
			hint := told(t, s, decTheDefaultFinding).hint()
			t.Log(hint)
			for _, wrong := range c.wrong(hint) {
				t.Errorf("%s: %.1200s", wrong, hint)
			}
		})
	}
}

// TestDecisionNamesOfMoreSources: more buckets with one name are no more names, and more that keep a word
// of their own hide nothing.
func TestDecisionNamesOfMoreSources(t *testing.T) {
	for _, c := range []struct {
		name  string
		text  func(int) string
		wrong func(string) []string
	}{{"sources of one name", decSourcesOfOneName, decOneNameWrong}, {"buckets with a word of their own", decOverridden, decPairWrong}} {
		t.Run(c.name, func(t *testing.T) {
			failed, first := []int{}, ""
			for k := 1; k <= 40; k++ {
				hint := told(t, checked(t, c.text(k)), decTheDefaultFinding).hint()
				if wrong := c.wrong(hint); len(wrong) > 0 {
					if failed = append(failed, k); first == "" {
						first = fmt.Sprintf("%s: %.900s", strings.Join(wrong, "; "), hint)
					}
				}
			}
			if len(failed) > 0 {
				t.Errorf("wrong with %v more, first %s", failed, first)
			}
		})
	}
}

// TestDecisionPathsOfTheSecrets: what the default brings alone is told whatever the secrets were before,
// since the buckets that p is held against keep a word of their own.
func TestDecisionPathsOfTheSecrets(t *testing.T) {
	for _, p := range []bool{false, true} {
		for _, q := range []bool{false, true} {
			t.Run(fmt.Sprintf("path of p %t, of q %t", p, q), func(t *testing.T) {
				is := decKeptWrong
				if q {
					is = decPairWrong
				}
				for k := 1; k <= 9; k++ {
					hint := told(t, checked(t, decPaths(k, p, q)), decTheDefaultFinding).hint()
					if wrong := is(hint); len(wrong) > 0 {
						t.Errorf("%d buckets with a word of their own: %s: %.900s", k, strings.Join(wrong, "; "), hint)
					}
				}
			})
		}
	}
}

// decFixture is a file of a review.
func decFixture(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "hints", name+".yaml"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// decComposed are words of which a condition has one if it speaks of the composition that comes about.
var decComposed = regexp.MustCompile(`composition|oss-local|\bprovide[sd]?\b`)

// decConditionWrong says what is wrong with a hint in which b00 and p meet only once b00 has another
// composition, in whatever number of changes.
func decConditionWrong(hint string) (wrong []string) {
	if other := decBucketOrP.FindString(decByItself(hint)); other != "" {
		wrong = append(wrong, other+" is told without a condition")
	}
	at := decIf.FindStringIndex(hint)
	if at == nil {
		return append(wrong, "there is no condition")
	}
	clause, _, _ := strings.Cut(hint[at[0]:], "; ")
	if !decHasAll(clause, `the entry "api"`, `the resource "b00"`, `the secret "p"`) {
		wrong = append(wrong, "the condition does not have the entry, the bucket and the secret")
	}
	if !decComposed.MatchString(clause) {
		wrong = append(wrong, "the condition is not one about a composition")
	}
	if strings.Contains(clause, "another name") {
		wrong = append(wrong, "it asks for another name, and the bucket has that name already")
	}
	if strings.Contains(clause, "another composition") {
		wrong = append(wrong, "it says that one composition more is enough")
	}
	return wrong
}

// TestDecisionCompositionInForce: a bucket gets the key of its own engine once no word is left that keeps
// it by-id. The rows are those of a review: what is taken out beside the default, and who gives P then.
func TestDecisionCompositionInForce(t *testing.T) {
	const override, resource = "/targets/dev/composition/b00", "/resources/b00/composition"
	for _, c := range []struct {
		name string
		text string
		rows map[string][]string // the further removals and the sources of P
	}{
		{"three-by-id", decFixture(t, "three-by-id"), map[string][]string{"": {"p"}, override: {"p"}, resource: {"p"}, override + " " + resource: {"b00", "p"}}},
		{"mixed", decFixture(t, "mixed"), map[string][]string{"": {"p"}, override: {"b00", "p"}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := checked(t, c.text)
			hand := changesByHand(t, s)
			for further, want := range c.rows {
				set := handSet(1) << hand.numberOf(decTheDefault)
				for _, pointer := range strings.Fields(further) {
					set |= 1 << hand.numberOf(pointer)
				}
				var ids []string
				for _, o := range hand.counted(set)["api"]["P"] {
					ids = append(ids, o.id)
				}
				if slices.Sort(ids); !slices.Equal(ids, want) {
					t.Errorf("without the default and [%s] P comes from %v, and not %v", further, ids, want)
				}
			}
			hint := told(t, s, decTheDefaultFinding).hint()
			t.Log(hint)
			for _, wrong := range decConditionWrong(hint) {
				t.Errorf("%s: %s", wrong, hint)
			}
		})
	}
	t.Run("mixed with no override", func(t *testing.T) {
		text := strings.Replace(decFixture(t, "mixed"), "    composition: {b00: by-id}\n", "", 1)
		s := checked(t, text)
		hand := changesByHand(t, s)
		hint := told(t, s, decTheDefaultFinding).hint()
		t.Log(hint)
		if own := decByItself(hint); strings.Contains(text, "b00: by-id") || !decHasAll(own, `the entry "api"`, `the resource "b00"`, `the secret "p"`) {
			t.Errorf("the default alone gives the bucket its key now, and that is not told: %s", hint)
		}
		var ids []string
		for _, o := range hand.counted(1 << hand.numberOf(decTheDefault))["api"]["Q"] {
			ids = append(ids, o.id)
		}
		if slices.Sort(ids); !slices.Equal(ids, []string{"q", "z"}) {
			t.Errorf("without the default Q comes from %v, and not from q and z", ids)
		}
		if !decHasAll(hint, `the resource "z"`, `the secret "q"`) && !strings.Contains(hint, decNotExamined) && !strings.Contains(hint, moreNames) {
			t.Errorf("the default alone gives a second name twice, and the hint is silent on it: %s", hint)
		}
	})
}

// decReplaced is a text with one part changed, which has to be there.
func decReplaced(t *testing.T, text, old, now string) string {
	t.Helper()
	if strings.Count(text, old) != 1 {
		t.Fatalf("%q is not there once:\n%s", old, text)
	}
	return strings.Replace(text, old, now, 1)
}

// TestDecisionNothingIsPassedOver: z and q meet on Q once the default is gone, and that is told each time.
// Whatever keeps b00 and p from being told beside it, the hint says that there is more, or tells them with
// what they need. The rows vary the files of a review.
func TestDecisionNothingIsPassedOver(t *testing.T) {
	const wagon, override = "/seams/W/uses", "/targets/dev/composition/b00"
	route, fixed := decFixture(t, "route-and-direct"), decFixture(t, "fixed")
	for _, c := range []struct {
		name, text string
		with       string              // the other change that the second conflict needs
		alone      map[string][]string // who gives P and Q once the default is gone
		both       map[string][]string // and with that change made as well
		notice     bool
	}{
		{"no other conflict", decReplaced(t, route, "access_key_id: P,", "access_key_id: B00_K,"), wagon,
			map[string][]string{"P": {"p"}, "Q": {"q", "z"}}, map[string][]string{"P": {"p"}, "Q": {"q", "z"}}, false},
		{"a weaker one of the change alone", decReplaced(t, decReplaced(t, fixed, "    composition: {b00: by-id}\n", ""), "name: P}", "name: P, path: NEXT_P}"), "",
			map[string][]string{"P": {"b00", "p"}, "Q": {"q", "z"}}, nil, true},
		{"one that needs a composition", fixed, override,
			map[string][]string{"P": {"p"}, "Q": {"q", "z"}}, map[string][]string{"P": {"b00", "p"}, "Q": {"q", "z"}}, true},
		{"one that needs a resource in uses", route, wagon,
			map[string][]string{"P": {"p"}, "Q": {"q", "z"}}, map[string][]string{"P": {"b00", "p"}, "Q": {"q", "z"}}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := checked(t, c.text)
			hand := changesByHand(t, s)
			is := func(set handSet, want map[string][]string) {
				names := hand.counted(set)["api"]
				for name, ids := range want {
					var have []string
					for _, o := range names[name] {
						have = append(have, o.id)
					}
					if slices.Sort(have); !slices.Equal(have, ids) {
						t.Errorf("after %v %s comes from %v, and not %v", hand.said(set), name, have, ids)
					}
				}
			}
			root := handSet(1) << hand.numberOf(decTheDefault)
			is(root, c.alone)
			if c.with != "" {
				is(root|1<<hand.numberOf(c.with), c.both)
			}
			hint := told(t, s, decTheDefaultFinding).hint()
			t.Log(hint)
			if !decHasAll(decByItself(hint), `the entry "api"`, `the resource "z"`, hasAnOwner+` the secret "q"`) {
				t.Errorf("z and q are not told: %s", hint)
			}
			second := decHasAll(hint, `the resource "b00"`, `the secret "p"`) // with what it needs, by the next check
			if c.with != "" && decBucketOrP.MatchString(decByItself(hint)) {
				t.Errorf("b00 or p is told as if the default alone brought them together: %s", hint)
			}
			more := strings.Contains(hint, moreNames)
			if more && len(c.alone["P"]) < 2 {
				t.Errorf("one name comes twice by the default alone, and it says that there are more: %s", hint)
			}
			if said := strings.Contains(hint, decNotExamined) || more || second; said != c.notice {
				t.Errorf("that there is another conflict is %t, and it says so %t: %s", c.notice, said, hint)
			}
		})
	}
}
