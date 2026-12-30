package fate

import (
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/edit"
)

// limitsOfHints are how much a hint can tell. What is decided is the same for each.
var limitsOfHints = []limits{{1, 1}, {3, 10}, {8, 20}}

// startOf decides a file in which the secret "start" is to take a name that another secret has
// in each of its entries, and returns its finding with what is decided of it.
// bodies are the names that the secret of each entry is to have.
func startOf(t *testing.T, bodies []string) (*file, hit, verdict) {
	t.Helper()
	var entries, secrets, placed strings.Builder
	for i, body := range bodies {
		n := decimal(i + 101) // so that the order is that of the numbers
		uses := "start, b" + n
		if strings.Contains(body, "OWNED") {
			uses += ", fixed"
		}
		entries.WriteString("  e" + n + ": {uses: [" + uses + "]}\n")
		secrets.WriteString("  b" + n + ": {from: env, name: HELD, path: " + strings.ReplaceAll(body, "#", n) + "}\n")
		placed.WriteString("e" + n + ": container, ")
	}
	text := "name: s\nentries:\n" + entries.String() + "secrets:\n  start: {from: env, path: HELD}\n" + secrets.String() +
		"  fixed: {from: env, name: OWNED}\ntargets: {dev: {runtime: docker-compose, entries: {" + placed.String() + "}}}\n"
	f := fileOf(t, text)
	var hits []hit
	for _, one := range f.findings() {
		hits = append(hits, one.hit)
	}
	i := slices.IndexFunc(hits, func(h hit) bool { return h.exact() == "/secrets/start/path" })
	if i < 0 {
		t.Fatalf("nothing is found of the start in\n%s", text)
	}
	return f, hits[i], f.meet(hits)[i].verdict
}

// What decides that it is not enough to change several bindings together is found wherever it
// is, and is told before all that can be cut.
func TestEndOfWhatChangesTogether(t *testing.T) {
	const freed = "FREE_#"
	at := func(n, of int) []string {
		bodies := slices.Repeat([]string{freed}, of)
		if n > 0 {
			bodies[n-1] = "OWNED"
		}
		return bodies
	}
	for _, c := range []struct {
		name   string
		bodies []string
		end    ending
		by     string // the number of the entry and of the secret that decide
	}{
		{"the last of four", at(4, 4), endsBlocked, "104"},
		{"the first of four", at(1, 4), endsBlocked, "101"},
		{"the only one", at(1, 1), endsBlocked, "101"},
		{"beyond every limit", at(30, 30), endsBlocked, "130"},
		{"in the middle of many", at(15, 30), endsBlocked, "115"},
		{"two, of which the first counts", append(at(3, 12), "OWNED"), endsBlocked, "103"},
		{"none", at(0, 30), endsFree, ""},
	} {
		f, h, v := startOf(t, c.bodies)
		if len(v.left) > 0 || len(v.reasons) != 1 || v.reasons[0].kind != nameHeld {
			t.Errorf("%s: %+v", c.name, v)
			continue
		}
		names := v.reasons[0].names
		if names.standing != needsTogether || len(names.conflicts) != len(c.bodies) || names.chain.end != c.end {
			t.Errorf("%s: standing %d with %d conflicts, and the end %d", c.name, names.standing, len(names.conflicts), names.chain.end)
			continue
		}
		if c.end == endsBlocked {
			is, want := names.chain.at, conflict{cell: cell{"e" + c.by, "OWNED"}, standing: hasFixedOwner, taker: source{"secrets", "b" + c.by, ""}}
			if is.cell != want.cell || is.standing != want.standing || is.taker != want.taker || is.owner() != (source{"secrets", "fixed", ""}) {
				t.Errorf("%s: it is blocked at %+v", c.name, is)
			}
		}
		for _, l := range limitsOfHints {
			first, _, there := strings.Cut(f.say(h, v, l), "have to be changed together")
			if !there {
				t.Errorf("%s, %+v: the hint does not say that they change together: %s", c.name, l, first)
			}
			first, _, _ = strings.Cut(first, ": ")
			for _, says := range []string{"is not enough", `the entry "e` + c.by + `"`, `the secret "b` + c.by + `"`, `the secret "fixed" keeps`, "decide which of these bindings changes"} {
				if strings.Contains(first, says) != (c.end == endsBlocked) {
					t.Errorf("%s, %+v: %q is in the first part, or not: %s", c.name, l, says, first)
				}
			}
		}
	}
}

// endOf decides a file and returns how the change of a secret's name stands.
func endOf(t *testing.T, text, id string) *nameVerdict {
	t.Helper()
	s := checked(t, text)
	for i, f := range s.found {
		if f.exact() == "/secrets/"+id+"/path" && len(s.told[i].reasons) == 1 && s.told[i].reasons[0].names != nil {
			return s.told[i].reasons[0].names
		}
	}
	t.Fatalf("nothing is decided of %s", id)
	return nil
}

// What keeps a name is the first by entry, setting and taker of all that can be reached, also
// through a change that something else is in the way of already.
func TestEndBeyondABlockedChange(t *testing.T) {
	const deployed = "targets: {dev: {runtime: docker-compose, entries: {api: container, web: container}}}\n"
	secret := func(id string) source { return source{"secrets", id, ""} }
	for _, c := range []struct {
		name, text   string
		at           cell
		taker, owner source
	}{
		{"in the first entry", "name: s\nentries: {api: {uses: [a, b, c, f]}, web: {uses: [b, d]}}\nsecrets: {a: {from: env, path: B}, b: {from: env, path: NEXT}, c: {from: env}, d: {from: env, name: NEXT}, f: {from: env, name: NEXT, path: C}}\n",
			cell{"api", "C"}, secret("f"), secret("c")},
		{"in the entry of the blocked one", "name: s\nentries: {web: {uses: [a, b, c, f]}, api: {uses: [b, d]}}\nsecrets: {a: {from: env, path: B}, b: {from: env, path: NEXT}, c: {from: env}, d: {from: env, name: NEXT}, f: {from: env, name: NEXT, path: C}}\n",
			cell{"api", "NEXT"}, secret("b"), secret("d")},
	} {
		v := endOf(t, c.text+deployed, "a")
		if v.standing != needsTogether || v.chain.end != endsBlocked || v.chain.at.cell != c.at || v.chain.at.taker != c.taker || v.chain.at.owner() != c.owner {
			t.Errorf("%s: standing %d, %+v", c.name, v.standing, v.chain)
		}
	}
}

// Of more entries than a hint lists, the one that decides is named.
func TestEndNamesTheEntryOfMany(t *testing.T) {
	for _, c := range []struct{ name, other, says string }{
		{"a fixed owner", "name: HELD", `the entry "e101" and more entries would get one setting name from the secret "start", and each of them already gets that name from the secret "other"`},
		{"a contested name", "path: HELD", `the entry "e101" and more entries would get one setting name from the secret "other" and from the secret "start"`},
	} {
		var entries, placed strings.Builder
		for i := range 11 {
			entries.WriteString("  e" + decimal(i+101) + ": {uses: [start, other]}\n")
			placed.WriteString("e" + decimal(i+101) + ": container, ")
		}
		text := "name: s\nentries:\n" + entries.String() + "secrets: {start: {from: env, path: HELD}, other: {from: env, " + c.other + "}}\ntargets: {dev: {runtime: docker-compose, entries: {" + placed.String() + "}}}\n"
		ruledSo(t, c.name, text, decision{pathOf("start"), 0, []string{c.says}, []string{"some entries"}})
		if hint := hintOf(t, text, "/secrets/start/path"); !strings.Contains(hint, "some entries would get") || strings.Contains(hint, "e101") {
			t.Errorf("%s, with a version: %s", c.name, hint)
		}
	}
}

// An offer that waits for others, each of which waits for the next, is told what the last one
// waits for, however many there are.
func TestEndOfManyTurns(t *testing.T) {
	const n = 3 * mostAtOnePart
	var changes []change
	at := func(i int) string { return "/resources/r" + decimal(i) + "/variant" }
	for i := range n {
		changes = append(changes, change{offers: []revision{{edits: []edit.Edit{set(at(i), "x"), set(at(i+1), "y")}}}})
	}
	for _, held := range []bool{false, true} {
		m := fileOf(t, repeatedly("resources:\n", "  r#: {type: cache}\n", n+1)).meeting(make([]hit, n), changes)
		m.withhold(m.inAnyOrder())
		want := needsTurn
		if held {
			m.withhold(map[ref]reason{{0, 0}: {kind: goesAway}})
			want = turnIsHeld
		}
		m.explain()
		for i, v := range m.told[1:] {
			if len(v.reasons) != 1 || v.reasons[0].kind != want {
				t.Errorf("the first is held %t, offer %d: %+v", held, i+1, v.reasons)
			}
		}
	}
}

// Where each takes the name that the next one leaves, all of them together are enough.
func TestRingChangesTogether(t *testing.T) {
	f := fileOf(t, "name: s\nentries: {api: {uses: [a, b, c]}}\nsecrets:\n  a: {from: env, name: A, path: B}\n  b: {from: env, name: B, path: C}\n  c: {from: env, name: C, path: A}\ntargets: {dev: {runtime: docker-compose, entries: {api: container}}}\n")
	var hits []hit
	for _, one := range f.findings() {
		hits = append(hits, one.hit)
	}
	all := f.meet(hits)
	if len(all) != 3 {
		t.Fatalf("%d findings", len(all))
	}
	for i, v := range all {
		// Each can keep the name that it has.
		if !slices.Equal(v.left, []int{0}) || len(v.reasons) != 1 || v.reasons[0].names == nil || v.reasons[0].names.standing != needsTogether || v.reasons[0].names.chain.end != endsInRing {
			t.Errorf("%s: %+v", hits[i].exact(), v)
			continue
		}
		for _, l := range limitsOfHints {
			if hint := f.say(hits[i], v.verdict, l); strings.Contains(hint, "enough") || !strings.Contains(hint, "have to be changed together") {
				t.Errorf("%s, %+v: %s", hits[i].exact(), l, hint)
			}
		}
	}
}

// A name that two of those that change together ask for is an end, and names the first two of
// them. One that one of them asks for and another proposal as well is none, and is there beside
// whatever the end is: with that proposal made too, which is the taker, two give the name that
// did not both before.
func TestEndIsWhatTheGroupComesTo(t *testing.T) {
	const deployed = "\ntargets: {dev: {runtime: docker-compose, entries: {api: container}}}\n"
	const start = "start: {from: env, path: HELD}, d: {from: env, name: HELD, path: X}, b: {from: env, name: HELD, path: E}, e: {from: env, path: X}, a: {from: env, path: X}"
	// Both d and b need the name that z leaves, and z is there once.
	const twoWays = "start: {from: env, path: HELD}, d: {from: env, name: HELD, path: Z}, b: {from: env, name: HELD, path: Z}, z: {from: env, path: X}, a: {from: env, path: X}"
	const ring = "p: {from: env, name: P, path: Q}, q: {from: env, name: Q, path: P}, a: {from: env, path: Q}"
	at := func(entry, setting, taker, owner string) string {
		return entry + " " + setting + " from " + taker + " and " + owner
	}
	for _, c := range []struct {
		name, entries, secrets, of string
		end                        ending
		at, beside                 string
	}{
		{"one of the group and another one", "left: {uses: [start, d]}, api: {uses: [d, a]}", start, "start", endsFree, "", at("api", "X", "a", "d")},
		{"two of the group", "left: {uses: [start, d]}, right: {uses: [start, b]}, tail: {uses: [b, e]}, api: {uses: [d, e]}", start, "start", endsContested, at("api", "X", "d", "e"), ""},
		{"two of the group and another one before them", "left: {uses: [start, d]}, right: {uses: [start, b]}, tail: {uses: [b, e]}, api: {uses: [a, d, e]}", start, "start", endsContested, at("api", "X", "d", "e"), at("api", "X", "a", "d")},
		{"three of the group", "left: {uses: [start, d]}, right: {uses: [start, b]}, tail: {uses: [b, e, f]}, api: {uses: [f, e, d]}",
			start + ", f: {from: env, name: E, path: X}", "start", endsContested, at("api", "X", "d", "e"), ""},
		{"a name that something is to leave", "left: {uses: [start, d]}, api: {uses: [d, a, x]}", start + ", x: {from: env, path: FREE}", "start", endsFree, "", at("api", "X", "a", "d")},
		{"beside what is kept", "left: {uses: [start, d]}, api: {uses: [d, a]}, web: {uses: [d, x]}", start + ", x: {from: env}", "start", endsBlocked, at("web", "X", "d", "x"), at("api", "X", "a", "d")},
		{"one that is reached by two ways", "left: {uses: [start, d]}, right: {uses: [start, b]}, one: {uses: [d, z]}, two: {uses: [b, z]}, api: {uses: [z, a]}",
			twoWays, "start", endsFree, "", at("api", "X", "a", "z")},
		{"a ring", "left: {uses: [p, q]}, api: {uses: [p, a]}", ring, "p", endsInRing, "", at("api", "Q", "a", "p")},
		{"the other one of the ring", "left: {uses: [p, q]}, api: {uses: [p, a]}", ring, "q", endsInRing, "", at("api", "Q", "a", "p")},
	} {
		v := endOf(t, "name: s\nentries: {"+c.entries+"}\nsecrets: {"+c.secrets+"}"+deployed, c.of)
		if v.standing != needsTogether {
			t.Errorf("%s: standing %d", c.name, v.standing)
			continue
		}
		said, beside := "", ""
		if is := v.chain.at; v.chain.end >= endsContested {
			said = at(is.entry, is.setting, is.taker.id, is.owner().id)
		}
		if is := v.chain.beside; is != nil {
			beside = at(is.entry, is.setting, is.taker.id, is.owner().id)
		}
		if v.chain.end != c.end || said != c.at || beside != c.beside {
			t.Errorf("%s: the end is %d at %q, beside %q", c.name, v.chain.end, said, beside)
		}
	}
}

// Another proposal is told after those that change together, within every limit, and not as a
// thing that keeps them from being enough.
func TestBesideIsTold(t *testing.T) {
	for _, asked := range []bool{false, true} {
		var entries, secrets, placed strings.Builder
		for i := range 12 {
			n := decimal(i + 101)
			entries.WriteString("  e" + n + ": {uses: [start, b" + n + ", c" + n + "]}\n")
			secrets.WriteString("  b" + n + ": {from: env, name: HELD, path: NEXT_" + n + "}\n  c" + n + ": {from: env, name: C" + n)
			if asked && i == 11 {
				secrets.WriteString(", path: NEXT_" + n)
			}
			secrets.WriteString("}\n")
			placed.WriteString("e" + n + ": container, ")
		}
		text := "name: s\nentries:\n" + entries.String() + "secrets:\n  start: {from: env, path: HELD}\n" + secrets.String() +
			"targets: {dev: {runtime: docker-compose, entries: {" + placed.String() + "}}}\n"
		s := checked(t, text)
		i := slices.IndexFunc(s.found, func(one finding) bool { return one.exact() == "/secrets/start/path" })
		if i < 0 {
			t.Fatal("nothing is found of the start")
		}
		for _, l := range limitsOfHints {
			hint := s.told[i].f.say(s.told[i].hit, s.told[i].verdict, l)
			const clause = `, and if the secret "c112" gets another name as well, the entry "e112" gets one name from the secret "b112" and from the secret "c112", so decide which of them the code reads under that name; "name" is`
			before, _, there := strings.Cut(hint, clause)
			if there != asked || strings.Contains(hint, "enough") || asked && !strings.Contains(before, "have to be changed together, by hand") {
				t.Errorf("another one asks %t, %+v: %s", asked, l, hint)
			}
		}
	}
}

// crossed is n levels of two changes that each need both of the next level. Each asks for its
// name in an entry where another proposal does so as well.
func crossed(n int) string {
	var number *strings.Replacer
	entries, secrets := "name: s\nentries:\n", "secrets:\n"
	for i := range n {
		number = strings.NewReplacer("#", decimal(i), "N", decimal(i+1))
		entries += number.Replace("  la#: {uses: [a#, aN]}\n  ma#: {uses: [a#, bN]}\n  lb#: {uses: [b#, aN]}\n  mb#: {uses: [b#, bN]}\n  p#: {uses: [a#, x#]}\n  q#: {uses: [b#, y#]}\n")
		secrets += number.Replace("  a#: {from: env, name: K#, path: KN}\n  b#: {from: env, name: K#, path: KN}\n  x#: {from: env, name: X#, path: KN}\n  y#: {from: env, name: Y#, path: KN}\n")
	}
	return entries + secrets + number.Replace("  aN: {from: env, name: KN, path: FREE_A}\n  bN: {from: env, name: KN, path: FREE_B}\n") +
		"targets: {dev: {runtime: docker-compose, entries: {la0: container}}}\n"
}

// What two changes of a level lead to is the same, and is worked out for each. That it is
// one again further on keeps the work in step with the file.
func TestWorkOfCrossedGroups(t *testing.T) {
	if v := endOf(t, crossed(3), "a0"); v.standing != needsTogether || v.chain.end != endsFree || v.chain.beside == nil || v.chain.beside.cell != (cell{"p0", "K1"}) {
		t.Fatalf("the first of three levels: %+v, %+v", v, v.chain)
	}
	var before cost
	for _, n := range []int{100, 200, 400} {
		c := costOf(t, crossed(n))
		t.Logf("%d levels: %d steps, %d bytes", n, c.steps, c.bytes)
		if tooLarge(c.found) {
			t.Errorf("%d levels are too large", n)
		}
		if before.steps > 0 && (c.steps > before.steps*5/2 || c.bytes > before.bytes*27/10) {
			t.Errorf("%d levels take %d steps and %d bytes, and half of them %d and %d", n, c.steps, c.bytes, before.steps, before.bytes)
		}
		before = c
	}
}

// rungs is two chains of n changes, and n more changes that each need one of either chain at a
// level of their own. Each change of a chain asks for its name in an entry where another
// proposal does so as well. Those entries come chain after chain, or level after level.
func rungs(n int, byLevel bool) string {
	inOrder := "ma% mb%"
	if byLevel {
		inOrder = "m%a m%b"
	}
	var entries, secrets strings.Builder
	for i := range n {
		// The numbers have one length, so that the entries are in their order.
		ofA, ofB, _ := strings.Cut(strings.ReplaceAll(inOrder, "%", decimal(10_000+i)), " ")
		number := strings.NewReplacer("#", decimal(i), "N", decimal(i+1), "OFA", ofA, "OFB", ofB)
		entries.WriteString(number.Replace("  la#: {uses: [a#, aN]}\n  lb#: {uses: [b#, bN]}\n  ra#: {uses: [r#, a#]}\n  rb#: {uses: [r#, b#]}\n  OFA: {uses: [a#, x#]}\n  OFB: {uses: [b#, y#]}\n"))
		secrets.WriteString(number.Replace("  a#: {from: env, name: K#, path: KN}\n  b#: {from: env, name: K#, path: KN}\n  x#: {from: env, name: X#, path: KN}\n  y#: {from: env, name: Y#, path: KN}\n  r#: {from: env, name: R#, path: K#}\n"))
	}
	last := strings.NewReplacer("#", decimal(n))
	return "name: s\nentries:\n" + entries.String() + "secrets:\n" + secrets.String() +
		last.Replace("  a#: {from: env, name: K#, path: FREE_A}\n  b#: {from: env, name: K#, path: FREE_B}\n") +
		"targets: {dev: {runtime: docker-compose, entries: {la0: container}}}\n"
}

// Groups that share nothing, and changes that each lead into both of them, cost no more than the
// file grows, in whatever order the entries come.
func TestWorkOfGroupsThatShareNothing(t *testing.T) {
	for _, c := range []struct {
		name    string
		byLevel bool
	}{{"chain after chain", false}, {"level after level", true}} {
		first := "ma10000"
		if c.byLevel {
			first = "m10000a"
		}
		if v := endOf(t, rungs(3, c.byLevel), "r0"); v.standing != needsTogether || v.chain.end != endsFree || v.chain.beside == nil || v.chain.beside.cell != (cell{first, "K1"}) {
			t.Fatalf("%s, the first of three levels: %+v, %+v", c.name, v, v.chain)
		}
		var before cost
		for _, n := range []int{200, 400, 800} {
			text := rungs(n, c.byLevel)
			is := costOf(t, text)
			t.Logf("%s, %d levels, %d bytes of text: %d steps, %d bytes allocated", c.name, n, len(text), is.steps, is.bytes)
			if tooLarge(is.found) {
				t.Errorf("%s: %d levels are too large", c.name, n)
			}
			if before.steps > 0 && (is.steps > before.steps*5/2 || is.bytes > before.bytes*27/10) {
				t.Errorf("%s: %d levels take %d steps and %d bytes, and half of them %d and %d", c.name, n, is.steps, is.bytes, before.steps, before.bytes)
			}
			before = is
		}
	}
}
