package fate

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// What a hint tells is read here through the few words that are fixed, and held against what
// the enumeration says. Two things are kept apart: whether the author learns the decision with
// what decides it, wherever that stands in the hint, and whether the hint is worded as it has
// to be, with the reason that decides before the examples. A fault of the second kind alone
// begins with onlyWords.

const (
	onlyWords = "only the words: "

	toldNotEnough   = "not enough"
	toldIsNotEnough = "is not enough"
	toldNotKnown    = "not known to be enough"
	toldIsNotKnown  = "is not known to be enough"
	toldToChangeOne = "decide which of these bindings changes"

	// endOfBeside closes the one clause about a change that is none of those that change together.
	endOfBeside = "under that name"
	toldKeeps   = " keeps, so "
)

// besideStarts is how that clause begins, whatever the other change does. Then it says whether
// another finding asks for it.
var besideStarts = regexp.MustCompile(`, and if (the (?:secret|resource) "[^"]*"|an? (?:secret|resource)) (gets another name|comes to use "oss-local" through a change of composition|is added to "uses" of (?:the entry "[^"]*"|an entry)) as well(, which another finding asks for)?, `)

// ownersTold are the lists of what a hint says a name comes from already.
var ownersTold = regexp.MustCompile(`already gets? that name from ((?:(?:, or |, | or )?(?:the (?:secret|resource) "[^"]*"|an? (?:secret|resource)))+)`)

// entriesNamed are the entries that a hint names in one place.
var entriesNamed = regexp.MustCompile(`the (?:entry|entries) "[^"]*"(?:(?:, | and )"[^"]*")*`)

func thingOfOrigin(o origin) string { return o.section + " " + o.id }

// namedInHint is how a hint names an entry, a secret or a resource, or how it does where the ids are
// withheld.
func namedInHint(section, id string, hidden bool) string {
	one := map[string][2]string{"entries": {"the entry", "an entry"}, "secrets": {"the secret", "a secret"}, "resources": {"the resource", "a resource"}}[section]
	if hidden {
		return one[1]
	}
	return one[0] + fmt.Sprintf(" %q", id)
}

// entryNamed says whether a text names an entry, by itself or in a list of several.
func entryNamed(text, id string, hidden bool) bool {
	if hidden {
		return strings.Contains(text, "an entry") || strings.Contains(text, "some entries")
	}
	return slices.ContainsFunc(entriesNamed.FindAllString(text, -1), func(list string) bool { return strings.Contains(list, fmt.Sprintf("%q", id)) })
}

// inTurn says whether a text has some words one after another.
func inTurn(text string, words ...string) bool {
	for _, one := range words {
		at := strings.Index(text, one)
		if at < 0 {
			return false
		}
		text = text[at+len(one):]
	}
	return true
}

// besideTold is the clause of a hint about a change that is beside the group, or "", and whether
// it stands after all that is said of the group.
func besideTold(hint string) (clause string, last bool) {
	at := besideStarts.FindStringIndex(hint)
	if at == nil {
		return "", false
	}
	clause, _, _ = strings.Cut(hint[at[0]:], endOfBeside)
	if keeps, _, there := strings.Cut(clause, toldKeeps+toldToChangeOne); there {
		clause = keeps + toldKeeps
	}
	return clause, strings.Contains(hint[:at[0]], inOneGo) && !strings.Contains(hint[at[1]:], inOneGo)
}

// besideWrong says in what a hint does not tell what the enumeration has beside the group.
func besideWrong(hint string, e modelled, hidden bool) string {
	clause, last := besideTold(hint)
	switch {
	case e.beside == nil && clause == "":
		return ""
	case e.beside == nil:
		return "a proposal beside the group is told, and there is none"
	case clause == "":
		return "the proposal beside the group is not told"
	case len(besideStarts.FindAllString(hint, -1)) != 1:
		return "a proposal beside the group is told more than once"
	case !last:
		return "the proposal beside the group is not told after the group"
	case hidden && strings.Contains(strings.ReplaceAll(clause, `"uses"`, ""), `"`):
		return "the proposal beside the group is told with an id"
	}
	start := besideStarts.FindStringSubmatch(clause)
	rest := clause[len(start[0]):]
	taker, other := namedInHint("secrets", e.beside.taker, hidden), namedInHint(e.beside.owners[0].section, e.beside.owners[0].id, hidden)
	switch {
	case start[1] != taker || !strings.HasPrefix(start[2], "gets"):
		return "what the other change does is not told"
	case !strings.HasPrefix(rest, namedInHint("entries", e.beside.entry, hidden)+" gets one name from ") || !strings.Contains(rest, "from "+taker) || !strings.Contains(rest, "from "+other):
		return "the entry and both proposals are not named where one is beside the group"
	}
	return ""
}

// toldWrong says in what a hint does not tell what the enumeration says.
func toldWrong(hint string, e modelled, hidden bool) (wrong []string) {
	bad := func(format string, args ...any) { wrong = append(wrong, fmt.Sprintf(format, args...)) }
	badWords := func(format string, args ...any) { bad(onlyWords+format, args...) }
	has := func(words string) bool { return strings.Contains(hint, words) }
	// How the hint names one of the conflicts that decide, wherever and in whatever order.
	names := func(text string, c modelConflict) bool {
		return entryNamed(text, c.entry, hidden) && strings.Contains(text, namedInHint("secrets", c.taker, hidden)) &&
			slices.ContainsFunc(c.owners, func(o origin) bool { return strings.Contains(text, namedInHint(o.section, o.id, hidden)) })
	}
	if beside := besideWrong(hint, e, hidden); beside != "" {
		bad("%s", beside)
	}
	if has(toldIsNotKnown) { // the files of the enumeration have nothing that cannot be read
		bad("it is told not to be known whether it is enough")
	}
	switch e.standing {
	case modelSafe:
		for _, words := range []string{inOneGo, hasAnOwner, twoAsk, toldNotEnough, toldNotKnown} {
			if has(words) {
				bad("a safe name is told with %q", words)
			}
		}
	case modelContested:
		if !has(twoAsk) {
			bad("that two would take one name is not told")
		} else if !slices.ContainsFunc(e.deciding, func(c modelConflict) bool { return names(hint, c) }) {
			bad("what else would take the name is not told")
		}
	case modelFixed:
		lists := ownersTold.FindAllStringSubmatch(hint, -1)
		if len(lists) == 0 {
			bad("that something keeps the name is not told")
			break
		}
		var keeps []string
		for _, c := range e.deciding {
			for _, o := range c.owners {
				keeps = append(keeps, thingOfOrigin(o))
			}
		}
		for _, list := range lists {
			for _, thing := range thingsSaid(list[1]) {
				if !slices.Contains(keeps, thing) {
					bad("something that does not keep the name is told as its owner")
				}
			}
			if !hidden && len(thingsSaid(list[1])) == 0 {
				bad("no owner is named")
			}
		}
		if !slices.ContainsFunc(e.deciding, func(c modelConflict) bool { return entryNamed(hint, c.entry, hidden) }) {
			bad("the entry that has the name is not told")
		}
	case modelTogether:
		if !has(inOneGo) {
			bad("that the names have to be changed together is not told")
		}
		before, _, _ := strings.Cut(hint, inOneGo)
		switch e.end {
		case modelEndsEnough, modelEndsInRing:
			if has(toldNotEnough) || has(toldNotKnown) {
				bad("to change them together is enough, and the hint denies it")
			}
		case modelEndsBlocked:
			switch {
			case !has(toldNotEnough):
				bad("that it is not enough to change them together is not told")
			case !slices.ContainsFunc(e.deciding, func(c modelConflict) bool { return names(hint, c) }):
				bad("the entry, the binding and the owner that block it are not all named")
			case !inTurn(before, toldIsNotEnough, toldToChangeOne) || !slices.ContainsFunc(e.deciding, func(c modelConflict) bool { return names(before, c) }):
				badWords("what blocks it is not told before the first %q", inOneGo)
			}
		case modelEndsContested:
			switch {
			case !has(toldNotEnough):
				bad("that it is not enough to change them together, since two would take one name, is not told")
			case !has(twoAsk):
				bad("what is to be decided about the name that two would take is not told")
			case !inTurn(before, toldIsNotEnough, twoAsk):
				badWords("the name that two would take is not told before the first %q", inOneGo)
			case !names(before, modelConflict{entry: e.entry, taker: e.taker, owners: []origin{e.owner}}):
				bad("the entry and the two that take one name are not named first")
			}
		}
	}
	slices.Sort(wrong)
	return slices.Compact(wrong)
}

// valuesTold are the names written in a file of these tests that a hint repeats, and, where
// the ids are withheld, the ids.
func valuesTold(tree any, hint string, hidden bool) (out []string) {
	root := mapOf(tree)
	for id, s := range mapOf(root["secrets"]) {
		for _, key := range []string{"name", "path"} {
			if value := textOf(mapOf(s)[key]); value != "" && slices.Contains(regexp.MustCompile(`[A-Z0-9_]+`).FindAllString(hint, -1), value) {
				out = append(out, value)
			}
		}
		if hidden && strings.Contains(hint, fmt.Sprintf("%q", id)) {
			out = append(out, id)
		}
	}
	for id := range mapOf(root["entries"]) {
		if hidden && strings.Contains(hint, fmt.Sprintf("%q", id)) {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func shortened(text string) string {
	if len(text) > 700 {
		return text[:350] + " [...] " + text[len(text)-350:]
	}
	return text
}

// The reader of the hints is held against hints written by hand.
func TestDecisionIsReadFromAHint(t *testing.T) {
	blocked := decideAll(t, read(t, decisionExample).Tree)["start"]
	enough, fixed, safe := modelled{standing: modelTogether, end: modelEndsEnough}, decideAll(t, read(t, decisionExample).Tree)["b4"], modelled{}
	asked := decideAll(t, read(t, "entries: {api: {uses: [a, b, c]}}\nsecrets: {a: {path: B}, b: {path: X}, c: {path: X}}").Tree)["a"]
	contested := decideAll(t, read(t, "entries: {api: {uses: [a, b, c, d]}}\nsecrets: {a: {path: X}, b: {name: X, path: Y}, c: {name: X, path: Z}, d: {name: Z, path: Y}}").Tree)["a"]
	const two = `that is not enough, since the entry "api" would then get one name from the secret "b" and from the secret "d", so ` + twoAsk + ": "
	const beside = `, and if the secret "c" gets another name as well, the entry "api" gets one name from the secret "b" and from the secret "c", so ` + twoAsk
	const example = `the entry "e1" gets a name now: the names of the secret "b1" and the secret "start" have to be changed together, by hand`
	const first = `to change them together is not enough: the entry "e4" would get one setting name from the secret "b4", and it already gets that name from the secret "fixed": decide which of these bindings changes; `
	for _, c := range []struct {
		name, hint string
		e          modelled
		hidden     bool
		want       string // how the only fault begins, or "" where there is none
	}{
		{"all is told", first + example, blocked, false, ""},
		{"all is told of what is hidden", `it is not enough: an entry gets from a secret what a secret has: decide which of these bindings changes; the names have to be changed together`, blocked, true, ""},
		{"it stands at the end", example + "; " + first, blocked, false, onlyWords},
		{"the owner is not named", strings.Replace(first, `the secret "fixed"`, "a secret", 1) + example, blocked, false, "the entry, the binding"},
		{"it is not told", example, blocked, false, "that it is not enough"},
		{"it is enough", example, enough, false, ""},
		{"it is enough and denied", first + example, enough, false, "to change them together is enough"},
		{"it is enough and not known", "this may be not known to be enough; " + example, enough, false, "to change them together is enough"},
		{"two would take the end", two + example, contested, false, ""},
		{"two would take the end, told late", example + "; " + two, contested, false, onlyWords},
		{"two would take the end, not told", example, contested, false, "that it is not enough"},
		{"two would take the end, and another is named", strings.Replace(two, `"d"`, `"a"`, 1) + example, contested, false, "the entry and the two"},
		{"two would take the end, and it is not known", "this is not known to be enough; " + two + example, contested, false, "it is told not to be known"},
		{"one is beside", example + beside + `; "name" is the setting`, asked, false, ""},
		{"one is beside, and another finding asks for it", example + strings.Replace(beside, "as well", "as well, which another finding asks for", 1), asked, false, ""},
		{"one is beside, and hidden", "the names of a secret and a secret have to be changed together, by hand, and if a secret gets another name as well, an entry gets one name from a secret and from a secret, so " + twoAsk, asked, true, ""},
		{"one is beside, and shown where it is to be hidden", example + beside, asked, true, "the proposal beside the group is told with an id"},
		{"one is beside, and not told", example, asked, false, "the proposal beside the group is not told"},
		{"one is beside, told first", "now" + beside + ": " + example, asked, false, "the proposal beside the group is not told after"},
		{"one is beside, and another is named", example + strings.Replace(beside, `from the secret "c"`, `from the secret "a"`, 1), asked, false, "the entry and both proposals"},
		{"one is beside, told as what happens", example + strings.Replace(beside, " as well", "", 1), asked, false, "the proposal beside the group is not told"},
		{"one is beside, and another change is told", example + strings.Replace(beside, `if the secret "c"`, `if the secret "a"`, 1), asked, false, "what the other change does"},
		{"none is beside, and one is told", example + beside, enough, false, "a proposal beside the group is told, and there is none"},
		{"an owner", `the entry "e4" would get one setting name, and it already gets that name from the secret "fixed", and an entry can have a name from one source only`, fixed, false, ""},
		{"an owner beside one that is none", `the entry "e4" would get one setting name, and it already gets that name from the secret "b1" or the secret "fixed", and so on`, fixed, false, "something that does not keep"},
		{"an owner that is hidden", `an entry would get one setting name, and it already gets that name from a secret, and so on`, fixed, true, ""},
		{"no owner", `the entry "e4" would get one setting name, and it already gets that name from a secret, and so on`, fixed, false, "no owner is named"},
		{"a safe one", `rename "path" to "name"`, safe, false, ""},
		{"a safe one that is held", example, safe, false, "a safe name"},
	} {
		got := toldWrong(c.hint, c.e, c.hidden)
		if len(got) > 1 || (len(got) == 1) != (c.want != "") || len(got) == 1 && !strings.HasPrefix(got[0], c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	tree := read(t, decisionExample).Tree
	if got := valuesTold(tree, `the entry "e4" and NEXT4`, true); !slices.Equal(got, []string{"NEXT4", "e4"}) {
		t.Errorf("told are %q", got)
	}
	if got := valuesTold(tree, `the entry "e4" and UNHELD`, false); len(got) > 0 {
		t.Errorf("told are %q", got)
	}
}
