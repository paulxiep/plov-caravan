package resolve

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/paulxiep/caravan/definition"
	"github.com/paulxiep/caravan/internal/bound"
	"github.com/paulxiep/caravan/internal/composefile"
	"github.com/paulxiep/caravan/internal/load"
)

// What a call may allocate and hold for each step it counts, and what it may take
// besides, whatever it is given. The shapes with short texts allocate up to 190 bytes,
// and 340 under the race detector, for a step and hold up to 60. See the log of
// TestCostFollowsTheSteps.
const (
	allocatedByStep = 400
	heldByStep      = 100
	besides         = 100_000
)

// costCase is one call of a shape.
type costCase struct {
	name string
	d    *definition.Definition
	in   Inputs
	// names counts what the tree of the case lists. It is nil where there is none.
	names *int
}

// costs are what a call takes for each step.
type costs struct{ allocated, held, names float64 }

func (c costs) max(d costs) costs {
	return costs{max(c.allocated, d.allocated), max(c.held, d.held), max(c.names, d.names)}
}

func (c costs) String() string {
	return fmt.Sprintf("for each step at most %.0f bytes allocated, %.0f held, %.2f names listed", c.allocated, c.held, c.names)
}

// bytesOf returns what a function allocates, and what its result holds.
func bytesOf[T any](do func() T) (allocated, held int) {
	var before, after, kept runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	made := do()
	runtime.ReadMemStats(&after)
	runtime.GC()
	runtime.ReadMemStats(&kept)
	runtime.KeepAlive(made)
	return int(after.TotalAlloc - before.TotalAlloc), int(kept.HeapAlloc) - int(before.HeapAlloc)
}

// costOf holds a call to its steps, and returns what it takes for each.
func costOf(t *testing.T, c costCase) costs {
	t.Helper()
	// The reader of the compose file has limits of its own.
	read := 0
	if c.in.Compose != nil {
		read, _ = bytesOf(func() *composefile.File {
			file, _, _ := composefile.Read(c.in.Compose.Name, c.in.Compose.Data)
			return file
		})
	}
	steps, allocated, held, listed := 0, math.MaxInt, math.MaxInt, 0
	// Something else can allocate meanwhile, so one that takes too much is tried again.
	for try := 0; try < 3 && (allocated > allocatedByStep*steps+besides || held > heldByStep*steps+besides); try++ {
		if c.names != nil {
			*c.names = 0
		}
		a, h := bytesOf(func() Result {
			call := newCheck(c.d, c.in, EveryTarget(), math.MaxInt)
			r := call.run(EveryTarget())
			steps = math.MaxInt - call.work.left
			return r
		})
		allocated, held = min(allocated, a-read), min(held, h)
		if c.names != nil {
			listed = *c.names
		}
	}
	runtime.KeepAlive(c)
	if allocated > allocatedByStep*steps+besides {
		t.Errorf("%s: %d bytes allocated for %d steps", c.name, allocated, steps)
	}
	if held > heldByStep*steps+besides {
		t.Errorf("%s: %d bytes held for %d steps", c.name, held, steps)
	}
	if listed > steps {
		t.Errorf("%s: %d names listed for %d steps", c.name, listed, steps)
	}
	if checkWithin(c.d, c.in, EveryTarget(), steps).Facts == nil {
		t.Errorf("%s: %d steps are not enough", c.name, steps)
	}
	tooLarge(t, checkWithin(c.d, c.in, EveryTarget(), steps-1))
	per := func(n int) float64 { return float64(max(n-besides, 0)) / float64(steps) }
	return costs{per(allocated), per(held), float64(listed) / float64(steps)}
}

// asLoaded returns a definition as a file gives it.
func asLoaded(t *testing.T, d *definition.Definition) *definition.Definition {
	t.Helper()
	data, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	got, found := load.Definition("caravan.json", data)
	if got.Definition == nil {
		t.Fatalf("the definition is refused before the rules: %.2000s", found.Text())
	}
	return got.Definition
}

// longTexts has each text of a definition that the schema lets be of any length, by its
// place, see unboundedTexts. The function gives everything that can have one a text of a
// length. With broken the text breaks a rule, where there is a rule that it can break.
var longTexts = map[string]func(d *definition.Definition, length int, broken bool){
	"/compose":    func(d *definition.Definition, n int, _ bool) { d.Compose = new(long("c", n)) },
	"/output_dir": func(d *definition.Definition, n int, _ bool) { d.OutputDir = new(long("o", n)) },
	"/entries/*/language": func(d *definition.Definition, n int, broken bool) {
		each(d.Entries, func(id string, e *definition.Entry) {
			if broken || id != "a" && id != "b" { // those have a wagon
				e.Language = new(long("l", n))
			}
		})
	},
	"/entries/*/path": func(d *definition.Definition, n int, _ bool) {
		each(d.Entries, func(id string, e *definition.Entry) { e.Path = new(id + long("p", n)) })
	},
	"/entries/*/triggers/-/cron/path": func(d *definition.Definition, n int, broken bool) {
		withCron(d, definition.CronTrigger{Path: "/" + long("p", n), Schedule: okOr(broken, "* * * * *", "@daily")})
	},
	"/entries/*/triggers/-/cron/schedule": func(d *definition.Definition, n int, broken bool) {
		withCron(d, definition.CronTrigger{Path: "/", Schedule: okOr(broken, strings.Repeat("0,", n/2)+"0 * * * *", long("s", n))})
	},
	"/entries/*/triggers/-/cron/timezone": func(d *definition.Definition, n int, _ bool) {
		withCron(d, definition.CronTrigger{Path: "/", Schedule: "* * * * *", Timezone: new(long("Z", n))})
	},
	"/seams/* as a key": func(d *definition.Definition, n int, _ bool) { longWagon(d, n) },
	"/seams/*/function_stage": func(d *definition.Definition, n int, broken bool) {
		each(d.Seams, func(id string, w *definition.Wagon) {
			if broken || id == "W" {
				w.FunctionStage = new(long("f", n))
			}
		})
	},
	"/seams/*/interface": func(d *definition.Definition, n int, _ bool) {
		each(d.Seams, func(_ string, w *definition.Wagon) { w.Interface = new(long("i", n)) })
	},
	"/resources/*/database": func(d *definition.Definition, n int, broken bool) {
		each(d.Resources, func(_ string, r *definition.Resource) {
			if broken || r.Type == definition.ResourceSQL {
				r.Database = new(long("d", n))
			}
		})
	},
	"/resources/*/extensions/-": func(d *definition.Definition, n int, broken bool) {
		each(d.Resources, func(_ string, r *definition.Resource) {
			if r.Type == definition.ResourceSQL {
				r.Extensions = []string{long("x", n), okOr(broken, "y", long("x", n))}
			}
		})
	},
	"/resources/*/retention": func(d *definition.Definition, n int, broken bool) {
		each(d.Resources, func(_ string, r *definition.Resource) {
			if broken || r.Type == definition.ResourceQueue {
				r.Retention = new(strings.Repeat("1", n) + "d")
			}
		})
	},
	"/resources/*/settings/* as a key": func(d *definition.Definition, n int, _ bool) {
		each(d.Resources, func(_ string, r *definition.Resource) { r.Settings = map[string]string{long("s", n): "S"} })
	},
	"/resources/*/version": func(d *definition.Definition, n int, broken bool) {
		each(d.Resources, func(_ string, r *definition.Resource) {
			if broken || r.Type == definition.ResourceSQL {
				r.Version = new(long("v", n))
			}
		})
	},
	"/secrets/*/id": func(d *definition.Definition, n int, broken bool) {
		each(d.Secrets, func(_ string, s *definition.Secret) {
			s.ID = new(long("i", n))
			if !broken {
				s.From = new(definition.SecretFromStore)
			}
		})
	},
	"/targets/*/region": func(d *definition.Definition, n int, _ bool) {
		each(d.Targets, func(_ string, t *definition.Target) { t.Region = new(long("r", n)) })
	},
	"/targets/*/backend/bucket": withBackend(func(b *definition.Backend, text string) { b.Bucket = text }),
	"/targets/*/backend/key":    withBackend(func(b *definition.Backend, text string) { b.Key = &text }),
	"/targets/*/backend/lock_table": withBackend(func(b *definition.Backend, text string) {
		b.LockTable = text
	}),
	"/targets/*/backend/region": withBackend(func(b *definition.Backend, text string) { b.Region = &text }),
	"/targets/*/seams/* as a key": func(d *definition.Definition, n int, broken bool) {
		if !broken { // a name that no wagon has breaks a rule
			longWagon(d, n)
			return
		}
		each(d.Targets, func(_ string, t *definition.Target) {
			if t.Seams == nil {
				t.Seams = map[string]definition.WagonPlacement{}
			}
			t.Seams[long("X", n)] = definition.WagonContainer
		})
	},
}

// longWagon gives the wagon W a long name, also on the targets that place it.
func longWagon(d *definition.Definition, length int) {
	name := long("W", length)
	d.Seams[name] = d.Seams["W"]
	delete(d.Seams, "W")
	each(d.Targets, func(_ string, t *definition.Target) {
		if place, ok := t.Seams["W"]; ok {
			t.Seams[name] = place
			delete(t.Seams, "W")
		}
	})
}

func long(first string, length int) string { return first + strings.Repeat("a", length-1) }

func okOr(broken bool, good, bad string) string {
	if broken {
		return bad
	}
	return good
}

// each changes every member of a map.
func each[V any](m map[string]V, change func(string, *V)) {
	for id, v := range m {
		change(id, &v)
		m[id] = v
	}
}

func withCron(d *definition.Definition, cron definition.CronTrigger) {
	each(d.Entries, func(_ string, e *definition.Entry) {
		e.Triggers = append(e.Triggers, definition.Trigger{Cron: &cron})
	})
}

// withBackend gives each target a backend, which asks for a region.
func withBackend(set func(*definition.Backend, string)) func(*definition.Definition, int, bool) {
	return func(d *definition.Definition, n int, broken bool) {
		each(d.Targets, func(_ string, t *definition.Target) {
			t.Backend = &definition.Backend{Bucket: "b", LockTable: "l"}
			set(t.Backend, long("b", n))
			if t.Region = nil; !broken {
				t.Region = new("r")
			}
		})
	}
}

// unboundedTexts returns the places of the schema whose text can have any length.
func unboundedTexts(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "schema", "definition.json"))
	if err != nil {
		t.Fatal(err)
	}
	var schema map[string]any
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatal(err)
	}
	class := regexp.MustCompile(`\[(\\.|[^\]\\])*\]`)
	unbounded := func(pattern string) bool {
		rest := class.ReplaceAllString(pattern, "x")
		return !strings.HasPrefix(rest, "^") || !strings.HasSuffix(rest, "$") || strings.ContainsAny(rest, "*+") || strings.Contains(rest, ",}")
	}
	found := map[string]bool{}
	var walk func(at string, s map[string]any, limited bool)
	walk = func(at string, s map[string]any, limited bool) {
		for _, key := range []string{"maxLength", "enum", "const"} {
			limited = limited || s[key] != nil
		}
		if ref, ok := s["$ref"].(string); ok {
			walk(at, schema["$defs"].(map[string]any)[strings.TrimPrefix(ref, "#/$defs/")].(map[string]any), limited)
		}
		if pattern, _ := s["pattern"].(string); s["type"] == "string" && !limited && unbounded(pattern) {
			found[at] = true
		}
		if forms, ok := s["oneOf"].([]any); ok {
			for _, form := range forms {
				walk(at, form.(map[string]any), limited)
			}
		}
		if items, ok := s["items"].(map[string]any); ok {
			walk(at+"/-", items, false)
		}
		if members, ok := s["properties"].(map[string]any); ok {
			for name, member := range members {
				walk(at+"/"+name, member.(map[string]any), false)
			}
		}
		if members, ok := s["patternProperties"].(map[string]any); ok {
			for pattern, member := range members {
				if unbounded(pattern) {
					found[at+"/* as a key"] = true
				}
				walk(at+"/*", member.(map[string]any), false)
			}
		}
	}
	walk("", schema, false)
	return slices.Sorted(maps.Keys(found))
}

// growing are the ways in which a definition gets more things: as many as are given.
// With broken each of them breaks a rule as well.
var growing = map[string]func(d *definition.Definition, n int, broken bool){
	"targets": func(d *definition.Definition, n int, broken bool) {
		for i := range n {
			d.Targets[fmt.Sprintf("t%d", i)] = someTarget(broken)
		}
	},
	"entries": func(d *definition.Definition, n int, broken bool) {
		for i := range n {
			e := definition.Entry{Language: new("go")}
			if broken {
				e.Uses = []definition.Use{{ID: "no"}}
			}
			d.Entries[fmt.Sprintf("e%d", i)] = e
		}
		w := d.Seams["W"]
		w.Callers = nil // every entry
		d.Seams["W"] = w
	},
	"wagons": func(d *definition.Definition, n int, broken bool) {
		for i := range n {
			w := someWagon()
			w.ServiceName = new(fmt.Sprintf("w%d", i))
			d.Seams[fmt.Sprintf("V%d", i)] = w
			if !broken {
				d.Targets["t"].Seams[fmt.Sprintf("V%d", i)] = definition.WagonContainer
			}
		}
	},
	"triggers": func(d *definition.Definition, n int, broken bool) {
		e := d.Entries["a"]
		for i := range n {
			id := "q"
			if !broken { // two triggers of one queue break a rule
				id = fmt.Sprintf("q%d", i)
				d.Resources[id] = definition.Resource{Type: definition.ResourceQueue}
			}
			e.Triggers = append(e.Triggers, definition.Trigger{Queue: &definition.QueueTrigger{From: id}})
		}
		d.Entries["a"] = e
	},
}

func someWagon() definition.Wagon {
	return definition.Wagon{Provider: new("a"), Callers: []string{"b"}, Interface: new("i")}
}

// someTarget returns a target on which the wagon W runs apart, or in the process of its
// callers, which have other code.
func someTarget(broken bool) definition.Target {
	t := definition.Target{Runtime: definition.RuntimeDockerCompose, Seams: map[string]definition.WagonPlacement{}}
	if !broken {
		t.Seams["W"] = definition.WagonContainer
	}
	return t
}

// someDefinition has one or two things of each kind. It breaks no rule, or a few.
func someDefinition(broken bool) *definition.Definition {
	d := &definition.Definition{
		Caravan: definition.Version01, Name: "shop",
		Entries: map[string]definition.Entry{
			"a": {Path: new("x"), Language: new("go")},
			"b": {Path: new("y"), Language: new("go")},
		},
		Seams:     map[string]definition.Wagon{"W": someWagon()},
		Resources: map[string]definition.Resource{"r": {Type: definition.ResourceSQL}, "q": {Type: definition.ResourceQueue}},
		Secrets:   map[string]definition.Secret{"s": {}},
		Targets:   map[string]definition.Target{"t": someTarget(broken)},
	}
	w := d.Seams["W"]
	w.ServiceName = new("w")
	d.Seams["W"] = w
	if !broken { // here a stage of a function acts
		d.Targets["cloud"] = definition.Target{Runtime: definition.RuntimeAWS, Region: new("r"), Seams: map[string]definition.WagonPlacement{"W": definition.WagonFunction}}
	}
	return d
}

// listedTree is a tree that is made of listings alone.
type listedTree struct {
	directories map[string][]fs.DirEntry
	names       *int
}

func (l listedTree) Open(name string) (fs.File, error) {
	return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
}

func (l listedTree) ReadDir(name string) ([]fs.DirEntry, error) {
	entries, ok := l.directories[name]
	if !ok {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrNotExist}
	}
	*l.names += len(entries)
	return entries, nil
}

// countedTree is a tree that counts the names it lists.
type countedTree struct {
	fs.FS
	names *int
}

func (c countedTree) ReadDir(name string) ([]fs.DirEntry, error) {
	entries, err := fs.ReadDir(c.FS, name)
	*c.names += len(entries)
	return entries, err
}

// directory returns the entry of a directory in the listing of its parent.
func directory(name string) fs.DirEntry {
	info, _ := fstest.MapFS{name: {Mode: fs.ModeDir}}.Stat(name)
	return fs.FileInfoToDirEntry(info)
}

// besideOthers is a definition whose entries have directories in one directory, with
// others beside them.
func besideOthers(t *testing.T, entries, others int, there bool) costCase {
	names := new(int)
	tree := listedTree{map[string][]fs.DirEntry{".": {directory("services")}}, names}
	d := someDefinition(false)
	d.Entries = map[string]definition.Entry{"a": {Language: new("go")}, "b": {Path: new("services"), Language: new("go")}}
	for i := range entries {
		id := fmt.Sprintf("s%d", i)
		d.Entries[id] = definition.Entry{Path: new("services/" + id), Language: new("go")}
		if there {
			tree.directories["services"] = append(tree.directories["services"], directory(id))
			tree.directories["services/"+id] = nil
		}
	}
	for i := range others {
		tree.directories["services"] = append(tree.directories["services"], directory(fmt.Sprintf("o%d", i)))
	}
	d = asLoaded(t, d)
	return costCase{d: d, in: Inputs{Compose: composeFor(d), Source: tree}, names: names}
}

// farDown is a definition whose entries have directories far down in the tree, below one
// that they share.
func farDown(t *testing.T, entries, depth int) costCase {
	names := new(int)
	tree := listedTree{map[string][]fs.DirEntry{}, names}
	at := "."
	for range depth {
		tree.directories[at] = []fs.DirEntry{directory("d")}
		if at == "." {
			at = "d"
		} else {
			at += "/d"
		}
	}
	d := someDefinition(false)
	for i := range entries {
		id := fmt.Sprintf("s%d", i)
		d.Entries[id] = definition.Entry{Path: new(at + "/" + id), Language: new("go")}
		tree.directories[at] = append(tree.directories[at], directory(id))
		tree.directories[at+"/"+id] = nil
	}
	d = asLoaded(t, d)
	return costCase{d: d, in: Inputs{Compose: composeFor(d), Source: tree}, names: names}
}

// costShapes are ways in which a call can take much, each at three sizes.
func costShapes(t *testing.T) map[string][3]func() costCase {
	shapes := map[string][3]func() costCase{}
	add := func(name string, sizes [3][2]int, make func(a, b int) costCase) {
		var out [3]func() costCase
		for i, size := range sizes {
			out[i] = func() costCase {
				c := make(size[0], size[1])
				c.name = fmt.Sprintf("%s, %v", name, size)
				return c
			}
		}
		shapes[name] = out
	}
	composed := func(d *definition.Definition) costCase {
		d = asLoaded(t, d)
		return costCase{d: d, in: Inputs{Compose: composeFor(d)}}
	}
	fromText := func(text, compose string) costCase {
		return costCase{d: loaded(t, head+text), in: inputCase{compose: compose}.inputs()}
	}
	targets := func(n int, more string) string {
		var b strings.Builder
		b.WriteString("targets:\n")
		for i := range n {
			fmt.Fprintf(&b, "  t%d: {runtime: docker-compose%s}\n", i, more)
		}
		return b.String()
	}

	for place, set := range longTexts {
		for dimension, grow := range growing {
			for _, broken := range []bool{false, true} {
				name := "long " + place + ", more " + dimension + okOr(broken, "", ", rules broken")
				add(name, [3][2]int{{1000, 10}, {3000, 20}, {10_000, 30}}, func(length, n int) costCase {
					d := someDefinition(broken)
					grow(d, n, broken)
					set(d, length, broken)
					c := composed(d)
					if broken { // no path is there
						c.names = new(int)
						c.in.Source = listedTree{map[string][]fs.DirEntry{".": nil}, c.names}
					}
					return c
				})
			}
		}
	}

	for dimension, grow := range growing {
		for _, broken := range []bool{false, true} {
			add("short texts, more "+dimension+okOr(broken, "", ", rules broken"), [3][2]int{{0, 100}, {0, 1000}, {0, 3000}}, func(_, n int) costCase {
				d := someDefinition(broken)
				grow(d, n, broken)
				return composed(d)
			})
		}
	}

	add("a long name of a service", [3][2]int{{1000, 10}, {30_000, 60}, {300_000, 200}}, func(length, n int) costCase {
		return fromText("entries: {a: {}}\n"+targets(n, ""), "services:\n  ? "+long("s", length)+"\n  : {image: x}\n")
	})

	for _, there := range []bool{true, false} {
		add(fmt.Sprintf("entries beside other directories, there: %t", there), [3][2]int{{10, 1000}, {300, 300}, {1500, 3000}}, func(n, others int) costCase {
			return besideOthers(t, n, others, there)
		})
	}
	add("entries far down", [3][2]int{{10, 50}, {50, 300}, {100, 1000}}, func(n, depth int) costCase { return farDown(t, n, depth) })
	add("entries beside each other on a disk", [3][2]int{{100, 0}, {400, 0}, {1600, 0}}, func(n, _ int) costCase {
		root, names := t.TempDir(), new(int)
		var text strings.Builder
		text.WriteString(local + "entries:\n")
		for i := range n {
			if err := os.MkdirAll(filepath.Join(root, "services", fmt.Sprintf("s%d", i)), 0o755); err != nil {
				t.Fatal(err)
			}
			fmt.Fprintf(&text, "  s%d: {path: services/s%d}\n", i, i)
		}
		d := loaded(t, head+text.String())
		return costCase{d: d, in: Inputs{Compose: composeFor(d), Source: countedTree{os.DirFS(root), names}}, names: names}
	})

	add("a wagon with a long name that no target mentions", [3][2]int{{100, 100}, {100_000, 100}, {100_000, 400}}, func(length, n int) costCase {
		return fromText("entries: {a: {path: x}, b: {path: y}}\nseams:\n  ? "+long("W", length)+"\n  : {provider: a, callers: [b], interface: i, service_name: w}\n"+targets(n, ""),
			"services: {a: {image: x}, b: {image: x}}")
	})

	for shape, port := range portShapes {
		for _, trigger := range []string{"{port: 80}", "{port: 9}", "{}"} {
			add("ports, "+shape+", "+trigger, [3][2]int{{1, 1000}, {100, 1000}, {400, 4000}}, func(triggers, ports int) costCase {
				d, in := manyPorts(t, trigger, triggers, port, ports)
				return costCase{d: d, in: in}
			})
		}
	}

	add("ten ports to choose from", [3][2]int{{10, 10}, {50, 50}, {100, 200}}, func(triggers, n int) costCase {
		return fromText("entries: {a: {triggers: ["+strings.Repeat("{http: {port: 9}},", triggers)+"]}}\n"+targets(n, ""), "services: {a: {image: x, expose: ['81-90']}}")
	})
	add("ten names to choose from", [3][2]int{{1, 10}, {1, 1000}, {10, 1000}}, func(keys, n int) costCase {
		var entries, unknown strings.Builder
		for i := range 10 {
			fmt.Fprintf(&entries, "%s%d: {},", long("e", 60), i)
		}
		for i := range keys {
			fmt.Fprintf(&unknown, "z%d: external,", i)
		}
		d := loaded(t, head+"entries: {"+entries.String()+"}\n"+targets(n, ", entries: {"+unknown.String()+"}"))
		return costCase{d: d, in: Inputs{Compose: composeFor(d)}}
	})
	resultShapes(add, targets)
	return shapes
}

// resultShapes are definitions with much in what their targets get.
func resultShapes(add func(string, [3][2]int, func(a, b int) costCase), targets func(int, string) string) {
	// some writes n members of a map, or items of a list, each from its number.
	some := func(n int, format string) string {
		var b strings.Builder
		for i := range n {
			b.WriteString(strings.ReplaceAll(format, "#", fmt.Sprint(i)) + ", ")
		}
		return b.String()
	}
	of := func(text string) costCase {
		d, _ := load.Definition("caravan.yaml", []byte(head+text))
		return costCase{d: d.Definition, in: Inputs{Compose: composeFor(d.Definition)}}
	}
	add("units with many settings", [3][2]int{{10, 5}, {30, 20}, {60, 60}}, func(n, uses int) costCase {
		return of("entries: {" + some(n, "e#: {uses: ["+some(uses, "q#_, d#_, b#_, s#_")+"]}") + "}\nresources: {" + some(uses, "q#_: {type: queue}, d#_: {type: db.sql}, b#_: {type: bucket}") +
			"}\nsecrets: {" + some(uses, "s#_: {}") + "}\n" + targets(5, ""))
	})
	add("units whose settings have one name", [3][2]int{{10, 5}, {30, 20}, {60, 60}}, func(n, uses int) costCase {
		return of("entries: {" + some(n, "e#: {uses: ["+some(uses, "s#_")+"]}") + "}\nsecrets: {" + some(uses, "s#_: {name: KEY}") + "}\n" + targets(5, ""))
	})
	for _, placed := range []string{"inproc", "external"} {
		for _, callers := range []string{"", "callers: [e0], "} {
			add("wagons placed "+placed+", "+callers, [3][2]int{{10, 5}, {30, 20}, {60, 60}}, func(n, wagons int) costCase {
				return of("entries: {" + some(n, "e#: {path: p, language: go}") + "}\nseams: {" + some(wagons, "W#: {"+callers+"provider: e1}") + "}\n" + targets(5, ", seams: {"+some(wagons, "W#: "+placed)+"}"))
			})
		}
	}
	add("wagons with the same words", [3][2]int{{10, 1}, {30, 4}, {100, 10}}, func(n, letters int) costCase {
		var wagons strings.Builder
		for i := range 1 << letters {
			name := "X"
			for bit := range letters {
				name += string([]byte{"bB"[i>>bit&1]})
			}
			fmt.Fprintf(&wagons, "%s: {provider: e0}, ", name)
		}
		return of("entries: {" + some(n, "e#: {path: p}") + "}\nseams: {" + wagons.String() + "}\n" + targets(1, ""))
	})
	add("local buckets with one name", [3][2]int{{1, 10}, {5, 50}, {8, 200}}, func(signs, n int) costCase {
		var buckets strings.Builder
		for i := range 1 << signs {
			name := "b"
			for bit := range signs {
				name += string([]byte{"-_"[i>>bit&1]})
			}
			fmt.Fprintf(&buckets, "%s: {type: bucket}, ", name)
		}
		return of("entries: {e: {}}\nresources: {" + buckets.String() + "}\n" + targets(n, ""))
	})
}

// The steps that a call counts say what it takes, whatever it is given: what it
// allocates, what its result holds and what it asks of the file system. So no rule has a
// cost that its steps do not show, such as the length of a text.
func TestCostFollowsTheSteps(t *testing.T) {
	shapes := costShapes(t)
	most := costs{}
	for _, name := range slices.Sorted(maps.Keys(shapes)) {
		of := costs{}
		for _, size := range shapes[name] {
			of = of.max(costOf(t, size()))
		}
		if testing.Verbose() {
			t.Logf("%s: %v", name, of)
		}
		most = most.max(of)
	}
	t.Logf("%d shapes: %v", len(shapes), most)
}

// Every text that the schema sets no limit is among the shapes.
func TestLongTextsAreThoseOfTheSchema(t *testing.T) {
	want := unboundedTexts(t)
	if got := slices.Sorted(maps.Keys(longTexts)); !slices.Equal(got, want) {
		t.Errorf("the shapes have\n%s\nand the schema has\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// A call that meets one very long text many times is given up before it takes much.
func TestVeryLongName(t *testing.T) {
	var targets strings.Builder
	for i := range 1000 {
		fmt.Fprintf(&targets, "  t%d: {runtime: docker-compose}\n", i)
	}
	d := loaded(t, head+"entries: {a: {path: x}, b: {path: y}}\nseams:\n  ? "+long("W", 1_000_000)+
		"\n  : {provider: a, callers: [b], interface: i, service_name: w}\ntargets:\n"+targets.String())
	in := Inputs{Compose: composeFor(d)}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	r := Check(d, in, EveryTarget())
	runtime.ReadMemStats(&after)
	tooLarge(t, r)
	if n := after.TotalAlloc - before.TotalAlloc; n > 200_000_000 {
		t.Errorf("%d bytes allocated", n)
	}
}

// As many faults as a text can hold are told, also where each has a fix.
func TestFaultsWithAFixInEveryValue(t *testing.T) {
	d := large(1, 1)
	var uses []definition.Use
	for i := range 90_000 {
		uses = append(uses, definition.Use{ID: fmt.Sprintf("x%d", i)})
	}
	d.Entries["e0"] = definition.Entry{Uses: uses}
	d.Resources = map[string]definition.Resource{"r": {Type: definition.ResourceQueue}}
	if r := every(t, d); len(r.Findings) != 90_000 || len(r.Findings[0].Fixes) != 1 || len(r.Diagnostics) != bound.Most {
		t.Errorf("got %d findings and %d diagnostics", len(r.Findings), len(r.Diagnostics))
	}
}

// A look costs one step while no text is longer than an id may be, and grows with the
// longest text from there on.
func TestStepsOfAText(t *testing.T) {
	for length, want := range map[int]int{0: 1, 1: 1, 63: 1, 64: 1, 65: 2, 128: 2, 129: 3, 1_000_000: 15_625} {
		w := work{left: 10 * want}
		w.carries(length)
		w.carries(1) // a shorter one changes nothing
		if !w.take(3) || w.left != 7*want || !w.take(7) || w.left != 0 || w.exhausted() || w.take(1) || !w.exhausted() {
			t.Errorf("a text of %d bytes: a look costs other than %d steps: %+v", length, want, w)
		}
	}
	w := work{left: math.MaxInt}
	w.carries(1_000_000)
	if w.take(math.MaxInt/2) || !w.exhausted() || w.take(0) {
		t.Error("more looks than can be counted are allowed")
	}
}

// Each directory is listed once for all entries, and none once the work has run out.
func TestEachDirectoryIsListedOnce(t *testing.T) {
	files := fstest.MapFS{"services/a/go.mod": {}, "services/b/package.json": {}, "services/b/tsconfig.json": {}, "other/c/Cargo.toml": {}}
	d := loaded(t, head+local+"entries: {a: {path: services/a}, b: {path: services/b}, c: {path: other/c}, d: {path: services}, e: {path: services/no}, f: {path: .}}\n")
	rec := &noting{files: files}
	f := deriveFacts(d, rec, &work{left: maxWork})
	if want := []string{"open .", "open services", "open services/a", "open services/b", "open other", "open other/c"}; !slices.Equal(rec.made, want) {
		t.Errorf("operations %q, want %q", rec.made, want)
	}
	for id, want := range map[string]string{"a": "go", "b": "typescript", "c": "rust", "d": "", "e": ""} {
		if got, _ := f.entries[id].Language.Get(); got != want {
			t.Errorf("%s: %q, want %q", id, got, want)
		}
	}
	rec = &noting{files: files}
	w := &work{}
	deriveFacts(d, rec, w)
	w.out = true
	if _, err := fs.ReadDir(listingsOf(rec, w).wayTo("services"), "."); err == nil || rec.made != nil {
		t.Errorf("with no work left: %q", rec.made)
	}
}
