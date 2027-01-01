package resolve

import (
	"fmt"
	"iter"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// overwritten writes to everything that the type of a value lets a caller write to: the
// members that have a public name, the items of lists and what lies behind their end, the
// members of maps, and what a copy is made of.
func overwritten(v reflect.Value) {
	if !v.IsValid() {
		return
	}
	if v.CanInterface() {
		if c, ok := v.Interface().(interface{ Copy() any }); ok {
			overwritten(reflect.ValueOf(c.Copy()))
		}
	}
	switch v.Kind() {
	case reflect.Struct:
		for i := range v.NumField() {
			if v.Type().Field(i).IsExported() {
				overwritten(v.Field(i))
			}
		}
	case reflect.Interface, reflect.Pointer:
		overwritten(v.Elem())
	case reflect.Slice:
		for i := range v.Len() {
			overwritten(v.Index(i))
			v.Index(i).SetZero()
		}
		reflect.Append(v, reflect.Zero(v.Type().Elem()))
	case reflect.Map:
		for _, key := range v.MapKeys() {
			overwritten(v.MapIndex(key))
			v.SetMapIndex(key, reflect.Zero(v.Type().Elem()))
		}
	}
	if v.CanSet() {
		v.SetZero()
	}
}

// pictureOfFacts writes down all that the facts say.
func pictureOfFacts(f *Facts) string {
	var b strings.Builder
	line := func(args ...any) { fmt.Fprintf(&b, "%#v\n", args) }
	for id := range f.Entries() {
		e, _ := f.Entry(id)
		line(id, e)
	}
	for id := range f.Wagons() {
		w, _ := f.Wagon(id)
		line(id, w, slices.Collect(f.OutsideCallers(id)))
	}
	for id := range f.Resources() {
		r, _ := f.Resource(id)
		line(id, r)
	}
	for _, id := range f.targetIDs {
		t, ok := f.Target(id)
		if !ok {
			continue
		}
		line(id, t.Runtime(), slices.Collect(t.Entries()))
		for entry := range f.Entries() {
			line(entry, t.Holds(entry), t.EntryPlacement(entry))
		}
		for wagon := range f.Wagons() {
			callers, ok := t.Callers(wagon)
			line(wagon, t.WagonPlacement(wagon), t.Serving(wagon), slices.Collect(callers), ok)
		}
		for resource := range f.Resources() {
			line(resource, t.Composition(resource), t.Variant(resource))
		}
	}
	return b.String()
}

// picture writes down a result: the facts, the diagnostics, each finding without its
// fixes, and each fix, which has the name of its place.
func picture(r Result) map[string]string {
	out := map[string]string{"facts": pictureOfFacts(r.Facts), "diagnostics": r.Diagnostics.Text()}
	for i, f := range r.Findings {
		for j, fix := range f.Fixes {
			out[fmt.Sprintf("fix %d of finding %d", j, i)] = fmt.Sprintf("%#v", fix)
		}
		f.Fixes = nil
		out[fmt.Sprintf("finding %d", i)] = fmt.Sprintf("%#v", f)
	}
	return out
}

func samePicture(t *testing.T, what string, got, want map[string]string) {
	t.Helper()
	if len(got) != len(want) {
		t.Errorf("%s: %d parts, not %d", what, len(got), len(want))
	}
	for part, was := range want {
		if got[part] != was {
			t.Errorf("%s: %s was\n%s\nand is\n%s", what, part, was, got[part])
			return
		}
	}
}

// Whatever a caller writes to a fix stays in that fix. It reaches neither the facts, nor
// another fix or finding of the result, nor what a later call returns.
func TestFixesShareNothingThatCanBeWritten(t *testing.T) {
	kinds := map[string]int{}
	for name, text := range map[string]string{
		"a wagon with no provider": "entries: {a: {language: go}, b: {language: go}}\nseams: {Hello: {}}\n" + local,
		"every kind of fix": "default_target: no\n" +
			"entries: {a: {path: a, language: go, uses: [no, none, q, q, {resource: q, access: read}], triggers: [{queue: {from: no}}, {queue: {from: none}}, {http: {}}, {http: {}}]}, " +
			"b: {path: b, triggers: [{cron: {schedule: x, path: /x, timezone: Mars}}, {cron: {schedule: y, path: /y, timezone: Venus}}]}}\n" +
			"resources: {q: {type: queue, variant: minio}, r: {type: queue}, s: {type: queue}}\n" +
			"seams: {T: {provider: no}, U: {callers: [no, none]}, V: {provider: a}, W: {provider: a}, X: {provider: a, callers: [a, b]}}\n" +
			"targets: {one: {runtime: docker-compose, seams: {No: container}, composition: {no: {mode: oss-local, variant: rabbitmq}, none: {mode: oss-local, variant: rabbitmq}}}, two: {runtime: aws, backend: {bucket: b, lock_table: l}}}\n",
	} {
		d := loaded(t, head+text)
		check := func() Result { return Check(d, Inputs{Compose: composeFor(d)}, EveryTarget()) }
		want := picture(check())
		samePicture(t, name+", the control", picture(check()), want)
		for i, f := range check().Findings {
			for j, fix := range f.Fixes {
				last := fix.Edits[len(fix.Edits)-1]
				switch {
				case fix.Renames:
					kinds["a name in place of another"]++
				case last.Choose:
					kinds["a choice"]++
				case last.Value == nil:
					kinds["taken out"]++
				case strings.HasSuffix(last.Pointer, "/callers"):
					kinds["the callers that stay"]++
				default:
					kinds["a value"]++
				}
				r := check()
				overwritten(reflect.ValueOf(&r.Findings[i].Fixes[j]).Elem())
				what := fmt.Sprintf("%s, fix %d of finding %d overwritten", name, j, i)
				rest, own := picture(r), fmt.Sprintf("fix %d of finding %d", j, i)
				if rest[own] == want[own] {
					t.Errorf("%s: nothing was written", what)
				}
				rest[own] = want[own]
				samePicture(t, what, rest, want)
				samePicture(t, what+", a later call", picture(check()), want)
			}
		}

		// The facts, by what their methods give, and then all that is not facts.
		r := check()
		for id := range r.Facts.Wagons() {
			w, _ := r.Facts.Wagon(id)
			callers, _ := w.Callers.Get()
			for _, given := range []iter.Seq[string]{r.Facts.Entries(), r.Facts.Wagons(), r.Facts.Resources(), r.Facts.OutsideCallers(id), callers.All()} {
				overwritten(reflect.ValueOf(slices.Collect(given)))
			}
			overwritten(reflect.ValueOf(&w).Elem())
		}
		for id := range r.Facts.Entries() {
			e, _ := r.Facts.Entry(id)
			overwritten(reflect.ValueOf(&e).Elem())
		}
		samePicture(t, name+", what the facts gave overwritten", picture(r), want)
		overwritten(reflect.ValueOf(&r.Findings).Elem())
		overwritten(reflect.ValueOf(&r.Diagnostics).Elem())
		if got := pictureOfFacts(r.Facts); got != want["facts"] {
			t.Errorf("%s: with all findings overwritten the facts are\n%s", name, got)
		}
		samePicture(t, name+", all findings overwritten, a later call", picture(check()), want)
	}
	t.Logf("fixes overwritten: %v", kinds)
	if len(kinds) != 5 {
		t.Errorf("not every kind of fix is there: %v", kinds)
	}
}
