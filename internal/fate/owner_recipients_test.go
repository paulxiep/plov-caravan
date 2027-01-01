package fate

import (
	"strings"
	"testing"
)

const twoSecrets = "name: s\nentries: {api: {uses: [first, second]}}\n"

// Changes that do not meet at one entry stay offered, and can be followed in both orders.
func TestIndependentNamesStayOffered(t *testing.T) {
	const apart = "name: s\nentries: {api: {uses: [first]}, web: {uses: [second]}}\n"
	for name, text := range map[string]string{
		"two names of one entry":              twoSecrets + "secrets: {first: {from: env, path: LEFT}, second: {from: env, path: RIGHT}}\n" + apiPlaced,
		"one name of two entries":             apart + "secrets: {first: {from: env, path: LEFT}, second: {from: env, path: LEFT}}\n" + apiPlaced,
		"one name of two entries of a target": apart + "secrets: {first: {from: env, path: LEFT}, second: {from: env, path: LEFT}}\n" + twoPlaced,
		"names changed over between entries":  apart + "secrets: {first: {from: env, path: SECOND}, second: {from: env, path: FIRST}}\n" + twoPlaced,
	} {
		all := []decision{offered("first"), offered("second")}
		ruledSo(t, name, text, all...)
		saysAlike(t, name, text, all...)
		followedSafely(t, name, text)
		if !strings.Contains(text, "RIGHT") && strings.Contains(text, apiPlaced) {
			continue // the map leaves one entry out, which is told and stays so
		}
		endsClean(t, name, text)
	}
}

// Two that would get one free name are both asked about, whatever gives them.
func TestFreeNameThatTwoWouldGet(t *testing.T) {
	const text = twoSecrets + "secrets: {first: {from: env, path: LEFT}, second: {from: env, path: LEFT}}\n" + apiPlaced
	all := []decision{contested("first", `the secret "first"`, `the secret "second"`), contested("second", `the secret "first"`, `the secret "second"`)}
	ruledSo(t, "two secrets", text, all...)
	saysAlike(t, "two secrets", text, all...)
	followedSafely(t, "two secrets", text)

	const cache = "name: s\nentries: {api: {uses: [c, key]}, web: {uses: [d]}}\nresources: {c: {type: cache}, d: {type: cache}}\nsecrets: {key: {from: env, path: REDIS_URL}}\n" + twoPlaced
	both := []string{twoAsk, `the resource "c"`, `the secret "key"`}
	ruledSo(t, "a secret and the old name of a cache", cache,
		decision{pathOf("key"), 0, both, []string{`rename "path"`, inOneGo, hasAnOwner}},
		decision{typeNameOf("c"), 0, both, []string{"state under", inOneGo, hasAnOwner}},
		decision{typeNameOf("d"), 1, []string{`"url" as "REDIS_URL"`}, []string{twoAsk}})
	followedSafely(t, "a secret and the old name of a cache", cache)
}

// A name that something keeps is not offered, and the finding says what keeps it.
func TestNameThatHasAnOwner(t *testing.T) {
	for _, c := range []struct {
		name, text string
		decisions  []decision
	}{
		{"a secret that states it", twoSecrets + "secrets: {first: {from: env, path: LEFT}, second: {from: env, name: LEFT}}\n" + apiPlaced,
			[]decision{ownedBy("first", `the secret "second"`)}},
		{"a secret that has it by its id", twoSecrets + "secrets: {first: {from: env, path: SECOND}, second: {from: env}}\n" + apiPlaced,
			[]decision{ownedBy("first", `the secret "second"`)}},
		{"a cache that has it by its type", "name: s\nentries: {api: {uses: [c, key]}}\nresources: {c: {type: cache}}\nsecrets: {key: {from: env, path: REDIS_URL}}\n" + apiPlaced,
			[]decision{ownedBy("key", `the resource "c"`)}},
		{"the queue of a trigger, which no use names", "name: s\nentries: {api: {uses: [key], triggers: [{queue: {from: jobs}}]}}\nresources: {jobs: {type: queue}}\nsecrets: {key: {from: env, path: QUEUE_URL}}\n" + apiPlaced,
			[]decision{ownedBy("key", `the resource "jobs"`)}},
		{"for one of two entries", "name: s\nentries: {api: {uses: [first]}, web: {uses: [first, second]}}\nsecrets: {first: {from: env, path: LEFT}, second: {from: env, name: LEFT}}\n" + twoPlaced,
			[]decision{ownedBy("first", `the entry "web"`), ownedBy("first", `the secret "second"`)}},
		{"for an entry that every target leaves out", "name: s\nentries: {api: {uses: [first, second]}, web: {}}\nsecrets: {first: {from: env, path: LEFT}, second: {from: env, name: LEFT}}\ntargets: {dev: {runtime: docker-compose, entries: {web: container}}}\n",
			[]decision{ownedBy("first", `the secret "second"`)}},
	} {
		ruledSo(t, c.name, c.text, c.decisions...)
		for _, d := range c.decisions {
			d.says = []string{hasAnOwner}
			saysAlike(t, c.name, c.text, d)
		}
		followedSafely(t, c.name, c.text)
	}
}

// One rename waits for the next, and that one for a name that is never free.
func TestRenamesBeforeAnOwner(t *testing.T) {
	const text = "name: s\nentries: {api: {uses: [first, second, last]}}\nsecrets: {first: {from: env, path: SECOND}, second: {from: env, path: TAKEN}, last: {from: env, name: TAKEN}}\n" + apiPlaced
	all := []decision{changedWith("first"), ownedBy("second", `the secret "last"`)}
	ruledSo(t, "the last is taken", text, all...)
	saysAlike(t, "the last is taken", text, all...)
	followedSafely(t, "the last is taken", text)
	// Where the end of the row is free it is offered, and what comes before it is not yet.
	free := strings.ReplaceAll(text, "name: TAKEN", "name: OTHER")
	all = []decision{changedWith("first"), offered("second")}
	ruledSo(t, "the last is free", free, all...)
	saysAlike(t, "the last is free", free, all...)
	followedSafely(t, "the last is free", free)
}

// The old name of a type is not recommended, in an offer or in words, to an entry that has
// it from something else.
func TestOldNameOfATypeThatASecretHas(t *testing.T) {
	const text = "name: s\nentries: {api: {uses: [c, d, key]}}\nresources: {c: {type: cache}, d: {type: cache}}\nsecrets: {key: {from: env, name: REDIS_URL}}\n" + apiPlaced
	const stateIt = `state the name in its "settings"`
	owned := func(id string) decision {
		return decision{typeNameOf(id), 0, []string{hasAnOwner, `the secret "key"`}, []string{stateIt, "state under"}}
	}
	ruledSo(t, "both caches and the secret", text, owned("c"), owned("d"))
	followedSafely(t, "both caches and the secret", text)
	ruledSo(t, "one cache each", strings.NewReplacer("[c, d, key]}}", "[c, key]}, web: {uses: [d]}}", "api: container", "api: container, web: container").Replace(text),
		owned("c"), decision{typeNameOf("d"), 1, []string{`"url" as "REDIS_URL"`}, []string{hasAnOwner}})
	// With the name free for that entry, the author is still told to state it.
	for name, free := range map[string]string{
		"the secret has another name":         strings.Replace(text, "name: REDIS_URL", "name: OTHER", 1),
		"the secret belongs to another entry": strings.Replace(text, "[c, d, key]}}", "[c, d]}, web: {uses: [key]}}", 1),
	} {
		asks := func(id string) decision {
			return decision{typeNameOf(id), 0, []string{stateIt}, []string{hasAnOwner, "the secret"}}
		}
		ruledSo(t, name, free, asks("c"), asks("d"))
	}
}

// What takes the name of a thing that would leave it waits for the author to change both.
func TestSwapIsLeftToTheAuthor(t *testing.T) {
	const text = twoSecrets + "secrets: {first: {from: env, path: SECOND}, second: {from: env, path: FIRST}}\n" + apiPlaced
	all := []decision{changedWith("first"), changedWith("second")}
	s := ruledSo(t, "a swap", text, all...)
	saysAlike(t, "a swap", text, all...)
	last := followedSafely(t, "a swap", text)
	if differ(last.tree, s.tree) != "" {
		t.Errorf("something was followed: %s", textOfTree(t, last.tree))
	}
	// Both together, as the author is told.
	after := checked(t, strings.NewReplacer("path: SECOND", "name: SECOND", "path: FIRST", "name: FIRST").Replace(text))
	if len(after.found) > 0 || len(twiceIn(after.f)) > 0 || len(loading(t, after.tree)) > 0 {
		t.Errorf("after both: %q, %v, %q", labels(after.found), twiceIn(after.f), loading(t, after.tree))
	}
	ruledSo(t, "a ring of three", "name: s\nentries: {api: {uses: [a, b, c]}}\nsecrets: {a: {from: env, path: B}, b: {from: env, path: C}, c: {from: env, path: A}}\n"+apiPlaced,
		changedWith("a"), changedWith("b"), changedWith("c"))
}
