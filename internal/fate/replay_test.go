package fate

import (
	"cmp"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/edit"
	"github.com/paulxiep/caravan/internal/load"
	"github.com/paulxiep/caravan/internal/naming"
	"github.com/paulxiep/caravan/internal/resolve"
	"github.com/paulxiep/caravan/internal/structure"
)

// These tests follow the advice as an author would, and look at what comes of it: one offer
// by itself, all offers of one call at once, and one after another in both orders with a
// new check after each.

// step is a file with what its check says to do.
type step struct {
	f     *file
	tree  any
	found []finding
	told  []counsel
	// by has the edits that made it of the file before, and start is the file at the
	// beginning, or nil in that one.
	by    []edit.Edit
	start *file
	// spoil changes the advice of a check, in the controls of these tests.
	spoil []func(step)
	// chosen has, once it is asked for, which offer of each finding an author takes, by the
	// number of the choice.
	chosen map[int][]int
	// order is the one in which the keys of a trigger are written in the next file, where it
	// is not that of the alphabet.
	order []string
}

func checked(t testing.TB, text string, spoil ...func(step)) step {
	t.Helper()
	f := fileOf(t, text)
	s := step{f: f, tree: f.tree, found: f.findings(), chosen: map[int][]int{}}
	var hits []hit
	for _, one := range s.found {
		hits = append(hits, one.hit)
	}
	s.told = f.meet(hits)
	s.spoil = spoil
	for _, spoil := range spoil {
		spoil(s)
	}
	return s
}

func textOfTree(t testing.TB, tree any) string {
	t.Helper()
	text, err := json.Marshal(tree)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

// textInOrder writes a tree with the keys of each trigger in an order, of which the old
// format read the first.
func textInOrder(t testing.TB, tree any, order []string) string {
	t.Helper()
	if order == nil {
		return textOfTree(t, tree)
	}
	var b strings.Builder
	var write func(pointer string, v any)
	write = func(pointer string, v any) {
		switch v := v.(type) {
		case map[string]any:
			keys := sortedKeys(v)
			if matches("/entries/*/triggers/*", pointer) {
				slices.SortStableFunc(keys, func(a, b string) int { return cmp.Compare(slices.Index(order, a), slices.Index(order, b)) })
			}
			b.WriteString("{")
			for i, key := range keys {
				if i > 0 {
					b.WriteString(",")
				}
				b.WriteString(textOfTree(t, key) + ":")
				write(pointer+at(key), v[key])
			}
			b.WriteString("}")
		case []any:
			b.WriteString("[")
			for i, item := range v {
				if i > 0 {
					b.WriteString(",")
				}
				write(pointer+at(decimal(i)), item)
			}
			b.WriteString("]")
		default:
			b.WriteString(textOfTree(t, v))
		}
	}
	write("", tree)
	return b.String()
}

func (s step) next(t testing.TB, edits []edit.Edit) step {
	t.Helper()
	after, fault := edit.Apply(s.tree, edits...)
	if fault != nil {
		t.Fatalf("the edits %v do not apply to %s: %+v (%v)", edits, textOfTree(t, s.tree), *fault, fault.Reason)
	}
	now := checked(t, textInOrder(t, after, s.order), s.spoil...)
	if now.by, now.start, now.order = edits, s.start, s.order; s.start == nil {
		now.start = s.f
	}
	return now
}

// choose returns which of the offers that each finding shows an author takes, or -1. The
// choice is a number among all that the row of the finding offers, or the last of them, so
// that it is the same one in every report, and where it is withheld nothing is taken. Where
// all that were chosen are withheld, it is the last of what the first of them has left. For
// a number below 0 it is another one for each finding.
func (s step) choose(number int) []int {
	if known := s.chosen[number]; known != nil {
		return known
	}
	out, some := make([]int, len(s.found)), false
	for i, f := range s.found {
		if out[i] = -1; len(s.told[i].offers) == 0 {
			continue
		}
		all := f.row.advise(s.f, f.hit).offers
		mine := number
		if number < 0 {
			h := fnv.New32a()
			fmt.Fprint(h, number, f.row.id, f.entry, numberless(f))
			mine = int(h.Sum32()>>8) % 3
		}
		out[i] = slices.IndexFunc(s.told[i].offers, func(o offer) bool { return o.number == min(mine, len(all)-1) })
		some = some || out[i] >= 0
	}
	for i := 0; i < len(out) && !some; i++ {
		out[i] = len(s.told[i].offers) - 1
		some = out[i] >= 0
	}
	s.chosen[number] = out
	return out
}

// pick returns the edits of the offer of a finding that an author takes, or nil.
func (s step) pick(t testing.TB, finding, number int) []edit.Edit {
	t.Helper()
	if at := s.choose(number)[finding]; at >= 0 {
		return s.edits(t, finding, at)
	}
	return nil
}

// edits returns the edits of an offer that a finding shows, with what it leaves open filled
// in.
func (s step) edits(t testing.TB, finding, shown int) []edit.Edit {
	t.Helper()
	offers := s.told[finding].offers
	edits := slices.Clone(offers[shown].edits)
	if edits[0].Choose && s.choice(t, edits[0].Pointer) == nil {
		edits = slices.Clone(offers[len(offers)-1].edits) // there is nothing to choose from
	}
	for i, e := range edits {
		if e.Choose {
			edits[i] = e.With(s.choice(t, e.Pointer))
		}
	}
	return edits
}

// choice is what an author might write at a place.
func (s step) choice(t testing.TB, pointer string) any {
	t.Helper()
	root := mapOf(s.tree)
	holder, key := split(pointer)
	switch key {
	case "provider":
		ids := s.f.entriesAt(mapOf(mapOf(root["seams"])[unescape.Replace(holder[len("/seams/"):])])["path"]).entries // the finding lists those
		if len(ids) == 0 {
			ids = sortedKeys(mapOf(root["entries"]))
		}
		if at := slices.IndexFunc(ids, func(id string) bool { return accepts("/seams/*/provider", id) }); at >= 0 {
			return ids[at]
		}
		return "chosen" // the entry that the choice for "entries" brings
	case "from":
		// The answer is one that does not depend on what was followed before: it goes by the
		// file at the beginning. Each id that is no queue gets a queue of its own there, which
		// no trigger of the entry has. One that states names is left alone, since whether the
		// entry has them already is for the author to see. What it uses comes first.
		f := s.f
		if s.start != nil {
			f = s.start
		}
		p, _ := (&file{tree: s.tree}).placeAt(pointer)
		names := namesIn("/entries/*/triggers/*/queue/from", pointer)
		taken, asking := map[string]bool{}, []string{}
		for _, item := range listOf(f.entry(names[0])["triggers"]) {
			from := textOf(mapOf(mapOf(item)["queue"])["from"])
			taken[from] = true
			if f.isNoQueue(from) && carried(f.typeOf(from)) && !slices.Contains(asking, from) {
				asking = append(asking, from)
			}
		}
		var free []string
		for _, used := range []bool{true, false} {
			for _, id := range sortedKeys(f.section("resources")) {
				if f.isUsed(names[0], id) == used && !taken[id] && f.typeOf(id) == "queue" && len(mapOf(f.resource(id)["settings"])) == 0 {
					free = append(free, id)
				}
			}
		}
		slices.Sort(asking)
		if turn := slices.Index(asking, textOf(p.value)); turn >= 0 && turn < len(free) {
			return free[turn]
		}
		return nil
	case "variant":
		id := namesIn("/a/*", strings.Join(strings.Split(holder, "/")[:3], "/"))[0]
		if strings.HasPrefix(holder, "/targets/") {
			_, id = split(holder)
		}
		engine := map[any]string{"queue": "rabbitmq", "bucket": "minio", "cache": "redis", "search": "opensearch"}[mapOf(mapOf(root["resources"])[id])["type"]]
		if engine == "" {
			engine = "postgres"
		}
		return engine
	case "name":
		if matches("/secrets/*", holder) {
			return "CHOSEN_" + upperSnake(namesIn("/secrets/*/name", pointer)[0])
		}
	case "path":
		if strings.HasSuffix(holder, "/cron") {
			return "/tick"
		}
	case "timezone":
		return "UTC"
	case "schedule":
		return "0 * * * *"
	case "entries":
		return map[string]any{"chosen": map[string]any{}}
	case "targets":
		return map[string]any{"chosen": map[string]any{"runtime": "docker-compose"}}
	}
	if matches("/targets/*/entries/*", pointer) {
		return "container"
	}
	keys := strings.Split(pointer, "/")[1:]
	for i, key := range keys {
		if _, isIndex := indexOf(key); isIndex {
			keys[i] = "0"
		}
	}
	schema, err := structure.Definition()
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []any{"chosen", "CHOSEN", "/chosen", "UTC", "7d", false, json.Number("1"), map[string]any{}} {
		if !slices.ContainsFunc(schema.Check(around(keys, value)), func(f structure.Failure) bool { return f.Pointer == at(keys...) }) {
			return value
		}
	}
	t.Fatalf("no choice for %s", pointer)
	return nil
}

// atOnce follows one offer of every finding, all read in one report.
func (s step) atOnce(t testing.TB, number int, but ...int) (step, []edit.Edit) {
	t.Helper()
	var edits []edit.Edit
	for i := range s.found {
		if !slices.Contains(but, i) {
			edits = append(edits, s.pick(t, i, number)...)
		}
	}
	edits = joined(edits)
	return s.next(t, edits), edits
}

// like says that two findings are of one row and about one thing, whatever number an item
// has in the meantime.
func like(a, b finding) bool {
	return a.row == b.row && a.entry == b.entry && slices.Equal(numberless(a), numberless(b))
}

// oneByOne follows the findings of one report that offer something, from the first or from
// the last, and checks again after each. What comes up on the way is not followed.
func (s step) oneByOne(t testing.TB, number int, backwards bool) (last step, ends bool) {
	t.Helper()
	first := s
	for range 200 {
		at := -1
		for i := range s.told {
			offered := slices.IndexFunc(first.found, func(f finding) bool {
				return like(f, s.found[i]) && reflect.DeepEqual(f.value, s.found[i].value) // of two items the same one
			})
			if offered < 0 {
				offered = slices.IndexFunc(first.found, func(f finding) bool { return like(f, s.found[i]) })
			}
			if s.pick(t, i, number) != nil && (at < 0 || backwards) && offered >= 0 && first.pick(t, offered, number) != nil {
				at = i
			}
		}
		if at < 0 {
			return s, true
		}
		s = s.next(t, s.pick(t, at, number))
	}
	return s, false
}

// toTheEnd follows report after report until none has an offer, and returns them all.
func (s step) toTheEnd(t testing.TB, number int) (way []step, ends bool) {
	t.Helper()
	way = []step{s}
	for range 20 {
		next, edits := way[len(way)-1].atOnce(t, number)
		if len(edits) == 0 {
			return way, true
		}
		way = append(way, next)
	}
	return way, false
}

func (s step) hasErrors() bool {
	return slices.ContainsFunc(s.found, func(f finding) bool { return f.diagnostic.Severity == diag.SeverityError })
}

func versioned(t testing.TB, tree any) any {
	t.Helper()
	out, fault := edit.Apply(tree, edit.Edit{Action: edit.Set, Pointer: "/caravan", Value: "0.1"})
	if fault != nil {
		t.Fatal(fault)
	}
	return out
}

var digits = regexp.MustCompile(`[0-9]+`)

// loading returns what the loading of a file with the version added finds, without the
// numbers of items.
func loading(t testing.TB, tree any) []string {
	t.Helper()
	_, found := load.Definition("caravan.yaml", []byte(textOfTree(t, versioned(t, tree))))
	var out []string
	for _, d := range found {
		out = append(out, d.Code+" "+digits.ReplaceAllString(d.Pointer+" "+d.Message, "#"))
	}
	return out
}

// someOf takes every oneIn-th of a list, from the first on, and beside these the ones that
// always has to be there. Without the race detector that is the whole list.
func someOf[T any](all []T, always ...func(T) bool) []T {
	var out []T
	for i, one := range all {
		if i%oneIn == 0 || slices.ContainsFunc(always, func(is func(T) bool) bool { return is(one) }) {
			out = append(out, one)
		}
	}
	return out
}

// tooManyLack says whether more of a number of things were not met than someOf leaves out.
// Where the whole list is taken, that is any.
func tooManyLack(missing, of int) bool { return missing > of-(of+oneIn-1)/oneIn }

type oldFile struct{ name, text string }

// oldFiles are the cases of the rows and the files of testdata/fate, or some of them, see
// someOf.
func oldFiles(t testing.TB) []oldFile {
	t.Helper()
	return someOf(everyOldFile(t))
}

func everyOldFile(t testing.TB) []oldFile {
	t.Helper()
	var out []oldFile
	for _, c := range cases {
		out = append(out, oldFile{c.name, c.text})
	}
	paths, err := filepath.Glob("../../testdata/fate/*/*.yaml")
	if err != nil || len(paths) < 150 {
		t.Fatalf("%d fixtures, %v", len(paths), err)
	}
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, oldFile{filepath.ToSlash(path), string(data)})
	}
	return out
}

// comesUp has the findings that following a row can bring, all of them notices: the finding
// that was followed has told of it, or asked for the choice that it follows from.
var comesUp = map[string][]string{
	"aws-profile-default": {"aws-profile"},                  // that the profile of the shell counts now
	"queue-not-used":      {"queue-from"},                   // the queue that was chosen is one the entry does not use
	"shared-type-name":    {"wagon-uses", "entry-left-out"}, // the provider uses more, or the entry gets something at all, and gets the names of that
	"entry-left-out":      {"wagon-uses"},
	// The entry is on the target now, or has a bucket beside something managed.
	"bucket-region":            {"entry-left-out", "wagon-uses", "queue-from", "resource-by-id", "override-by-id", "override-mode-by-id", "default-by-id"},
	"bucket-keys":              {"entry-left-out", "wagon-uses", "queue-from", "resource-by-id", "override-by-id", "override-mode-by-id", "default-by-id"},
	"shared-type-value":        {"resource-by-id", "override-by-id", "default-by-id"}, // Caravan provides the resource now
	"queue-repeated":           {"queue-from"},                                        // two triggers got one queue
	"queue-repeated-otherwise": {"queue-from"},
}

// chosenOnce has the rows whose findings ask one question together, so that the answer to
// one changes what the next one asks: which of the entries of a map run on the target.
var chosenOnce = map[string]string{
	"entry-lambda": "placement", "entry-batch": "placement",
}

// replayed follows the advice for one file, and returns what went wrong, whether the file
// ends as one that states the version and loads, and which rules it breaks then without a
// finding that asked about it.
func replayed(t testing.TB, text string, number int, spoil ...func(step)) (wrong []string, loads bool, known map[int]bool) {
	t.Helper()
	bad := func(format string, args ...any) { wrong = append(wrong, fmt.Sprintf(format, args...)) }
	before := checked(t, text, spoil...)
	after, _ := before.atOnce(t, number)
	followed := func(is func(finding, counsel) bool) bool {
		for i, f := range before.found {
			if is(f, before.told[i]) {
				return true
			}
		}
		return false
	}
	asked := map[string]bool{}
	for i, f := range before.found {
		question := chosenOnce[f.row.id]
		asked[question] = asked[question] || before.told[i].asks
	}
	oneQuestion := asked["placement"]
	for i, f := range before.found {
		if before.pick(t, i, number) != nil && !(oneQuestion && chosenOnce[f.row.id] != "") && count(after.found, f) >= count(before.found, f) {
			bad("%s stays", label(f))
		}
	}
	for _, f := range after.found {
		if !slices.ContainsFunc(before.found, func(b finding) bool { return like(b, f) }) && !followed(func(b finding, c counsel) bool {
			return slices.Contains(comesUp[f.row.id], b.row.id) || len(c.offers) == 0 && b.exact() == f.exact()
		}) {
			bad("%s comes up", label(f))
		}
	}
	// A queue that the entry gets by the choice changes what else is asked about its names.
	added := slices.ContainsFunc(after.found, func(f finding) bool {
		return f.row.id == "queue-not-used" && count(after.found, f) > count(before.found, f)
	})
	if !oneQuestion && !added {
		for _, backwards := range []bool{false, true} {
			by, ends := before.oneByOne(t, number, backwards)
			if ends && restoresLess(before.tree, by.tree, after.tree) {
				continue
			}
			if !ends || !reflect.DeepEqual(inValue(by.tree), inValue(after.tree)) {
				bad("one by one, backwards %v, differs from all at once:\n  %s\n  %s", backwards, textOfTree(t, by.tree), textOfTree(t, after.tree))
			}
		}
	}

	for _, at := range changes("", before.tree, after.tree) {
		if !followed(func(f finding, c counsel) bool { return len(c.offers) > 0 && announces(f, c, at) }) {
			bad("%s changes, which no finding says", at)
		}
	}
	former := doubled(before.tree)
	for _, line := range doubled(after.tree) {
		if !slices.Contains(former, line) {
			bad("%s from two sources", line)
		}
	}

	way, ends := before.toTheEnd(t, number)
	last := way[len(way)-1]
	if !ends {
		bad("there is no end to the advice")
	}
	if last.hasErrors() {
		return wrong, false, nil // something is asked that no offer answers
	}
	known, left, loads := judged(t, text, way)
	return append(wrong, left...), loads, known
}

// speaksOf has the key that a hint names where it tells of what a rule will ask for: who
// calls a wagon, and what credentials are passed through for.
var speaksOf = map[string]string{
	"definition.caller-outside-code-set": "callers",
	"definition.interface-required":      "callers",
	"definition.passthrough-invalid":     "creds_passthrough",
}

// changes returns the parts that differ between two trees. A list that differs is one part.
func changes(at string, a, b any) []string {
	x, y := mapOf(a), mapOf(b)
	if x == nil || y == nil {
		if reflect.DeepEqual(a, b) {
			return nil
		}
		return []string{at}
	}
	var out []string
	for _, key := range sortedKeys(merged(x, y).(map[string]any)) {
		if v, there := x[key]; !there {
			out = append(out, at+"/"+escape.Replace(key))
		} else if w, there := y[key]; !there {
			out = append(out, at+"/"+escape.Replace(key))
		} else {
			out = append(out, changes(at+"/"+escape.Replace(key), v, w)...)
		}
	}
	return out
}

// announces says whether a finding tells of a change: it stands at the part, inside it or
// around it, or its hint names the key.
func announces(f finding, c counsel, at string) bool {
	own := f.exact()
	holder, key := split(at)
	if slices.Contains(f.names, unescape.Replace(key)) && strings.Contains(holder[1:], "/") {
		_, key = split(holder) // what a target states for the thing that the finding is about
	}
	return at == own || strings.HasPrefix(at, own+"/") && own != "" && f.row.about != aboutHolder || strings.HasPrefix(own, at+"/") ||
		strings.Contains(c.hint(), quote(key)) || key == "triggers" && strings.Contains(c.hint(), "trigger") ||
		own == "" && strings.Contains(c.hint(), quote(holder[min(1, len(holder)):]))
}

// restoresLess says whether two files that came of one are alike but for names of resources that
// only the second states, and that nobody gets there any more. An entry that is taken off a target
// first gets nothing there, and so it has lost no name there that would be given back afterwards.
func restoresLess(before, less, more any) bool {
	stated := mapOf(mapOf(less)["resources"])
	for id, r := range mapOf(mapOf(more)["resources"]) {
		names, all := mapOf(mapOf(stated[id])["settings"]), mapOf(mapOf(r)["settings"])
		for detail, name := range names {
			if all[detail] != name {
				return false
			}
		}
		for detail := range all {
			if _, there := names[detail]; !there && (!isGiven(before, id, detail) || isGiven(less, id, detail) || isGiven(more, id, detail)) {
				return false
			}
		}
	}
	return reflect.DeepEqual(withoutNames(less), withoutNames(more))
}

// isGiven says whether some target gives a detail of a resource to an entry that is on it, and that
// uses the resource or is triggered by it. What each target gives is written down here once more,
// and what is not plain counts as given.
func isGiven(tree any, id, detail string) bool {
	root := mapOf(tree)
	kinds := mapOf(root["resources"])
	for _, one := range mapOf(root["targets"]) {
		target := mapOf(one)
		// provided is how the target provides a resource: by what it states for that, by what the
		// resource states, and by its default, in this order.
		provided := func(id string) string {
			for _, c := range []any{mapOf(target["composition"])[id], mapOf(kinds[id])["composition"], target["default_composition"]} {
				if c != nil {
					return textOf(c)
				}
			}
			return local
		}
		placed, states := target["entries"]
		for entry, e := range mapOf(root["entries"]) {
			if _, there := mapOf(placed)[entry]; states && !there {
				continue
			}
			gets := map[string]bool{}
			for _, item := range listOf(mapOf(e)["uses"]) {
				gets[usedID(item)] = true
			}
			for _, item := range listOf(mapOf(e)["triggers"]) {
				gets[textOf(mapOf(mapOf(item)["queue"])["from"])] = true
			}
			if !gets[id] {
				continue
			}
			isCloud := target["runtime"] == "fargate" || target["runtime"] == "aws"
			isManaged := isCloud || provided(id) == managed
			switch detail {
			case "endpoint", "access_key_id", "secret_access_key":
				if isManaged {
					continue // only Caravan's own engine has these
				}
			case "region":
				if isManaged && !isCloud && target["creds_passthrough"] == nil {
					continue // it is the bucket of whoever runs the compose file, and Caravan does not know its region
				}
			}
			return true
		}
	}
	return false
}

// withoutNames is a file with no "settings" of a resource, as it is compared.
func withoutNames(tree any) any {
	out := maps.Clone(mapOf(tree))
	if mapOf(out["resources"]) == nil {
		return inValue(tree)
	}
	resources := map[string]any{}
	for id, r := range mapOf(out["resources"]) {
		if one := maps.Clone(mapOf(r)); one != nil {
			delete(one, "settings")
			r = one
		}
		resources[id] = r
	}
	out["resources"] = resources
	return inValue(out)
}

// doubled returns each setting name that an entry gets from two sources, by a count that
// is made apart from the one under test. It takes every detail to be delivered.
func doubled(tree any) []string {
	root := mapOf(tree)
	resources, secrets := mapOf(root["resources"]), mapOf(root["secrets"])
	count := map[string]int{}
	for _, r := range resources {
		count[textOf(mapOf(r)["type"])]++
	}
	var out []string
	for entry, e := range mapOf(root["entries"]) {
		uses := map[string]bool{}
		for _, item := range listOf(mapOf(e)["uses"]) {
			uses[usedID(item)] = true
		}
		for _, item := range listOf(mapOf(e)["triggers"]) {
			uses[textOf(mapOf(mapOf(item)["queue"])["from"])] = true
		}
		from := map[string]int{}
		for id := range uses {
			if r := mapOf(resources[id]); r != nil {
				stated := map[string]string{}
				for detail, name := range mapOf(r["settings"]) {
					stated[detail] = textOf(name)
				}
				kind := textOf(r["type"])
				for _, n := range (naming.Resource{ID: id, Type: kind, Sole: count[kind] == 1, Stated: stated}).Names() {
					from[n.Setting]++
				}
			} else if s, there := secrets[id]; there {
				from[naming.Secret(id, textOf(mapOf(s)["name"]))]++
			}
		}
		for name, n := range from {
			if n > 1 && name != "" {
				out = append(out, "the entry "+entry+" gets "+name)
			}
		}
	}
	slices.Sort(out)
	return out
}

// refusedBy returns what the schema finds at the places that some edits write or take
// something from. It finds nothing there that it did not find before.
func refusedBy(t testing.TB, before, after any, edits []edit.Edit) []string {
	t.Helper()
	schema, err := structure.Definition()
	if err != nil {
		t.Fatal(err)
	}
	was := map[string]bool{}
	show := func(f structure.Failure) string {
		return strings.Join(withoutIndexes(strings.Split(f.Pointer, "/")), "/") + " " + f.Keyword + " " + f.Member
	}
	for _, f := range schema.Check(before) {
		was[show(f)] = true
	}
	var out []string
	for _, f := range schema.Check(after) {
		if !was[show(f)] && slices.ContainsFunc(edits, func(e edit.Edit) bool {
			holder, _ := split(e.Pointer)
			return f.Pointer == e.Pointer || f.Pointer == holder
		}) {
			out = append(out, show(f))
		}
	}
	return out
}

// refusedUntil has the offers that leave something for a finding that comes up then, by
// their row, with what the schema finds until that is followed too.
var refusedUntil = map[string]string{
	"secret-from": `"path" becomes "id" when "from" is "store"`,
}

// TestEachOffer follows each offer by itself. The row has nothing to say there any more,
// and the schema takes what is left at the place.
func TestEachOffer(t *testing.T) {
	offers, rows := 0, map[string]bool{}
	for _, file := range oldFiles(t) {
		before := checked(t, file.text)
		for i, f := range before.found {
			for k := range before.told[i].offers {
				offers, rows[f.row.id] = offers+1, true
				edits := before.edits(t, i, k)
				after := before.next(t, edits)
				if count(after.found, f) >= count(before.found, f) {
					t.Errorf("%s: offer %d of %s leaves %q", file.name, k, label(f), labels(after.found))
				}
				if refused := refusedBy(t, before.tree, after.tree, edits); len(refused) > 0 && refusedUntil[f.row.id] == "" {
					t.Errorf("%s: after offer %d of %s the schema refuses %q", file.name, k, label(f), refused)
				}
			}
		}
	}
	t.Logf("%d offers of %d rows", offers, len(rows))
	if offers < 300/oneIn || len(rows) < 40/oneIn {
		t.Error("too few to show anything")
	}
}

// TestReplay follows the first offer of each finding, and then the last one of each. What
// loads in the end breaks no rule that the advice did not speak of.
func TestReplay(t *testing.T) {
	loads, seen := 0, counts{}
	for _, file := range oldFiles(t) {
		for number := range 2 {
			wrong, whole, known := replayed(t, completed(t, file.text), number)
			seen.add(known)
			if whole {
				loads++
			}
			for _, w := range wrong {
				t.Errorf("%s, offer %d: %s", file.name, number, w)
			}
		}
	}
	t.Logf("%d migrations load\n%s", loads, seen)
	var missing []string
	for i, c := range classes {
		if seen[i] == 0 {
			missing = append(missing, c.why)
		}
	}
	if tooManyLack(len(missing), len(classes)) {
		t.Errorf("no file shows %q", missing)
	}
	if loads < 250/oneIn {
		t.Error("too few to show anything")
	}
}

// merged puts one file into another. Where both state something, the first one holds, and
// their lists become one.
func merged(a, b any) any {
	x, y := mapOf(a), mapOf(b)
	if x != nil && y != nil {
		out := map[string]any{}
		for key, value := range y {
			out[key] = value
		}
		for key, value := range x {
			if other, both := y[key]; both {
				value = merged(value, other)
			}
			out[key] = value
		}
		return out
	}
	if p, ok := a.([]any); ok {
		out := slices.Clone(p)
		for _, item := range listOf(b) {
			if !slices.ContainsFunc(out, func(other any) bool { return reflect.DeepEqual(item, other) }) {
				out = append(out, item)
			}
		}
		return out
	}
	return a
}

// TestReplayPairs puts every two cases into one file, each into the other, so that rows
// fire together in one entry, one resource or one target, and follows the advice.
// Which rows meet is not counted here: TestPairsOfRows has the account of that.
func TestReplayPairs(t *testing.T) {
	t.Parallel() // after the tests that measure
	type pair struct{ a, b string }
	var two [][2]int
	for i := range cases {
		for j := range cases {
			if i < j || pairsBothWays && i > j {
				two = append(two, [2]int{i, j})
			}
		}
	}
	together, files, loads, failed := map[pair]bool{}, 0, 0, 0
	for _, one := range someOf(two) {
		a, b, number := cases[one[0]], cases[one[1]], (one[0]+one[1])%2
		tree := merged(read(t, a.text).Tree, read(t, b.text).Tree)
		text := completed(t, textOfTree(t, tree))
		files++
		found := checked(t, text).found
		for _, f := range found {
			for _, g := range found {
				if f.row.id < g.row.id {
					together[pair{f.row.id, g.row.id}] = true
				}
			}
		}
		wrong, whole, _ := replayed(t, text, number)
		if whole {
			loads++
		}
		if len(wrong) > 0 {
			if failed++; failed < 60 {
				t.Errorf("%s + %s, offer %d: %s\n%s", a.name, b.name, number, strings.Join(wrong, "\n"), text)
			}
		}
	}
	t.Logf("%d files, %d pairs of rows, %d load, %d failed", files, len(together), loads, failed)
	if loads < 2500/oneIn || pairsBothWays && loads < 5000/oneIn {
		t.Error("too few to show anything")
	}
}

// TestReplayCanFail spoils the advice in the ways that the tests above are there to find.
func TestReplayCanFail(t *testing.T) {
	each := func(change func(f finding, o *offer)) func(step) {
		return func(s step) {
			for i := range s.told {
				for k := range s.told[i].offers {
					change(s.found[i], &s.told[i].offers[k])
				}
			}
		}
	}
	for _, c := range []struct {
		name, text string
		spoil      func(step)
		want       string
	}{
		{"an offer that corrects nothing", "{resources: {db: {type: cache, kind: redis}}}",
			each(func(_ finding, o *offer) { o.edits = []edit.Edit{set("/resources/db/type", "cache")} }), "stays"},
		{"a value that the schema refuses", "{resources: {db: {type: cache, kind: redis}}}",
			each(func(_ finding, o *offer) { o.edits[1] = set(o.edits[1].Pointer, "oracle") }), "the advice stood or wrote there"},
		{"an empty map that an offer writes", "{resources: {q: {type: queue}}, targets: {dev: {runtime: docker-compose, composition: {q: {kind: rabbitmq}}}}}",
			each(func(_ finding, o *offer) { o.edits = []edit.Edit{set("/targets/dev/composition/q", map[string]any{})} }), "left an override that states nothing"},
		{"a map that an offer empties", "{resources: {q: {type: queue}}, targets: {dev: {runtime: docker-compose, composition: {q: {kind: rabbitmq}}}}}",
			each(func(_ finding, o *offer) {
				o.edits = []edit.Edit{remove("/targets/dev/composition/q/kind")}
			}), "left an override that states nothing"},
		{"an empty text that an offer writes", "{entries: {api: {triggers: [{cron: {schedule: '* * * * *'}}]}}}",
			each(func(_ finding, o *offer) {
				o.edits = []edit.Edit{set("/entries/api/triggers/0/cron/path", "")}
			}), "left a kept key that holds nothing"},
		{"a change that nothing says", "{entries: {api: {uses: [db]}}, resources: {db: {type: cache, kind: redis}}}",
			each(func(_ finding, o *offer) { *o = o.and("", set("/entries/api/path", "a")) }), "which no finding says"},
		{"a key that has to go too", "{resources: {db: {type: cache, kind: redis}}}",
			each(func(_ finding, o *offer) { *o = o.and("", set("/resources/db/user", "a")) }), "comes up"},
		{"a name of nothing", "{entries: {api: {uses: [events]}}, seams: {Render: {uses: [events]}}, resources: {events: {type: stream}}, targets: {t: {runtime: docker-compose, entries: {api: container}}}}",
			each(func(f finding, o *offer) {
				if f.row.id == "wagon-uses" {
					*o = o.and(`add it to "uses" of the entry`, edit.Edit{Action: edit.Add, Pointer: "/entries/api/uses", Value: "gone"})
				}
			}), "unknown-reference"},
		{"a name that something else gives", `
entries: {api: {uses: [orders, hits]}}
resources: {orders: {type: db.sql, database: a}, old: {type: db.sql, database: b}, hits: {type: cache, settings: {url: DATABASE_URL}}}
`, func(s step) {
			for i, f := range s.found {
				s.told[i].offers = adviceOf(s.f, f.hit).offers // what the row offers by itself
			}
		}, "from two sources"},
		{"an offer that rests on another one", "{resources: {q: {type: queue, composition: by-id}}, targets: {dev: {runtime: docker-compose, default_composition: cloud-managed, composition: {q: {kind: rabbitmq}}}}}",
			func(s step) {
				for i, f := range s.found {
					s.told[i].offers = adviceOf(s.f, f.hit).offers
				}
			}, "differs from all at once"},
	} {
		if wrong, _, _ := replayed(t, completed(t, c.text), 0); len(wrong) > 0 {
			t.Errorf("%s: without the fault: %q", c.name, wrong)
		}
		if wrong, _, _ := replayed(t, completed(t, c.text), 0, c.spoil); !strings.Contains(strings.Join(wrong, "\n"), c.want) {
			t.Errorf("%s: the replay finds %q", c.name, wrong)
		}
	}
}

// besides says whether a finding of the rules is about the compose file or the source tree,
// which these files do not have. The language of an entry is known from its source.
func besides(d diag.Diagnostic) bool {
	return strings.HasPrefix(d.Code, "compose.") || strings.HasPrefix(d.Code, "source.") || d.Code == diag.DefinitionLanguageRequired.String()
}

// ruled returns the errors that the rules of the format find in a file that loads, by what
// the definition alone says.
func ruled(t testing.TB, tree any) []string {
	t.Helper()
	loaded, found := load.Definition("caravan.yaml", []byte(textOfTree(t, versioned(t, tree))))
	if len(found) > 0 {
		t.Fatalf("%s does not load:\n%s", textOfTree(t, tree), found.Text())
	}
	var out []string
	for _, d := range resolve.Check(loaded.Definition, resolve.Inputs{}, resolve.EveryTarget()).Diagnostics {
		if d.Severity == diag.SeverityError && !besides(d) {
			out = append(out, d.Code+" "+d.Pointer)
		}
	}
	return out
}

// completed adds what the old format asked of a definition and a small file may lack: the
// entries, wagons and resources that a target names where the file has none at all, and the
// region of a target in the cloud. So a file loads, and breaks no rule, if the advice for
// it is good.
func completed(t testing.TB, text string) string {
	t.Helper()
	tree := mapOf(read(t, text).Tree)
	for _, section := range []struct {
		name, in string
		member   map[string]any
	}{
		{"entries", "entries", map[string]any{}}, {"seams", "seams", map[string]any{}}, {"resources", "composition", map[string]any{"type": "queue"}},
	} {
		all := map[string]any{}
		for _, target := range mapOf(tree["targets"]) {
			for id := range mapOf(mapOf(target)[section.in]) {
				all[id] = section.member
			}
		}
		if _, there := tree[section.name]; !there && len(all) > 0 {
			tree[section.name] = all
		}
	}
	for _, t := range mapOf(tree["targets"]) {
		target := mapOf(t)
		if _, there := target["region"]; !there && target != nil && (inHand(target) || runtimeOf(target) == aws) {
			target["region"] = "eu-west-1"
		}
	}
	for key, value := range map[string]any{
		"name": "shop", "entries": map[string]any{"other": map[string]any{}},
		"targets": map[string]any{"other": map[string]any{"runtime": "docker-compose"}},
	} {
		if _, there := tree[key]; !there {
			tree[key] = value
		}
	}
	return textOfTree(t, tree)
}

// TestLeftOut leaves out one edit that a migration requires. The row still says so, and so
// does what reads the file once the version is there: the schema, or the rules after it.
func TestLeftOut(t *testing.T) {
	left, shared, by := 0, 0, map[string]map[string]bool{}
	for _, file := range oldFiles(t) {
		before := checked(t, completed(t, file.text))
		all, _ := before.atOnce(t, 0)
		if all.hasErrors() || len(loading(t, all.tree)) > 0 {
			continue
		}
		clean := ruled(t, all.tree)
		for i, f := range before.found {
			if f.diagnostic.Severity != diag.SeverityError || len(before.told[i].offers) == 0 {
				continue
			}
			without, _ := before.atOnce(t, 0, i)
			if reflect.DeepEqual(without.tree, all.tree) {
				shared++ // another finding asks for the same edit
				continue
			}
			left++
			if !slices.ContainsFunc(without.found, func(g finding) bool { return like(f, g) }) {
				t.Errorf("%s: without the edit of %s the row is silent", file.name, label(f))
			}
			layer := "nothing"
			if len(loading(t, without.tree)) > 0 {
				layer = "the schema"
			} else if slices.ContainsFunc(ruled(t, without.tree), func(line string) bool { return !slices.Contains(clean, line) }) {
				layer = "a rule"
			}
			if by[layer] == nil {
				by[layer] = map[string]bool{}
			}
			by[layer][f.row.id] = true
		}
	}
	t.Logf("%d edits left out, %d more asked for twice", left, shared)
	for _, layer := range sortedKeys(by) {
		t.Logf("seen by %s: %q", layer, sortedKeys(by[layer]))
	}
	if left < 200/oneIn {
		t.Error("too few to show anything")
	}
	if len(by["nothing"]) > 0 {
		t.Error("an edit that is required and that nothing asks for once the version is there")
	}
}

// TestNoticesAreOptional: a changed default asks for no edit. Without it the file loads all
// the same.
func TestNoticesAreOptional(t *testing.T) {
	seen := map[string]bool{}
	for _, file := range oldFiles(t) {
		before := checked(t, completed(t, file.text))
		var notices []int
		for i, f := range before.found {
			if f.diagnostic.Severity == diag.SeverityWarning {
				notices = append(notices, i)
			}
		}
		without, _ := before.atOnce(t, 0, notices...)
		all, _ := before.atOnce(t, 0)
		if len(notices) == 0 || without.hasErrors() || len(loading(t, all.tree)) > 0 {
			continue
		}
		if found := loading(t, without.tree); len(found) > 0 {
			t.Errorf("%s: %q", file.name, found)
		}
		for _, i := range notices {
			seen[before.found[i].row.id] = true
		}
	}
	t.Logf("%d rows: %q", len(seen), sortedKeys(seen))
	var missing []string
	of := 0
	for _, r := range table {
		if r.code != diag.FateDefaultChanged {
			continue
		}
		if of++; !seen[r.id] {
			missing = append(missing, r.id)
		}
	}
	if tooManyLack(len(missing), of) {
		t.Errorf("no file shows the rows %q", missing)
	}
}

// TestRealMigrations follows the advice for the two definitions that the old format was
// used with, and compares the end with their rewrites by hand.
func TestRealMigrations(t *testing.T) {
	const dir = "../resolve/testdata/"
	for _, name := range []string{"invoice-parse-bootstrap", "invoice-parse-two-seams"} {
		byHand, err := os.ReadFile(dir + "migrated/" + name + ".yaml")
		if err != nil {
			t.Fatal(err)
		}
		want := read(t, string(byHand)).Tree
		for _, from := range []string{"unversioned/", "unversioned/crlf/"} {
			old, err := os.ReadFile(dir + from + name + ".yaml")
			if err != nil {
				t.Fatal(err)
			}
			before := checked(t, string(old))
			for i, f := range before.found {
				if len(before.told[i].offers) != 1 {
					t.Errorf("%s: %s has %d offers: %s", name, label(f), len(before.told[i].offers), before.told[i].hint())
				}
			}
			after, _ := before.atOnce(t, 0)
			if len(after.found) > 0 {
				t.Errorf("%s: %q is left", name, labels(after.found))
			}
			for _, backwards := range []bool{false, true} {
				if by, ends := before.oneByOne(t, 0, backwards); !ends || !reflect.DeepEqual(by.tree, after.tree) {
					t.Errorf("%s, backwards %v: %q", name, backwards, changes("", by.tree, after.tree))
				}
			}
			// What no finding asks for: no local target can deliver the secret, so the rewrite
			// does not use it.
			done, fault := edit.Apply(versioned(t, after.tree), remove("/entries/processing/uses/3"))
			if fault != nil {
				t.Fatal(fault)
			}
			if !reflect.DeepEqual(done, want) {
				t.Errorf("%s%s differs from its rewrite at %q", from, name, changes("", done, want))
			}
			if _, found := load.Definition("caravan.yaml", []byte(textOfTree(t, done))); len(found) > 0 {
				t.Errorf("%s does not load:\n%s", name, found.Text())
			}
		}
	}
}

// inValue returns a tree with each number by its value, whatever its spelling: of two that
// are equal either may stay. The items of "uses" are compared as a set, since their order
// has no meaning: nothing reads it, and the rules refuse an item that is there twice.
func inValue(v any) any {
	switch v := v.(type) {
	case json.Number:
		if n, err := v.Float64(); err == nil {
			return n
		}
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = inValue(item)
		}
		return out
	case map[string]any:
		out := map[string]any{}
		for key, member := range v {
			out[key] = inValue(member)
			if items, isList := out[key].([]any); isList && key == "uses" {
				slices.SortFunc(items, func(a, b any) int { return strings.Compare(fmt.Sprint(a), fmt.Sprint(b)) })
			}
		}
		return out
	}
	return v
}
