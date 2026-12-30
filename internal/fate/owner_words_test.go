package fate

import (
	"slices"
	"strings"
	"testing"
)

// The tests in the files owner_*_test.go say who may get a setting name. What gives an entry
// a name now stays its owner until the author changes the file. An offer is shown where the
// name that it gives is free for every entry that would receive it, and no other finding
// asks for the same name for the same entry.

// The words of each reason for which a name is not offered.
const (
	// inOneGo: what has the name is asked to leave it as well, in a swap or a chain.
	inOneGo = "have to be changed together"
	// hasAnOwner: what has the name keeps it.
	hasAnOwner = "already gets that name from"
	// twoAsk: nothing has the name, and two would get it.
	twoAsk = "decide which of them the code reads under that name"
	// nameTwice is how a finding tells that an entry has one name from two things.
	nameTwice = "one setting name"
)

const apiPlaced = "targets: {dev: {runtime: docker-compose, entries: {api: container}}}\n"

// decision is what one finding of a file shows.
type decision struct {
	finding     string
	offers      int
	says, never []string
}

func pathOf(secret string) string {
	return "secret-path-environment renamed /secrets/" + secret + "/path"
}

func typeNameOf(resource string) string {
	return "shared-type-name default-changed /resources/" + resource
}

// offered is a rename that is shown.
func offered(secret string) decision {
	return decision{pathOf(secret), 1, []string{`rename "path" to "name"`}, []string{inOneGo, hasAnOwner, twoAsk, unreadHint}}
}

// changedWith is one that waits for another change, which the author makes with it.
func changedWith(secret string) decision {
	return decision{pathOf(secret), 0, []string{inOneGo}, []string{twoAsk, `rename "path"`}}
}

// ownedBy is one whose name something keeps.
func ownedBy(secret, owner string) decision {
	return decision{pathOf(secret), 0, []string{hasAnOwner, owner}, []string{inOneGo, `rename "path"`}}
}

// contested is one that two ask for.
func contested(secret string, both ...string) decision {
	return decision{pathOf(secret), 0, append([]string{twoAsk}, both...), []string{inOneGo, hasAnOwner, `rename "path"`}}
}

// ruledSo says that a file of the old format gets these decisions.
func ruledSo(t *testing.T, name, text string, all ...decision) step {
	t.Helper()
	if formerPlan(text) == nil {
		t.Errorf("%s: the old parser refuses the file", name)
	}
	return ruledAnyway(t, name, text, all...)
}

// namedTogether says whether a finding of a report names all sources that give an entry one
// name.
func namedTogether(s step, entry string, things []source) bool {
	return slices.ContainsFunc(s.told, func(c counsel) bool { return saysTwice(s.f, c.hint(), entry, things) })
}

// followedSafely follows all that is shown, for the first and the second answer to each
// question: one offer after another from both sides, and in every order. An entry that ends
// with a name from two things is told so there, and all orders end alike.
func followedSafely(t *testing.T, name, text string) (last step) {
	t.Helper()
	for number := range 2 {
		for _, backwards := range []bool{false, true} {
			end, done := checked(t, text).oneByOne(t, number, backwards)
			if !done {
				t.Errorf("%s: answer %d, backwards %v: there is no end", name, number, backwards)
			}
			for what, things := range twiceIn(end.f) {
				if !namedTogether(end, what.entry, things) {
					t.Errorf("%s: answer %d, backwards %v: %q gets %s from %v, and no finding says so", name, number, backwards, what.entry, what.setting, things)
				}
			}
			last = end
		}
		way, _ := checked(t, text).toTheEnd(t, number)
		if wrong, end := untold(way); len(wrong) > 0 || end.earlier > 0 {
			t.Errorf("%s: answer %d: %q, %+v", name, number, wrong, end)
		}
		if ends := everyEnd(t, text, number); len(ends) != 1 {
			t.Errorf("%s: answer %d: %d ends:\n%s", name, number, len(ends), strings.Join(ends, "\n"))
		}
	}
	return last
}

// endsClean says besides that nothing is left to do and the file loads.
func endsClean(t *testing.T, name, text string) {
	t.Helper()
	for _, backwards := range []bool{false, true} {
		last, _ := checked(t, text).oneByOne(t, 1, backwards)
		if left := labels(last.found); len(left) > 0 {
			t.Errorf("%s: backwards %v: left are %q", name, backwards, left)
		}
		if twice := twiceIn(last.f); len(twice) > 0 {
			t.Errorf("%s: backwards %v: twice are %v", name, backwards, twice)
		}
		if bad := loading(t, last.tree); len(bad) > 0 {
			t.Errorf("%s: backwards %v: loading says %q", name, backwards, bad)
		}
	}
}

// hintOf is the hint for a part of the same file once it says its version. It names no
// secret and no resource.
func hintOf(t *testing.T, text, pointer string) string {
	t.Helper()
	hint, _ := HintsOf(fileOf(t, "caravan: '0.1'\n"+text).tree, plainly).Hint(pointer, true)
	if hint == "" {
		t.Errorf("no hint for %s in\n%s", pointer, text)
	}
	return hint
}

// saysAlike asks the same decision of the hint in a file that says its version, but for the
// names of things.
func saysAlike(t *testing.T, name, text string, all ...decision) {
	t.Helper()
	for _, d := range all {
		pointer := d.finding[strings.LastIndex(d.finding, " ")+1:]
		hint := hintOf(t, text, pointer)
		for _, words := range d.says {
			if !strings.Contains(words, "the secret ") && !strings.Contains(words, "the resource ") && !strings.Contains(hint, words) {
				t.Errorf("%s: the hint for %s does not say %q: %s", name, pointer, words, hint)
			}
		}
		for _, words := range d.never {
			if strings.Contains(hint, words) {
				t.Errorf("%s: the hint for %s says %q: %s", name, pointer, words, hint)
			}
		}
	}
}

// ruledAnyway does the same for a file that the old parser refuses.
func ruledAnyway(t *testing.T, name, text string, all ...decision) step {
	t.Helper()
	s := checked(t, text)
	for _, d := range all {
		wants(t, told(t, s, d.finding), name+", "+d.finding, d.offers, d.says, d.never)
	}
	return s
}
