package fate

import (
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/edit"
)

// Whatever withholds the offer of a finding, what the finding knows of a name that comes
// twice stays in it.
func TestNameTwiceIsStillTold(t *testing.T) {
	const head = "name: s\nentries: {api: {uses: [a, a-urlMORE]}, web: {USES}}\nresources: {a: {type: cache}, b: {type: cache}OTHER}\n"
	file := func(more, uses, other, rest string) string {
		return strings.NewReplacer("MORE", more, "USES", uses, "OTHER", other).Replace(head) + rest + twoPlaced
	}
	twice := []string{nameTwice, `the entry "api"`, `the resource "a"`, `the secret "a-url"`}
	web := decision{typeNameOf("b"), 1, []string{`"url" as "REDIS_URL"`}, []string{nameTwice, hasAnOwner, unreadHint}}
	for _, c := range []struct {
		name, text string
		decisions  []decision
	}{
		{"the offer is shown", file("", "uses: [b]", "", "secrets: {a-url: {from: env}}\n"),
			[]decision{{typeNameOf("a"), 1, append([]string{"state under"}, twice...), nil}, web}},
		{"a secret has the old name", file(", key", "uses: [b]", "", "secrets: {a-url: {from: env}, key: {from: env, name: REDIS_URL}}\n"),
			[]decision{{typeNameOf("a"), 0, append([]string{hasAnOwner, `the secret "key"`}, twice...), []string{"state under"}}, web}},
		{"a secret would get the old name", file(", key", "uses: [b]", "", "secrets: {a-url: {from: env}, key: {from: env, path: REDIS_URL}}\n"),
			[]decision{{typeNameOf("a"), 0, append([]string{twoAsk, `the secret "key"`}, twice...), []string{"state under"}}, web}},
		{"the entry gets a thing that is not read", file(", f", "uses: [b]", ", f: {type: search, settings: {url: }}", "secrets: {a-url: {from: env}}\n"),
			[]decision{{typeNameOf("a"), 0, append([]string{`the resource "f" ` + unreadHint}, twice...), []string{"state under"}}, web}},
		{"no entry gets the thing that is not read", file("", "uses: [b]", ", f: {type: search, settings: {url: }}", "secrets: {a-url: {from: env}}\n"),
			[]decision{{typeNameOf("a"), 1, append([]string{"state under"}, twice...), []string{unreadHint}}, web}},
		{"nothing says which entry a wagon belongs to", file("", "", "", "secrets: {a-url: {from: env}}\nseams: {W: {impl: x, uses: [b]}}\n"),
			[]decision{{typeNameOf("a"), 0, twice, []string{"state under"}}}},
	} {
		ruledSo(t, c.name, c.text, c.decisions...)
		for number := range 2 {
			way, _ := checked(t, c.text).toTheEnd(t, number)
			if wrong, end := untold(way); len(wrong) > 0 || end.earlier > 0 {
				t.Errorf("%s: answer %d: %q, %+v", c.name, number, wrong, end)
			}
		}
	}
}

// An offer that would take the only finding of a doubled name away, and leave the name as
// it is, is not shown until the author has settled the name.
func TestOfferDoesNotTakeTheLastWordAway(t *testing.T) {
	const text = "name: s\nentries: {api: {uses: [key], triggers: [{queue: {from: jobs}}]}}\nresources: {jobs: {type: queue}}\nsecrets: {key: {from: env, name: QUEUE_URL}}\nseams: {W: {impl: x, uses: [jobs]}}\n" + apiPlaced
	const notice, use = "queue-not-used default-changed /entries/api/triggers/0/queue", "wagon-uses dropped /seams/W/uses"
	both := []string{nameTwice, `the resource "jobs"`, `the secret "key"`}
	s := ruledSo(t, "the name comes twice", text,
		decision{notice, 0, both, nil},
		decision{use, 0, nil, []string{`add "jobs"`}},
		decision{"wagon-impl dropped /seams/W/impl", 1, nil, nil})
	followedSafely(t, "the name comes twice", text)
	for number := range 2 {
		way, _ := checked(t, text).toTheEnd(t, number)
		last := way[len(way)-1]
		if len(twiceIn(last.f)) != 1 {
			t.Errorf("answer %d: twice are %v", number, twiceIn(last.f))
		}
		wants(t, told(t, last, notice), "at the end", 0, both, nil)
	}
	// Once the author gives the secret another name, all of it can be followed.
	apart := s.next(t, []edit.Edit{{Action: edit.Set, Pointer: "/secrets/key/name", Value: "OTHER"}})
	wants(t, told(t, apart, use), "with another name", 1, []string{`add "jobs"`}, []string{nameTwice})
	last, _ := apart.oneByOne(t, 0, false)
	if left, twice := labels(last.found), twiceIn(last.f); len(left) > 0 || len(twice) > 0 {
		t.Errorf("with another name: left are %q, twice %v", left, twice)
	}
}
