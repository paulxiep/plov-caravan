package fate

import (
	"slices"
	"strings"
	"testing"
)

// These tests bring every two rows into one file, by the account in rowPairs, and follow
// the advice there as TestReplay does.

// inOne puts two parts into one file of the old format. Where both state something, the
// first one holds.
func inOne(t testing.TB, a, b string) string {
	t.Helper()
	return completed(t, textOfTree(t, merged(read(t, a).Tree, read(t, b).Tree)))
}

// bothFire says whether the old parser takes a file in which two rows fire, and returns
// the file as it is checked.
func bothFire(t testing.TB, text, a, b string) (step, bool) {
	t.Helper()
	s, seen := checked(t, text), map[string]bool{}
	for _, f := range s.found {
		seen[f.row.id] = true
	}
	return s, seen[a] && seen[b] && formerPlan(text) != nil
}

// waysOf returns the mark of two rows, or a question mark, with the files that show it: the
// parts under ids of their own, and under the same ids with one or the other holding.
func waysOf(t testing.TB, a, b string) (mark string, files []string) {
	t.Helper()
	mark = "?"
	if text := inOne(t, partOf(a, "1"), partOf(b, "2")); fireIn(t, text, a, b) {
		mark, files = "+", append(files, text)
	}
	for _, text := range []string{inOne(t, partOf(a, "1"), partOf(b, "1")), inOne(t, partOf(b, "1"), partOf(a, "1"))} {
		if fireIn(t, text, a, b) && !slices.Contains(files, text) {
			mark, files = "=", append(files, text)
		}
	}
	return mark, files
}

func fireIn(t testing.TB, text, a, b string) bool {
	t.Helper()
	_, both := bothFire(t, text, a, b)
	return both
}

// choicesOf returns numbers of choices, see choose, which together take every offer of each
// finding beside every offer of each other one: the first of all, the last of all, and as
// many mixed ones as that needs.
func choicesOf(t testing.TB, s step) []int {
	t.Helper()
	type two struct{ finding, offer, other, beside int }
	open := map[two]bool{}
	for i := range s.told {
		for j := i + 1; j < len(s.told); j++ {
			if len(s.told[i].offers) < 2 || len(s.told[j].offers) < 2 {
				continue
			}
			for x := range s.told[i].offers {
				for y := range s.told[j].offers {
					open[two{i, x, j, y}] = true
				}
			}
		}
	}
	take := func(number int) (some bool) {
		chosen := s.choose(number)
		for one := range open {
			if chosen[one.finding] == one.offer && chosen[one.other] == one.beside {
				delete(open, one)
				some = true
			}
		}
		return some
	}
	take(0)
	take(1)
	numbers := []int{0, 1}
	for number := -1; len(open) > 0; number-- {
		if number < -200 {
			t.Errorf("no choice takes %v in\n%s", open, textOfTree(t, s.tree))
			break
		}
		if take(number) {
			numbers = append(numbers, number)
		}
	}
	return numbers
}

// TestPairsOfRows holds the account to the rows and to what the files show, and follows the
// advice for each of these files with every choice.
func TestPairsOfRows(t *testing.T) {
	t.Parallel() // after the tests that measure
	rows := Rows()
	if len(rowPairs) != len(rows) || len(parts) != len(rows) {
		t.Fatalf("%d rows, %d in the account, %d parts", len(rows), len(rowPairs), len(parts))
	}
	type pair struct{ a, b, mark string }
	var two []pair
	for i, a := range rowPairs {
		if a.row != rows[i].ID || len(a.marks) != len(rows)-i-1 {
			t.Fatalf("row %d is %s with %d after it, and the account has %s with %d", i, rows[i].ID, len(rows)-i-1, a.row, len(a.marks))
		}
		for k, mark := range strings.Split(a.marks, "") {
			two = append(two, pair{a.row, rows[i+1+k].ID, mark})
		}
	}
	pairs, files, replays := map[string]int{}, 0, 0
	for _, one := range someOf(two) {
		mark, shown := waysOf(t, one.a, one.b)
		if mark != one.mark || one.mark != "+" && one.mark != "=" {
			t.Errorf("%s and %s: the account has %s, and the files show %s", one.a, one.b, one.mark, mark)
		}
		pairs[mark]++
		for _, text := range shown {
			files++
			for _, number := range choicesOf(t, checked(t, text)) {
				replays++
				if wrong, _, _ := replayed(t, text, number); len(wrong) > 0 {
					t.Errorf("%s and %s, choice %d: %s\n%s", one.a, one.b, number, strings.Join(wrong, "\n"), text)
				}
			}
		}
	}
	t.Logf("%d rows, pairs by mark %v, %d files, %d replays", len(rows), pairs, files, replays)
}

// TestPairsNotShown is the control: a file in which one of two rows does not fire, or
// which the old parser refuses, shows no pair.
func TestPairsNotShown(t *testing.T) {
	const both = "name: s\nentries: {api: {uses: [db]}, web: {}}\nresources: {db: {type: db.sql}}\ntargets: {dev: {runtime: docker-compose, entries: {web: container}}}\n"
	const a, b = "database-name-default", "entry-left-out"
	s, fire := bothFire(t, both, a, b)
	if !fire {
		t.Fatalf("the old parser takes it: %v, found %q", formerPlan(both) != nil, labels(s.found))
	}
	for _, number := range choicesOf(t, s) {
		wrong, loads, _ := replayed(t, both, number)
		if len(wrong) > 0 || !loads {
			t.Errorf("choice %d: loads %v, %q", number, loads, wrong)
		}
	}
	for name, change := range map[string][2]string{
		"every entry is listed":      {"{web: container}", "{web: container, api: container}"},
		"the database is named":      {"type: db.sql", "type: db.sql, database: d"},
		"a target has no such entry": {"{web: container}", "{web: container, gone: container}"},
	} {
		text := strings.Replace(both, change[0], change[1], 1)
		if text == both || fireIn(t, text, a, b) {
			t.Errorf("%s: the pair is taken as shown", name)
		}
	}
}

// choosing are parts with a finding that offers a choice, by their row. Several of them
// under the same ids give one entry, one secret or one target several choices at once.
var choosing = []struct{ row, part string }{
	{"http-repeated-otherwise", "{entries: {api$: {triggers: [{http: {port: 80}}, {http: {port: 81}}]}}}"},
	{"queue-repeated-otherwise", "{entries: {api$: {uses: [jobs$], triggers: [{queue: {from: jobs$}}, {queue: {from: jobs$, batch: 5}}]}}, resources: {jobs$: {type: queue}}}"},
	{"queue-from", "{entries: {api$: {triggers: [{queue: {from: db$}}]}}, resources: {db$: {type: kv}, more$: {type: queue}}}"},
	{"wagon-path", "{entries: {api$: {path: a$}, web$: {path: w$}}, seams: {Render$: {path: a$, provider: web$}}}"},
	{"wagon-image-target", "{entries: {api$: {}}, seams: {Render$: {provider: api$, impl: x, image_target: fn, function_stage: other}}, targets: {dev$: {runtime: fargate, region: r, backend: {bucket: b, lock_table: l}, aws_profile: me, entries: {api$: container}, seams: {Render$: lambda}}}}"},
	{"wagon-lambda", "{entries: {api$: {}}, seams: {Render$: {provider: api$, impl: x}}, targets: {dev$: {runtime: docker-compose, entries: {api$: container}, seams: {Render$: lambda}}}}"},
	{"resource-kind", "{resources: {jobs$: {type: queue, kind: rabbitmq, variant: redis-streams}}}"},
	{"override-kind", "{resources: {jobs$: {type: queue}}, targets: {dev$: {runtime: docker-compose, composition: {jobs$: {mode: oss-local, kind: rabbitmq, variant: redis-streams}}}}}"},
	{"database-name", "{resources: {db$: {type: db.sql, dbname: shop, database: other}}}"},
	{"secret-from", "{entries: {api$: {uses: [key$]}}, secrets: {key$: {from: vault}}}"},
	{"secret-path-store", "{secrets: {key$: {from: store, path: prod/key, id: other/key}}}"},
	{"secret-path-environment", "{entries: {api$: {uses: [key$]}}, secrets: {key$: {from: env, path: FIRST$, name: SECOND$}}}"},
	// Two of the next one choose between the same two names, for one entry.
	{"secret-path-environment", "{entries: {api: {uses: [other$]}}, secrets: {other$: {from: env, path: FIRST, name: SECOND}}}"},
	{"secret-path-environment", "{entries: {api: {uses: [other$]}}, secrets: {other$: {from: env, path: SECOND, name: THIRD$}}}"},
}

// TestPairsOfChoices takes every offer of a finding beside every offer of another one in the
// same file, where both offer several.
func TestPairsOfChoices(t *testing.T) {
	t.Parallel() // after the tests that measure
	files, replays, mixed := 0, 0, 0
	follow := func(name, text string) {
		t.Helper()
		files++
		for _, number := range choicesOf(t, checked(t, text)) {
			if replays++; number < 0 {
				mixed++
			}
			if wrong, _, _ := replayed(t, text, number); len(wrong) > 0 {
				t.Errorf("%s, choice %d: %s\n%s", name, number, strings.Join(wrong, "\n"), text)
			}
		}
	}
	offersSeveral := func(text, row string) bool {
		s := checked(t, text)
		return slices.ContainsFunc(s.found, func(f finding) bool {
			return (row == "" || f.row.id == row) && len(f.row.advise(s.f, f.hit).offers) > 1
		})
	}
	type pair struct{ name, first, second string }
	var ofParts, ofCases []pair
	for i, a := range choosing {
		one := func(part, ending string) string { return strings.ReplaceAll(part, "$", ending) }
		if text := inOne(t, one(a.part, "1"), "{}"); !offersSeveral(text, a.row) || formerPlan(text) == nil {
			t.Errorf("%s has no choice in a file that the old parser takes:\n%s", a.row, text)
		}
		for _, b := range choosing[i:] {
			for _, two := range [][2]string{{one(a.part, "1"), one(b.part, "2")}, {one(a.part, "1"), one(b.part, "1")}, {one(b.part, "1"), one(a.part, "1")}} {
				ofParts = append(ofParts, pair{a.row + " + " + b.row, two[0], two[1]})
			}
		}
	}
	for _, two := range someOf(ofParts) {
		if text := inOne(t, two.first, two.second); formerPlan(text) != nil {
			follow(two.name, text)
		}
	}
	var asking []oneCase
	for _, c := range cases {
		if offersSeveral(completed(t, c.text), "") {
			asking = append(asking, c)
		}
	}
	for i, a := range asking {
		for j, b := range asking {
			if i != j {
				ofCases = append(ofCases, pair{a.name + " + " + b.name, a.text, b.text})
			}
		}
	}
	for _, two := range someOf(ofCases) {
		follow(two.name, inOne(t, two.first, two.second))
	}
	t.Logf("%d parts and %d cases with a choice, %d files, %d replays, %d of them with mixed choices", len(choosing), len(asking), files, replays, mixed)
	if mixed == 0 {
		t.Error("no choice was mixed")
	}
}
