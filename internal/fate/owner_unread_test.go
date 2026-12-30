package fate

import (
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
)

// writesPath is the offer that gives a secret under "name" what "path" says.
const writesPath = `write under "name" what "path" says`

// A thing whose names cannot be read holds the names of the entries that get it, and of no
// other one.
func TestUnreadThingHoldsItsOwnEntries(t *testing.T) {
	const rest = "secrets: {first: {from: env, path: LEFT}}\nresources: {other: {type: cache, settings: {url: []}}}\n"
	for name, c := range map[string]struct {
		entries, targets string
		decision         decision
	}{
		"another entry gets it":              {"{api: {uses: [first]}, web: {uses: [other]}}", twoPlaced, offered("first")},
		"nothing gets it":                    {"{api: {uses: [first]}, web: {}}", twoPlaced, offered("first")},
		"the entry gets it":                  {"{api: {uses: [first, other]}, web: {}}", twoPlaced, decision{pathOf("first"), 0, []string{`the resource "other" ` + unreadHint}, []string{`rename "path"`}}},
		"one of the entries gets it":         {"{api: {uses: [first]}, web: {uses: [first, other]}}", twoPlaced, decision{pathOf("first"), 0, []string{`the resource "other" ` + unreadHint}, []string{`rename "path"`}}},
		"the entry that is left out gets it": {"{api: {uses: [first]}, web: {uses: [other]}}", apiPlaced, offered("first")},
	} {
		text := "name: s\nentries: " + c.entries + "\n" + rest + c.targets
		s := ruledSo(t, name, text, c.decision)
		saysAlike(t, name, text, decision{c.decision.finding, 0, []string{map[bool]string{true: `rename "path"`, false: unreadHint}[c.decision.offers > 0]}, nil})
		if c.targets == apiPlaced { // to list web would give it what cannot be read
			wants(t, told(t, s, "entry-left-out default-changed /targets/dev/entries"), name, 0, []string{`the resource "other" ` + unreadHint}, []string{"list it"})
		}
		followedSafely(t, name, text)
	}
}

// What corrects a thing that is not read takes its name like any other offer.
func TestCorrectionTakesNoNameThatIsOwned(t *testing.T) {
	const text = "name: s\nentries: {api: {uses: [key, mine]}}\nsecrets: {key: {from: env, name: '', path: MINE}, mine: {from: env, path: FREE}}\n" + apiPlaced
	all := []decision{
		{pathOf("key"), 0, []string{inOneGo}, []string{writesPath, "to keep", twoAsk}},
		{pathOf("mine"), 0, []string{`the secret "key" ` + unreadHint}, []string{`rename "path"`}},
	}
	s := ruledSo(t, "one that would leave the name", text, all...)
	saysAlike(t, "one that would leave the name", text, all...)
	for i, f := range s.found {
		for k := range s.told[i].offers {
			if twice := twiceIn(s.next(t, s.edits(t, i, k)).f); len(twice) > 0 {
				t.Errorf("%s, offer %d: twice are %v", label(f), k, twice)
			}
		}
	}
	followedSafely(t, "one that would leave the name", text)

	kept := strings.Replace(text, "mine: {from: env, path: FREE}", "mine: {from: env, name: MINE}", 1)
	ruledSo(t, "one that keeps the name", kept, decision{pathOf("key"), 0, []string{hasAnOwner, `the secret "mine"`}, []string{writesPath, "to keep", inOneGo}})
	followedSafely(t, "one that keeps the name", kept)
}

// A choice between two keys does not offer to keep one that its place refuses.
func TestEmptyNameIsNotKept(t *testing.T) {
	const text = "name: s\nentries: {api: {uses: [key, two]}}\nsecrets: {key: {from: env, name: '', path: MINE}, two: {from: env, name: '', path: OTHER}}\n" + apiPlaced
	write := func(id string) decision {
		return decision{pathOf(id), 1, []string{writesPath}, []string{"to keep", unreadHint, inOneGo, hasAnOwner, twoAsk}}
	}
	ruledSo(t, "two names that are free", text, write("key"), write("two"))
	saysAlike(t, "two names that are free", text, write("key"), write("two"))
	followedSafely(t, "two names that are free", text)
	endsClean(t, "two names that are free", text)
	last, _ := checked(t, text).oneByOne(t, 1, true)
	for id, want := range map[string]string{"key": "MINE", "two": "OTHER"} {
		if got := textOf(mapOf(last.f.section("secrets")[id])["name"]); got != want {
			t.Errorf("%s is read under %q in the end, want %q", id, got, want)
		}
	}

	// The two would get one name.
	same := strings.Replace(text, "OTHER", "MINE", 1)
	ask := func(id string) decision {
		return decision{pathOf(id), 0, []string{twoAsk, `the secret "key"`, `the secret "two"`}, []string{"to keep", writesPath}}
	}
	ruledSo(t, "one name for two", same, ask("key"), ask("two"))
	saysAlike(t, "one name for two", same, ask("key"), ask("two"))

	// One alone, and one whose name can be kept.
	one := strings.Replace(text, "name: '', path: OTHER", "name: FINE, path: OTHER", 1)
	ruledSo(t, "a name that can be kept", strings.Replace(one, "name: '', path: MINE", "name: MINE", 1), decision{pathOf("two"), 2, []string{`to keep "name"`, writesPath}, []string{unreadHint}})
	ruledSo(t, "one empty name", strings.Replace(one, "name: FINE, path: OTHER", "name: FINE", 1), write("key"))
}

// The sentence names what cannot be read: a word of a target, or the type of a resource.
func TestUnreadThingIsBlamedForItsOwnWords(t *testing.T) {
	const head = "name: s\nentries: {api: {uses: [key, f]}}\nsecrets: {key: {from: env, path: MINE}}\n"
	for _, c := range []struct {
		name, rest            string
		says, stated, neither []string // without a version, with one, and what neither says
	}{
		{"a word of a target", "resources: {f: {type: bucket}}\ntargets: {dev: {runtime: docker-compose, entries: {api: container}, composition: {f: local}}}\n",
			[]string{`the target "dev"`}, []string{"a target"}, []string{`the resource "f" does not say`, "a resource does not say"}},
		{"a number of a target", "resources: {f: {type: bucket}}\ntargets: {dev: {runtime: docker-compose, entries: {api: container}, composition: {f: 5}}}\n",
			[]string{`the target "dev"`}, []string{"a target"}, []string{`the resource "f" does not say`, "a resource does not say"}},
		{"a mode of a target", "resources: {f: {type: bucket}}\ntargets: {fine: {runtime: docker-compose, entries: {api: container}}, wrong: {runtime: docker-compose, entries: {api: container}, composition: {f: {mode: [x]}}}}\n",
			[]string{`the target "wrong"`}, []string{"a target"}, []string{`the target "fine"`, `the resource "f" does not say`, "a resource does not say"}},
		{"a type that is none", "resources: {f: {type: blob}}\n" + apiPlaced,
			[]string{`"type"`, `the resource "f"`}, []string{`"type"`}, []string{unreadHint}},
		{"no type", "resources: {f: {settings: {url: FINE}}}\n" + apiPlaced,
			[]string{`"type"`, `the resource "f"`}, []string{`"type"`}, []string{unreadHint}},
		{"its own settings", "resources: {f: {type: cache, settings: {url: }}}\n" + apiPlaced,
			[]string{`the resource "f" ` + unreadHint}, []string{"a resource " + unreadHint}, []string{"the target", "a target", `"type"`}},
	} {
		never := append([]string{`rename "path"`, "blob"}, c.neither...)
		ruledAnyway(t, c.name, head+c.rest, decision{pathOf("key"), 0, c.says, never})
		r := read(t, head+c.rest)
		seen := false
		for _, d := range Unversioned("caravan.yaml", r.Tree, r.Places) {
			if d.Code == diag.FateRenamed.String() && d.Pointer == "/secrets/key/path" {
				seen = true
				wants(t, saying(d.Hint), c.name+", in the public answer", 0, c.says, never)
			}
		}
		if !seen {
			t.Errorf("%s: the public answer has no such finding", c.name)
		}
		wants(t, saying(hintOf(t, head+c.rest, "/secrets/key/path")), c.name+", with a version", 0, c.stated, never)
		// Of an entry that does not get the thing nothing is held.
		apart := strings.Replace(head, "[key, f]}}", "[key]}, web: {uses: [f]}}", 1) + c.rest
		ruledAnyway(t, c.name+", for another entry", apart, offered("key"))
	}
}
