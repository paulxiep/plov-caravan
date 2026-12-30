package fate

import (
	"strings"
	"testing"
)

// Many triggers of one entry ask which queue they are for. What a queue can mean for the entry
// is one question, so the work grows as the file does.
func TestWorkOfQuestionsOfOneEntry(t *testing.T) {
	text := func(n int) string {
		return "name: s\ntargets: {dev: {runtime: docker-compose, entries: {api: container}}}\n" +
			repeatedly("resources:\n  jobs: {type: queue}\n", "  r#: {type: kv}\n", n) +
			repeatedly("entries:\n  api:\n    uses: "+items("r#", n)+"\n    triggers:\n", "      - queue: {from: r#}\n", n)
	}
	before := 0
	for _, n := range []int{250, 500, 1000, 2000} {
		c := costOf(t, text(n))
		t.Logf("%d questions: %d steps, %d findings", n, c.steps, len(c.found))
		if tooLarge(c.found) {
			t.Errorf("%d questions are too large", n)
		}
		if before > 0 && c.steps > before*5/2 {
			t.Errorf("%d questions take %d steps, and half of them %d", n, c.steps, before)
		}
		before = c.steps
	}
}

// One file has one count of steps and one answer, however often it is checked, also where the
// budget is nearly used up.
func TestWorkIsTheSameEachTime(t *testing.T) {
	for _, pad := range []int{1, 60_000} {
		text := "name: s\nentries: {api: {path: " + strings.Repeat("a", pad) + "}}\ntargets: {prod: {runtime: fargate, region: eu-west-1, backend: {bucket: b, lock_table: l}, entries: {api: container}}}\n" +
			repeatedly("resources:\n  db: {type: db.sql, database: app, settings: {host: SAME, url: SAME}}\n", "  r#: {type: db.sql, database: d, settings: {host: H, url: U}}\n", 128)
		first := costOf(t, text)
		t.Logf("a path of %d letters: %d steps, too large %t", pad, first.steps, tooLarge(first.found))
		for range 17 {
			if again := costOf(t, text); again.steps != first.steps || again.found.Text() != first.found.Text() {
				t.Fatalf("a path of %d letters: %d steps, and then %d; the answers are one: %t", pad, first.steps, again.steps, again.found.Text() == first.found.Text())
			}
		}
	}
}
