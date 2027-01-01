package resolve

import (
	"reflect"
	"slices"
	"testing"

	"github.com/paulxiep/caravan/definition"
)

func TestCodeSets(t *testing.T) {
	d := loaded(t, head+`entries:
  a: {path: app}
  b: {path: ./app}
  c: {path: app/}
  d: {path: a/../app}
  e: {path: .}
  f: {}
  g: {}
  app: {}
  h: {path: ../billing}
  i: {path: ../billing/}
  j: {path: a/../..}
  k: {path: ..billing}
`+local)
	f := every(t, d).Facts
	code := func(id string) CodeSet {
		e, _ := f.Entry(id)
		c, ok := e.Code.Get()
		if !ok {
			t.Fatalf("the code of %s is not known", id)
		}
		return c
	}
	groups := [][]string{{"a", "b", "c", "d"}, {"e"}, {"f"}, {"g"}, {"app"}, {"h", "i"}, {"j"}, {"k"}}
	for i, one := range groups {
		for j, other := range groups {
			for _, x := range one {
				for _, y := range other {
					if (code(x) == code(y)) != (i == j) {
						t.Errorf("%s and %s: one code set is %v", x, y, code(x) == code(y))
					}
				}
			}
		}
	}
	for id, want := range map[string]bool{"a": true, "e": true, "k": true, "f": false, "h": false, "j": false} {
		if code(id).InTree() != want {
			t.Errorf("%s in the tree is %v", id, !want)
		}
	}
	e, _ := f.Entry("f")
	if e.Code.Origin() != (Origin{"/entries/f/path", false}) {
		t.Errorf("the origin is %+v", e.Code.Origin())
	}
}

func TestKebab(t *testing.T) {
	for name, want := range map[string]string{
		"Billing": "billing", "LLMExtraction": "llm-extraction", "HTTPRequest": "http-request", "ParseInvoiceData": "parse-invoice-data",
		"Http2Server": "http2-server", "A": "a", "AB": "ab", "OCR": "ocr", "X1Y": "x1-y",
	} {
		if got := kebab(name); got != want {
			t.Errorf("%s gives %s, not %s", name, got, want)
		}
	}
}

// How a wagon is served is read from the callers it declares, and not from those
// that are on the target.
func TestServing(t *testing.T) {
	two := "entries: {p: {path: p}, q: {path: p}, x: {path: x}}\n"
	for _, c := range []struct {
		name, wagon, target string
		relation            Relation
		outside             int
		serving             Serving // zero when it is not known
		onTarget            []string
	}{
		{"empty callers, no entries", "callers: []", "runtime: docker-compose, entries: {}, seams: {W: container}", Within, 0, Serving{DerivedSide, true}, nil},
		{"callers off the target", "callers: [q]", "runtime: docker-compose, entries: {x: container}, seams: {W: container}", Within, 0, Serving{DerivedSide, true}, nil},
		{"the provider calls itself", "callers: [p]", "runtime: docker-compose, seams: {W: container}", Within, 0, Serving{DerivedSide, true}, []string{"p"}},
		{"inside and outside", "callers: [q, x], interface: i", "runtime: docker-compose, entries: {q: container}, seams: {W: container}", Across, 1, Serving{ProviderSide, false}, []string{"q"}},
		{"every entry", "interface: i", "runtime: docker-compose, seams: {W: container}", Across, 1, Serving{ProviderSide, false}, []string{"p", "q", "x"}},
		{"every entry, one on the target", "interface: i", "runtime: docker-compose, entries: {q: container}, seams: {W: external}", Across, 1, Serving{ProviderSide, false}, []string{"q"}},
		{"in process", "callers: [q]", "runtime: docker-compose", Within, 0, Serving{NoSide, false}, []string{"q"}},
		{"in process, across", "callers: [x], interface: i", "runtime: docker-compose", Across, 1, Serving{}, []string{"x"}},
		{"external", "callers: [q]", "runtime: docker-compose, seams: {W: external}", Within, 0, Serving{DerivedSide, false}, []string{"q"}},
		{"a function", "callers: [q]", "runtime: aws, backend: {bucket: b, lock_table: l}, region: r, seams: {W: function}", Within, 0, Serving{DerivedSide, false}, []string{"q"}},
		{"a container on aws", "callers: [q]", "runtime: aws, backend: {bucket: b, lock_table: l}, region: r, seams: {W: container}", Within, 0, Serving{DerivedSide, false}, []string{"q"}},
		{"a function on Compose", "callers: [q]", "runtime: docker-compose, seams: {W: function}", Within, 0, Serving{}, []string{"q"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := every(t, loaded(t, head+two+"seams: {W: {provider: p, "+c.wagon+"}}\ntargets: {t: {"+c.target+"}}\n")).Facts
			w, _ := f.Wagon("W")
			target, _ := f.Target("t")
			if relation, ok := w.Relation.Get(); !ok || relation != c.relation || w.Outside != c.outside {
				t.Errorf("the relation is %v with %d outside", relation, w.Outside)
			}
			if outside := slices.Collect(f.OutsideCallers("W")); len(outside) != c.outside {
				t.Errorf("the callers outside are %q", outside)
			}
			if needs, ok := w.NeedsInterface.Get(); !ok || needs != (c.relation == Across) {
				t.Errorf("its callers need the interface: %v", needs)
			}
			serving, ok := target.Serving("W").Get()
			if serving != c.serving || ok != (c.serving != Serving{}) {
				t.Errorf("it is served by %+v, known %v", serving, ok)
			}
			callers, ok := target.Callers("W")
			if got := slices.Collect(callers); !ok || !slices.Equal(got, c.onTarget) {
				t.Errorf("the callers on the target are %q", got)
			}
		})
	}
}

func TestEntriesOfTarget(t *testing.T) {
	d := loaded(t, head+`entries: {a: {}, b: {}}
targets:
  all: {runtime: docker-compose}
  none: {runtime: docker-compose, entries: {}}
  some: {runtime: docker-compose, entries: {b: external}}
`)
	f := every(t, d).Facts
	for id, want := range map[string][]string{"all": {"a", "b"}, "none": nil, "some": {"b"}} {
		target, _ := f.Target(id)
		if got := slices.Collect(target.Entries()); !slices.Equal(got, want) {
			t.Errorf("%s has %q", id, got)
		}
		for _, e := range []string{"a", "b", "x"} {
			_, known := target.EntryPlacement(e).Get()
			if held := slices.Contains(want, e); target.Holds(e) != held || known != held {
				t.Errorf("%s holds %s: %v, with a placement: %v", id, e, target.Holds(e), known)
			}
		}
	}
	all, _ := f.Target("all")
	some, _ := f.Target("some")
	if p := all.EntryPlacement("a"); p != known(definition.EntryContainer, Origin{"/targets/all/entries", false}) {
		t.Errorf("got %+v", p)
	}
	if p := some.EntryPlacement("b"); p != known(definition.EntryExternal, Origin{"/targets/some/entries/b", true}) {
		t.Errorf("got %+v", p)
	}
}

// Each layer that can decide how a resource is provided, and the place it names.
func TestCompositionAndVariant(t *testing.T) {
	d := loaded(t, head+`entries: {a: {}}
resources:
  own: {type: queue, composition: cloud-managed, variant: rabbitmq}
  free: {type: queue}
  none: {type: kv}
targets:
  bare: {runtime: docker-compose}
  default: {runtime: docker-compose, default_composition: cloud-managed}
  over: {runtime: docker-compose, default_composition: cloud-managed, composition: {own: oss-local, free: {mode: oss-local, variant: rabbitmq}}}
  half: {runtime: docker-compose, composition: {own: {mode: oss-local}, free: {variant: rabbitmq}}}
`)
	r := every(t, d)
	same(t, told(r.Findings), everywhere("target.kv /resources/none/type", "bare", "default", "over", "half"))
	const (
		localOne, managed = definition.CompositionLocal, definition.CompositionManaged
		streams, rabbit   = definition.VariantRedisStreams, definition.VariantRabbitMQ
	)
	for _, c := range []struct {
		target, resource string
		composition      definition.Composition
		from             Origin
		variant          definition.Variant
		variantFrom      Origin
	}{
		{"bare", "own", managed, Origin{"/resources/own/composition", true}, rabbit, Origin{"/resources/own/variant", true}},
		{"bare", "free", localOne, Origin{"/targets/bare/default_composition", false}, streams, Origin{"/resources/free/variant", false}},
		{"bare", "none", localOne, Origin{"/targets/bare/default_composition", false}, "", Origin{"/resources/none/variant", false}},
		{"default", "own", managed, Origin{"/resources/own/composition", true}, rabbit, Origin{"/resources/own/variant", true}},
		{"default", "free", managed, Origin{"/targets/default/default_composition", true}, streams, Origin{"/resources/free/variant", false}},
		{"over", "own", localOne, Origin{"/targets/over/composition/own", true}, rabbit, Origin{"/resources/own/variant", true}},
		{"over", "free", localOne, Origin{"/targets/over/composition/free/mode", true}, rabbit, Origin{"/targets/over/composition/free/variant", true}},
		{"half", "own", localOne, Origin{"/targets/half/composition/own/mode", true}, rabbit, Origin{"/resources/own/variant", true}},
		{"half", "free", localOne, Origin{"/targets/half/default_composition", false}, rabbit, Origin{"/targets/half/composition/free/variant", true}},
	} {
		target, _ := r.Facts.Target(c.target)
		if got := target.Composition(c.resource); got != known(c.composition, c.from) {
			t.Errorf("%s on %s is provided as %+v", c.resource, c.target, got)
		}
		if got := target.Variant(c.resource); got != known(c.variant, c.variantFrom) {
			t.Errorf("%s on %s has the variant %+v", c.resource, c.target, got)
		}
	}
	// The count that avoids a look at each resource agrees with looking at each.
	for _, id := range []string{"bare", "default", "over", "half"} {
		target, _ := r.Facts.Target(id)
		n := 0
		for resource := range r.Facts.Resources() {
			if c, _ := target.Composition(resource).Get(); c == managed {
				n++
			}
		}
		if target.managed() != n {
			t.Errorf("%s has %d managed resources, not %d", id, n, target.managed())
		}
	}
}

func TestSingleton(t *testing.T) {
	d := loaded(t, head+"entries: {a: {}, b: {singleton: true}, c: {uses: [q, v]}, d: {uses: [v], singleton: false}, e: {uses: [v], singleton: true}}\nresources: {q: {type: queue}, v: {type: volume, size_gib: 1}}\n"+local)
	f := every(t, d).Facts
	for id, want := range map[string]Fact[bool]{
		"a": known(false, Origin{"/entries/a/singleton", false}),
		"b": known(true, Origin{"/entries/b/singleton", true}),
		"c": known(true, Origin{"/entries/c/uses/1", true}),
		"d": notKnown[bool](Origin{"/entries/d/singleton", true}),
		"e": known(true, Origin{"/entries/e/singleton", true}),
	} {
		if e, _ := f.Entry(id); e.Singleton != want {
			t.Errorf("%s: %+v", id, e.Singleton)
		}
	}
}

// A definition changed and changed back has its facts again, and facts derived
// before a change keep what they said.
func TestFactsDoNotChange(t *testing.T) {
	c := inputCase{
		text: head + `entries: {a: {path: a}, b: {path: a, uses: [q], triggers: [{http: {}}]}}
resources: {q: {type: queue, variant: rabbitmq}}
seams: {W: {provider: a, callers: [a, b]}}
targets: {local: {runtime: docker-compose, entries: {a: container, b: container}, seams: {W: container}, composition: {q: {variant: rabbitmq}}}}
`,
		compose: "services: {a: {image: x}, b: {image: x, expose: [80]}}\n",
		files:   []string{"a/Cargo.toml", "b/go.mod"},
	}
	in := c.inputs() // the same for every call
	check := func(d *definition.Definition) Result { return Check(d, in, EveryTarget()) }
	d := loaded(t, c.text)
	if e, _ := check(d).Facts.Entry("a"); e.Language != known("rust", Origin{"/entries/a/language", false}) {
		t.Errorf("the provider is in %+v", e.Language)
	}
	for name, d := range map[string]*definition.Definition{"loaded": d, "built": builtFrom(loaded(t, c.text))} {
		first, witness := check(d), check(d)
		same(t, told(first.Findings), nil)
		target := d.Targets["local"]
		changes := []struct {
			name       string
			make, undo func()
		}{
			{"the wagon of the Rust entry", func() { target.Seams["W"] = definition.WagonInProcess }, func() { target.Seams["W"] = definition.WagonContainer }},
			{"the engine in the override", func() {
				target.Composition["q"] = definition.CompositionOverride{Detail: &definition.OverrideDetail{Variant: new(definition.VariantRedisStreams)}}
			}, func() {
				target.Composition["q"] = definition.CompositionOverride{Detail: &definition.OverrideDetail{Variant: new(definition.VariantRabbitMQ)}}
			}},
			{"the engine", func() { *d.Resources["q"].Variant = definition.VariantRedisStreams }, func() { *d.Resources["q"].Variant = definition.VariantRabbitMQ }},
			{"a caller", func() { d.Seams["W"].Callers[1] = "a" }, func() { d.Seams["W"].Callers[1] = "b" }},
			{"the path", func() { *d.Entries["a"].Path = "b" }, func() { *d.Entries["a"].Path = "a" }},
			{"the entries of the target", func() { delete(target.Entries, "b") }, func() { target.Entries["b"] = definition.EntryContainer }},
		}
		for _, change := range changes {
			change.make()
			if reflect.DeepEqual(check(d).Facts, first.Facts) {
				t.Errorf("%s, %s: the change changes no fact", name, change.name)
			}
		}
		if !reflect.DeepEqual(first, witness) {
			t.Errorf("%s: a change of the definition reached the facts derived before it", name)
		}
		for _, change := range changes {
			change.undo()
		}
		if !reflect.DeepEqual(check(d), first) {
			t.Errorf("%s: changed back, the definition does not have its facts again", name)
		}
	}
	if !reflect.DeepEqual(check(d).Facts, check(builtFrom(d)).Facts) {
		t.Error("a loaded definition and an equal one built in Go have other facts")
	}
	if string(in.Compose.Data) != c.compose || !reflect.DeepEqual(in.Source, c.inputs().Source) {
		t.Error("the inputs were changed")
	}
}
