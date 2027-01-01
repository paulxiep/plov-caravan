package resolve

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"math"
	"math/rand/v2"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/definition"
	"github.com/paulxiep/caravan/internal/load"
	"github.com/paulxiep/caravan/internal/measure"
)

// encodedExtent is what a value comes to by the JSON that encoding/json makes of it. It is
// counted on the tokens, so that two keys that come out equal are still two.
func encodedExtent(t *testing.T, v any) extent {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	of := extent{written: len(data)}
	dec := json.NewDecoder(strings.NewReader(string(data)))
	next := func() json.Token {
		token, err := dec.Token()
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	var walk func(pointer int)
	walk = func(pointer int) {
		of.values++
		of.pointers += pointer
		switch next() {
		case json.Delim('{'):
			for dec.More() {
				key := next().(string)
				walk(pointer + len("/"+strings.ReplaceAll(strings.ReplaceAll(key, "~", "~0"), "/", "~1")))
			}
			next()
		case json.Delim('['):
			for i := 0; dec.More(); i++ {
				walk(pointer + len("/"+strconv.Itoa(i)))
			}
			next()
		}
	}
	walk(0)
	return of
}

// unlimited is more than any definition of a test comes to.
var unlimited = extent{math.MaxInt / 2, math.MaxInt / 2, math.MaxInt / 2}

func sameExtent(t *testing.T, name string, d *definition.Definition) extent {
	t.Helper()
	size, want := sizeOf(d, unlimited, &work{left: math.MaxInt}), encodedExtent(t, d)
	if size.over || size.of != want {
		t.Errorf("%s: counted %+v, over %t, and it comes to %+v", name, size.of, size.over, want)
	}
	return want
}

// definitionsOf returns every file below a folder of the fixtures that is a definition.
func definitionsOf(t *testing.T) map[string]*definition.Definition {
	t.Helper()
	out := map[string]*definition.Definition{}
	root := os.DirFS(filepath.Join("..", "..", "testdata"))
	for _, dir := range []string{"definition", "load"} {
		err := fs.WalkDir(root, dir, func(name string, e fs.DirEntry, err error) error {
			if err != nil || e.IsDir() || path.Ext(name) != ".json" && path.Ext(name) != ".yaml" {
				return err
			}
			data, err := fs.ReadFile(root, name)
			if err != nil {
				return err
			}
			if got, _ := load.Definition(name, data); got.Definition != nil {
				out[name] = got.Definition
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return out
}

// What is counted of a definition is what encoding/json writes for it: for every
// definition among the fixtures, and with each kind of text in it.
func TestSizeOfTheFixtures(t *testing.T) {
	all := definitionsOf(t)
	for name, d := range all {
		of := sameExtent(t, name, d)
		if size := sizeOf(d, largest, &work{left: maxWork}); size.over || size.of != of {
			t.Errorf("%s: within the limits of a call: %+v", name, size)
		}
	}
	t.Logf("%d definitions", len(all))
	if len(all) < 150 {
		t.Error("too few")
	}
}

// The parts of the texts of made definitions: what JSON writes as it is, what it escapes,
// what a pointer escapes, and bytes that are no character.
var textParts = []string{
	"", "a", "W", "0", " ", "é", "€", "😀", "\u2028", "\u2029", "\ufffd", "<", ">", "&", "'", `"`, `\`, "/", "~", "~1",
	"\b", "\f", "\n", "\r", "\t", "\v", "\x00", "\x1f", "\x7f", "\xff", "\xe2", "\xe2\x80", "\xed\xa0\x80", "\xc0\xaf",
}

// fill gives a value anything that its type can hold, sensible or not.
func fill(v reflect.Value, r *rand.Rand) {
	switch v.Kind() {
	case reflect.String:
		var b strings.Builder
		for range r.IntN(4) {
			b.WriteString(textParts[r.IntN(len(textParts))])
		}
		v.SetString(b.String())
	case reflect.Bool:
		v.SetBool(r.IntN(2) == 0)
	case reflect.Int:
		v.SetInt([]int64{0, 1, -1, 9, 10, 65535, 1_000_000_000, math.MaxInt64, math.MinInt64}[r.IntN(9)])
	case reflect.Pointer:
		if r.IntN(3) > 0 {
			v.Set(reflect.New(v.Type().Elem()))
			fill(v.Elem(), r)
		}
	case reflect.Slice:
		if n := r.IntN(15) - 1; n >= 0 {
			v.Set(reflect.MakeSlice(v.Type(), n, n))
			for i := range n {
				fill(v.Index(i), r)
			}
		}
	case reflect.Map:
		if n := r.IntN(5) - 1; n >= 0 {
			v.Set(reflect.MakeMap(v.Type()))
			for range n {
				key, value := reflect.New(v.Type().Key()).Elem(), reflect.New(v.Type().Elem()).Elem()
				fill(key, r)
				fill(value, r)
				v.SetMapIndex(key, value)
			}
		}
	case reflect.Struct:
		for i := range v.NumField() {
			if v.Type().Field(i).Tag.Get("json") != "-" {
				fill(v.Field(i), r)
			}
		}
	default:
		panic("a definition has a member of the kind " + v.Kind().String())
	}
}

// The same for definitions that hold anything the types can: each form of a union, both
// at once and neither, members that are left out, empty and nil lists and maps.
func TestSizeOfMadeDefinitions(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	uses, overrides := map[[2]bool]int{}, map[[2]bool]int{}
	for i := range 3000 {
		d := &definition.Definition{}
		fill(reflect.ValueOf(d).Elem(), r)
		sameExtent(t, fmt.Sprintf("definition %d", i), d)
		if t.Failed() {
			return
		}
		for _, e := range d.Entries {
			for _, u := range e.Uses {
				uses[[2]bool{u.ID != "", u.Grant != nil}]++
			}
		}
		for _, target := range d.Targets {
			for _, o := range target.Composition {
				overrides[[2]bool{o.Composition != "", o.Detail != nil}]++
			}
		}
	}
	if len(uses) != 4 || len(overrides) != 4 {
		t.Errorf("not every form is there: %v, %v", uses, overrides)
	}
	sameExtent(t, "nothing", &definition.Definition{})
	sameExtent(t, "empty maps", &definition.Definition{Entries: map[string]definition.Entry{}, Seams: map[string]definition.Wagon{}, Targets: map[string]definition.Target{}})
}

// A type that writes itself has the form the walk knows.
func TestTypesThatWriteThemselves(t *testing.T) {
	var got []string
	for typ := range membersOf {
		if typ.Implements(reflect.TypeFor[json.Marshaler]()) {
			got = append(got, typ.Name())
		}
	}
	slices.Sort(got)
	if want := []string{"CompositionOverride", "Trigger", "Use"}; !slices.Equal(got, want) {
		t.Errorf("the types %q write themselves, and known are %q", got, want)
	}
}

// No number that the schema takes has more digits than 1e9 has as the types write it, so
// no number grows by more than seven bytes.
func TestNumbersOfTheSchema(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "schema", "definition.json"))
	if err != nil {
		t.Fatal(err)
	}
	var schema any
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatal(err)
	}
	numbers := 0
	var walk func(v any)
	walk = func(v any) {
		switch v := v.(type) {
		case []any:
			for _, item := range v {
				walk(item)
			}
		case map[string]any:
			if v["type"] == "integer" || v["type"] == "number" {
				numbers++
				least, _ := v["minimum"].(float64)
				most, stated := v["maximum"].(float64)
				if v["type"] != "integer" || least < 0 || !stated || digits(int64(most)) > len("1000000000") {
					t.Errorf("a number of the schema can be longer: %v", v)
				}
			}
			for _, member := range v {
				walk(member)
			}
		}
	}
	walk(schema)
	if numbers < 4 {
		t.Errorf("only %d numbers", numbers)
	}
	if room := largest.written - measure.MaxWritten; room < measure.MaxValues*(len("1000000000")-len("1e9")) {
		t.Errorf("there is room for %d bytes more than a text may come to", room)
	}
}

// A file that comes to the very most that is read is within the limits, also where it has
// as many numbers as it can that the types write longer than the file does.
func TestSizeOfFilesAtTheLimit(t *testing.T) {
	const uses = 100
	build := func(numbers, first int) string {
		var b strings.Builder
		b.WriteString(head + "compose: " + strings.Repeat("c", first) + "\ntargets: {t: {runtime: docker-compose}}\nresources:\n  q: {type: queue}\n")
		for i := range numbers {
			fmt.Fprintf(&b, "  q%d: {type: queue, max_message_bytes: 1e9}\n", i)
		}
		b.WriteString("entries:\n  e: {triggers: [{cron: {schedule: daily, path: &long \"/" + strings.Repeat("<p", 9_000) + "\"}}]}\n")
		for i := range uses {
			fmt.Fprintf(&b, "  e%d: {triggers: [{cron: {schedule: daily, path: *long}}]}\n", i)
		}
		return b.String()
	}
	for _, numbers := range []int{0, 1, 33_000} {
		read, found := load.Read("caravan.yaml", []byte(build(numbers, 1)))
		if len(found) > 0 {
			t.Fatal(found)
		}
		pad := 1 + measure.MaxWritten - encodedExtent(t, read.Tree).written
		if _, found := load.Read("caravan.yaml", []byte(build(numbers, pad+1))); len(found) != 1 {
			t.Errorf("%d numbers: a byte more is read", numbers)
		}
		d := loaded(t, build(numbers, pad))
		of := sameExtent(t, fmt.Sprintf("%d numbers", numbers), d)
		if want := measure.MaxWritten + 7*numbers; of.written != want {
			t.Errorf("%d numbers: it comes to %d bytes, want %d", numbers, of.written, want)
		}
		if size := sizeOf(d, largest, &work{left: maxWork}); size.over || size.work.exhausted() {
			t.Errorf("%d numbers: it is past a limit", numbers)
		}
	}
}

// encodings counts how often a whole definition is written out during a test.
func encodings(t *testing.T) *int {
	t.Helper()
	n, was := new(int), digestOf
	t.Cleanup(func() { digestOf = was })
	digestOf = func(d *definition.Definition) (string, error) {
		*n++
		return was(d)
	}
	return n
}

// refused holds a call to the one finding of a definition that is not looked at, which
// shows nothing of the definition and has no position.
func refused(t *testing.T, name string, r Result, message string) {
	t.Helper()
	tooLarge(t, r)
	if _, ok := r.Resolved("t"); ok {
		t.Errorf("%s: there is a result", name)
	}
	if d := r.Diagnostics[0]; !strings.HasPrefix(d.Message, message) || d.Hint == "" || d.Pointer != "" || d.File != "" || d.Line != 0 || d.Column != 0 {
		t.Errorf("%s: got %+v", name, d)
	}
}

const (
	saysLarge = "the definition is too large"
	saysWork  = "the definition takes more work"
)

// sharing are definitions that hold little and come to much.
var sharing = map[string]func(d *definition.Definition){
	"a map that many targets share": func(d *definition.Definition) {
		shared := map[string]definition.CompositionOverride{}
		for i := range 50 {
			shared[fmt.Sprintf("r%d", i)] = definition.CompositionOverride{Composition: definition.CompositionLocal}
		}
		for i := range 100 {
			d.Targets[fmt.Sprintf("t%d", i)] = definition.Target{Runtime: definition.RuntimeDockerCompose, Composition: shared}
		}
	},
	"a long text of < used many times": func(d *definition.Definition) { sharedPath(d, strings.Repeat("<", 10_000)) },
	"a long text that is not UTF-8 used many times": func(d *definition.Definition) {
		sharedPath(d, strings.Repeat("\xff", 10_000))
	},
	"a long name above many values": func(d *definition.Definition) {
		d.Seams = map[string]definition.Wagon{"W" + strings.Repeat("/", 10_000): {Provider: new("a"), Callers: slices.Repeat([]string{"a"}, 100)}}
	},
}

func sharedPath(d *definition.Definition, text string) {
	for i := range 100 {
		d.Entries[fmt.Sprintf("e%d", i)] = definition.Entry{Path: &text}
	}
}

// madeOf returns a definition that was loaded and then changed, and an equal one that was
// built in Go.
func madeOf(t *testing.T, change func(d *definition.Definition)) map[string]*definition.Definition {
	d := loaded(t, head+"entries: {a: {}}\n"+local)
	change(d)
	return map[string]*definition.Definition{"loaded": d, "built": builtFrom(d)}
}

// A definition that comes to a limit is looked at, and one that is one past it is refused
// before anything writes it out. Each limit is met while the others are far away.
func TestLimitsOnWhatIsWritten(t *testing.T) {
	limits := map[string]func(e *extent) *int{
		"bytes":    func(e *extent) *int { return &e.written },
		"values":   func(e *extent) *int { return &e.values },
		"pointers": func(e *extent) *int { return &e.pointers },
	}
	written := encodings(t)
	for shape, change := range sharing {
		for made, d := range madeOf(t, change) {
			of := encodedExtent(t, d)
			for limit, member := range limits {
				name := fmt.Sprintf("%s, %s, %s", shape, made, limit)
				most := largest
				*member(&most) = *member(&of)
				call := func(most extent) Result {
					*written = 0
					return newCheckOf(d, Inputs{}, EveryTarget(), maxWork, most).run(EveryTarget())
				}
				r, want := call(most), 0
				if made == "loaded" {
					want = 1 // to know whether it was changed
				}
				if r.Facts == nil || *written != want {
					t.Errorf("%s, at the limit: facts %t, written out %d times, want %d", name, r.Facts != nil, *written, want)
				}
				for _, less := range []int{1, *member(&of) / 2, *member(&of) - 1} {
					*member(&most) = *member(&of) - less
					refused(t, name, call(most), saysLarge)
					if *written != 0 {
						t.Errorf("%s, %d past the limit: written out %d times", name, less, *written)
					}
				}
			}
		}
	}
}

// The walk pays as it goes. Where the work runs out in it, it goes no further, and nothing
// is written out.
func TestWorkRunsOutInTheWalk(t *testing.T) {
	written := encodings(t)
	for shape, change := range sharing {
		for made, d := range madeOf(t, change) {
			name := shape + ", " + made
			whole := &work{left: math.MaxInt}
			values := sizeOf(d, largest, whole).of.values
			steps := math.MaxInt - whole.left
			for _, budget := range []int{0, 1, 10, steps / 2, steps - 1} {
				*written = 0
				refused(t, name, checkWithin(d, Inputs{}, EveryTarget(), budget), saysWork)
				if *written != 0 {
					t.Errorf("%s: with %d steps it is written out", name, budget)
				}
				size := sizeOf(d, largest, &work{left: budget})
				if !size.work.exhausted() || size.over || size.of.values > min(values, 5*budget+5) {
					t.Errorf("%s: with %d of %d steps it looked at %d of %d values", name, budget, steps, size.of.values, values)
				}
			}
			*written = 0
			checkWithin(d, Inputs{}, EveryTarget(), steps)
			if want := map[string]int{"loaded": 1}[made]; *written != want {
				t.Errorf("%s: with the steps of the walk it is written out %d times, want %d", name, *written, want)
			}
		}
	}
}

// Every call has the limits. What these definitions hold is a small part of what they
// would come to.
func TestEveryCallHasTheLimits(t *testing.T) {
	written := encodings(t)
	for name, change := range map[string]func(d *definition.Definition){
		"bytes": func(d *definition.Definition) {
			text := strings.Repeat("<", 1<<20)
			d.Compose, d.OutputDir = &text, &text
		},
		"values": func(d *definition.Definition) {
			uses := slices.Repeat([]definition.Use{{ID: "a"}}, 1000)
			for i := range 100 {
				d.Entries[fmt.Sprintf("e%d", i)] = definition.Entry{Uses: uses}
			}
		},
		"pointers": func(d *definition.Definition) {
			d.Seams = map[string]definition.Wagon{"W" + strings.Repeat("a", 1<<20): {Callers: slices.Repeat([]string{"a"}, 32)}}
		},
	} {
		for made, d := range madeOf(t, change) {
			refused(t, name+", "+made, Check(d, Inputs{}, EveryTarget()), saysLarge)
		}
	}
	if *written != 0 {
		t.Errorf("written out %d times", *written)
	}
}

// A file that is read as usual keeps its digest and its positions, and what is found in it
// has a place. After a change there is none.
func TestOrdinaryFileKeepsItsPositions(t *testing.T) {
	d := loaded(t, head+"entries: {a: {uses: [no]}}\n"+local)
	written := encodings(t)
	for _, name := range []string{"shop", "other", "shop"} {
		*written = 0
		d.Name = name
		r := Check(d, Inputs{Compose: composeFor(d)}, EveryTarget())
		if len(r.Diagnostics) != 1 || r.Facts == nil || *written != 1 {
			t.Fatalf("written out %d times, got %s", *written, r.Diagnostics.Text())
		}
		if got := r.Diagnostics[0]; (got.File == "caravan.yaml" && got.Line == 3) != (name == "shop") {
			t.Errorf("the name %q: it stands at %s:%d", name, got.File, got.Line)
		}
	}
}
