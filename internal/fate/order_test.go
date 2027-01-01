package fate

import (
	"math/rand"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/edit"
)

// These tests search for offers whose order matters. An author makes the edits of one
// report in any order, or follows one offer, checks again and follows another. Neither may
// decide what the file is in the end.

// followed is the offer of a finding that an author has chosen.
type followed struct {
	finding int
	edits   []edit.Edit
}

// choices returns the chosen offer of each finding that shows it.
func (s step) choices(t testing.TB, number int) []followed {
	t.Helper()
	var out []followed
	for i := range s.told {
		if edits := s.pick(t, i, number); edits != nil {
			out = append(out, followed{i, edits})
		}
	}
	return out
}

// byHand makes the edits of one offer after another, all as they were read in one report:
// the number of an item is the one it had there. It returns the place of an offer that
// cannot be followed any more, or -1.
//
// It is written apart from what the meeting does, so that each can show the other wrong.
func byHand(tree any, offers []followed) (after any, stuck int) {
	report := &file{tree: tree}
	after = tree
	var gone []string // what is taken out, by the pointers of the report
	for n, o := range offers {
		// An offer that only takes away has nothing left to do where the part is gone.
		takes := !slices.ContainsFunc(o.edits, func(e edit.Edit) bool { return e.Action != edit.Remove })
		var mine []string
		for _, e := range o.edits {
			if slices.ContainsFunc(gone, func(p string) bool { return e.Pointer == p || strings.HasPrefix(e.Pointer, p+"/") }) {
				if takes {
					continue
				}
				return nil, n
			}
			now, written := e, strings.Split(e.Pointer, "/")
			tokens := slices.Clone(written)
			for i := 1; i < len(tokens); i++ {
				holder := strings.Join(written[:i], "/")
				if index, is := indexOf(written[i]); is && listAt(report, holder) != nil {
					fewer := 0
					for _, p := range slices.Concat(gone, mine) {
						in, last := split(p)
						if before, is := indexOf(last); is && in == holder && before < index {
							fewer++
						}
					}
					tokens[i] = decimal(index - fewer)
				}
			}
			now.Pointer = strings.Join(tokens, "/")
			edits := []edit.Edit{now}
			held := listAt(&file{tree: after}, now.Pointer)
			items, whole := itemsOf(e)
			if e.Action == edit.Add && matches("/entries/*/uses", e.Pointer) {
				items, whole = []any{e.Value}, true
			}
			if _, was := report.placeAt(e.Pointer); whole && writesList(e) && held != nil && (!was || e.Action == edit.Add) {
				edits = nil // the list is there, so what it lacks is added
				for _, item := range items {
					if !slices.Contains(held, item) {
						edits = append(edits, edit.Edit{Action: edit.Add, Pointer: now.Pointer, Value: item})
					}
				}
			}
			next, fault := edit.Apply(after, edits...)
			if fault != nil {
				return nil, n
			}
			after = next
			if e.Action == edit.Remove {
				mine = append(mine, e.Pointer)
			}
		}
		gone = append(gone, mine...)
	}
	return after, -1
}

func listAt(f *file, pointer string) []any {
	if pointer == "" {
		return nil
	}
	p, _ := f.placeAt(pointer)
	return listOf(p.value)
}

// ends follows the chosen offers one at a time, each with a new check after it, in a random
// order until none is left.
func (s step) ends(t testing.TB, r *rand.Rand, number int) (last step, end bool) {
	t.Helper()
	for range 300 {
		offers := s.choices(t, number)
		if len(offers) == 0 {
			return s, true
		}
		s = s.next(t, offers[r.Intn(len(offers))].edits)
	}
	return s, false
}

// orders counts what the search has followed.
type orders struct {
	files, reports, ways int
	names                atRest
}

// search follows the advice for a file in random orders, and returns where they part: the
// offers of each report in several orders, and one offer after another with a check after
// each.
func (o *orders) search(t testing.TB, r *rand.Rand, s step, number int) (wrong []string) {
	t.Helper()
	o.files++
	way, _ := s.toTheEnd(t, number)
	wrong, names := untold(way)
	o.names.add(names)
	for i, report := range way {
		offers := report.choices(t, number)
		if len(offers) < 2 || i+1 == len(way) {
			continue
		}
		for range 3 {
			o.reports++
			r.Shuffle(len(offers), func(i, j int) { offers[i], offers[j] = offers[j], offers[i] })
			after, stuck := byHand(report.tree, offers)
			if stuck >= 0 {
				wrong = append(wrong, "one report: "+report.found[offers[stuck].finding].row.id+" cannot be followed after others")
			} else if where := differ(after, way[i+1].tree); where != "" {
				wrong = append(wrong, "one report: two orders differ in "+where)
			}
		}
	}
	o.ways++
	last, ended := s.ends(t, r, number)
	if !ended {
		wrong = append(wrong, "report after report: there is no end")
	} else if where := differ(last.tree, way[len(way)-1].tree); where != "" {
		var asked []string
		for i, f := range s.found {
			if chosenOnce[f.row.id] != "" && s.told[i].asks && !slices.Contains(asked, f.row.id) {
				asked = append(asked, f.row.id)
			}
		}
		if len(asked) == 0 || slices.ContainsFunc(strings.Split(where, " "), func(shape string) bool { return !strings.HasPrefix(shape, "/targets/*/entries") }) {
			wrong = append(wrong, "report after report: the ends differ in "+where+" "+strings.Join(asked, " "))
		}
	}
	slices.Sort(wrong)
	return slices.Compact(wrong)
}

// differ returns the shapes of the places where two trees do not say the same, or "".
func differ(a, b any) string {
	x, y := inValue(a), inValue(b)
	if reflect.DeepEqual(x, y) {
		return ""
	}
	var shapes []string
	for _, at := range changes("", x, y) {
		if shape := shapeOf(at); !slices.Contains(shapes, shape) {
			shapes = append(shapes, shape)
		}
	}
	slices.Sort(shapes)
	return strings.Join(shapes, " ")
}

// TestAnyOrder searches the cases, the fixtures and many files that the old parser accepts.
func TestAnyOrder(t *testing.T) {
	t.Parallel() // after the tests that measure
	const files, seed = filesInAnyOrder, 23
	var o orders
	var w wrongs
	r := rand.New(rand.NewSource(5))
	try := func(text string, order []string, choices ...int) {
		for _, number := range choices {
			s := checked(t, text)
			s.order = order
			for _, wrong := range o.search(t, r, s, number) {
				w.add(text, "%s", wrong)
			}
		}
	}
	for _, file := range oldFiles(t) {
		try(completed(t, file.text), nil, 0, 1)
	}
	for _, crowded := range []bool{false, true} {
		m := maker{rand.New(rand.NewSource(seed))}
		for made := range files {
			text, order := m.accepted(t, crowded)
			if crowded {
				try(text, order, made%2, -1-made)
			} else {
				try(text, order, 0, 1)
			}
		}
	}
	t.Logf("%d files of each generator, %d files and choices, %d orders of one report, %d ways of one offer at a time; names from two things at the end: %+v", files, o.files, o.reports, o.ways, o.names)
	w.report(t)
}

// keepsItsName is a file in which one secret would get the name that another one leaves, and
// that one cannot leave it: the name that it would get is a third one's.
const keepsItsName = "{entries: {api: {uses: [database-url, other, third]}}, secrets: {database-url: {from: env, path: API_KEY}, other: {from: env, path: DATABASE_URL}, third: {from: env, name: API_KEY}}}"

// Files in which one offer changes what another one says, each with the reason in its name.
func TestOffersThatDepend(t *testing.T) {
	r := rand.New(rand.NewSource(3))
	for _, c := range []struct{ name, text string }{
		{"an old name gives way to what a wagon uses", "{entries: {api: {path: a}}, resources: {a: {type: queue}, b: {type: queue, settings: {url: QUEUE_URL}}}, seams: {Embed: {path: a, uses: [a]}, Render: {provider: api, uses: [a, b]}}}"},
		{"an old name gives way to a secret", "{entries: {api: {path: a}}, resources: {c: {type: db.sql, database: x}, d: {type: db.sql, database: x}}, seams: {Embed: {path: a, uses: [c, key]}}, secrets: {key: {from: vault, path: DATABASE_URL}}}"},
		{"a name that a secret can get", "{entries: {api: {uses: [key, two]}}, secrets: {key: {from: vault, path: API_KEY}, two: {from: env, path: API_KEY}}}"},
		{"a secret gives way to what a wagon uses", "{entries: {api: {path: a}, web: {uses: [db, two]}}, resources: {db: {type: db.sql, database: x}}, seams: {Embed: {path: b, uses: [db]}, Render: {uses: [two]}}, secrets: {two: {from: env, path: DATABASE_URL}}}"},
		{"two wagons whose entry is asked for", "{entries: {api: {path: a}, web: {path: a}}, seams: {Embed: {path: a, uses: [key]}, Render: {path: a, uses: [two]}}, secrets: {key: {name: SAME}, two: {name: SAME}}}"},
		{"two triggers for what is no queue", "{entries: {api: {triggers: [{queue: {from: d}}, {queue: {from: d}}]}}, resources: {a: {type: queue}, b: {type: queue}, d: {type: cache}}}"},
		{"a queue beside the one that is asked for", "{entries: {api: {uses: [a], triggers: [{queue: {from: a}}, {queue: {from: d}}]}}, resources: {a: {type: queue}, b: {type: queue}, d: {type: cache}}}"},
		{"a queue that may be the one that is asked for", "{entries: {api: {uses: [c]}, web: {uses: [a], triggers: [{queue: {from: d}}]}}, resources: {a: {type: queue, settings: {url: OTHER}}, c: {type: queue}, d: {type: cache}}}"},
		{"a trigger for what a wagon uses, which is no queue", "{entries: {api: {triggers: [{queue: {from: c}}, {queue: {from: d}}]}}, resources: {c: {type: bucket, settings: {bucket: QUEUE_URL}}, d: {type: queue}}, seams: {Render: {provider: api, uses: [c]}}}"},
		{"an entry that is placed once its queue is named", "{entries: {web: {uses: [a], triggers: [{queue: {from: a}}]}}, resources: {a: {type: bucket, settings: {bucket: QUEUE_URL}}, d: {type: queue}}, targets: {prod: {runtime: docker-compose, entries: {web: batch}}}}"},
		{"a secret with the name of a queue that is asked for", "{entries: {api: {uses: [key], triggers: [{queue: {from: d}}]}}, resources: {a: {type: queue, settings: {url: MINE}}, d: {type: cache}}, secrets: {key: {from: env, path: MINE}}}"},
		{"an engine that is managed once the word is gone", "{entries: {api: {}}, resources: {b: {type: queue, composition: by-id}}, targets: {dev: {runtime: docker-compose, default_composition: cloud-managed, composition: {b: {kind: '', variant: redis-streams}}}}}"},
		{"a key beside one that waits", "{entries: {api: {}}, resources: {c: {type: queue, composition: by-id}}, targets: {dev: {runtime: docker-compose, creds_passthrough: true, default_composition: cloud-managed, composition: {c: {size: 1, kind: redis-streams}}}}}"},
		{"an entry that is placed once a trigger with several keys has its queue", "{entries: {api: {uses: [a], triggers: [{queue: {from: a}, stream: {}}]}, web: {}}, resources: {a: {type: db.sql, database: x, settings: {url: QUEUE_URL}}, e: {type: queue}}, targets: {dev: {runtime: docker-compose, entries: {web: container}}}}"},
		{"two secrets that can swap their names", "{entries: {api: {uses: [key, first]}}, secrets: {key: {from: vault, name: API_KEY, path: MINE}, first: {from: env, name: API_KEY, path: MINE}}}"},
		{"a trigger that goes with its resource", "{entries: {api: {triggers: [{queue: {from: ev}}]}}, resources: {ev: {type: stream}, jobs: {type: queue, composition: oss-local}}, targets: {dev: {creds_passthrough: true, default_composition: cloud-managed, runtime: docker-compose}}}"},
		{"a secret that keeps its name while its new one is taken", keepsItsName},
	} {
		var o orders
		found := map[string]bool{}
		for i := range 140 / oneIn {
			for _, wrong := range o.search(t, r, checked(t, completed(t, c.text)), i%14-12) {
				found[wrong] = true
			}
		}
		for _, wrong := range sortedKeys(found) {
			t.Errorf("%s: %s", c.name, wrong)
		}
	}
}
