package resolve

import (
	"cmp"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/definition"
	"github.com/paulxiep/caravan/internal/display"
	"github.com/paulxiep/caravan/internal/edit"
)

// difference is one thing that is otherwise in the result of a target than it was: what of
// it, and of which thing. A delivery also has its queue as its part.
type difference struct {
	what What
	kind Kind
	id   string
	part string
}

// changesOf returns what is different in the result of each target that had one before and
// has one after. A target that lacks one is not there, which does not say that nothing
// changed. One whose two results are equal is there with nothing.
func changesOf(before, after Result) map[string][]difference {
	out := map[string][]difference{}
	for target, was := range before.built {
		if is := after.built[target]; was != nil && is != nil {
			out[target] = differencesOf(was, is)
		}
	}
	return out
}

// differencesOf returns what is different in two results, in a fixed order. Of what comes or
// goes it says no more than that.
func differencesOf(was, is *Resolved) []difference {
	found := map[difference]bool{}
	if was.Target != is.Target || was.Kind != is.Kind {
		found[difference{TheTarget, OfTarget, was.Target, ""}] = true
	}
	compare(found, was.Units, is.Units, func(u Unit) difference {
		if u.Kind == UnitServingSide {
			return difference{TheUnit, OfWagon, u.Seam, ""}
		}
		return difference{TheUnit, OfEntry, u.Name, ""}
	}, func(a, b Unit) map[What]bool {
		return map[What]bool{
			TheUnit:         a.Kind != b.Kind || a.Role != b.Role || a.Seam != b.Seam,
			NameOfUnit:      a.Name != b.Name,
			PlacementOfUnit: a.Placement != b.Placement,
			CodeOfUnit:      !reflect.DeepEqual(a.CodeSet, b.CodeSet),
			SettingsOfUnit:  !reflect.DeepEqual(a.Settings, b.Settings),
			GrantsOfUnit:    !slices.Equal(a.Grants, b.Grants),
		}
	})
	compare(found, was.Resources, is.Resources, func(r UnitResource) difference {
		return difference{TheResource, OfResource, r.Name, ""}
	}, func(a, b UnitResource) map[What]bool {
		return map[What]bool{
			TheResource:           a.Type != b.Type,
			EngineOfResource:      a.Variant != b.Variant,
			CompositionOfResource: a.Composition != b.Composition,
			PropertiesOfResource:  !maps.Equal(a.Properties, b.Properties),
		}
	})
	compare(found, was.Seams, is.Seams, func(s UnitSeam) difference {
		return difference{TheWagon, OfWagon, s.Interface, ""}
	}, func(a, b UnitSeam) map[What]bool {
		return map[What]bool{
			ProviderOfWagon:  a.Provider != b.Provider,
			PlacementOfWagon: a.Placement != b.Placement,
			CallersOfWagon:   !slices.Equal(a.Callers, b.Callers),
		}
	})
	compare(found, was.Secrets, is.Secrets, func(s UnitSecret) difference {
		return difference{TheSecret, OfSecret, s.Name, ""}
	}, func(a, b UnitSecret) map[What]bool {
		return map[What]bool{
			SourceOfSecret:  a.From != b.From || a.ID != b.ID,
			ReadersOfSecret: !slices.Equal(a.Readers, b.Readers),
		}
	})
	compare(found, was.Deliveries, is.Deliveries, func(d Delivery) difference {
		return difference{TheDelivery, OfTrigger, d.Unit, "queue " + d.Queue}
	}, func(a, b Delivery) map[What]bool {
		return map[What]bool{BatchOfDelivery: a.Batch != b.Batch, DelivererOfDelivery: a.By != b.By}
	})
	return slices.SortedFunc(maps.Keys(found), func(a, b difference) int {
		return cmp.Or(cmp.Compare(a.what, b.what), cmp.Compare(a.kind, b.kind), cmp.Compare(a.id, b.id), cmp.Compare(a.part, b.part))
	})
}

// compare adds what is different in two lists of things: those that only one has, as the
// difference that names them, and of those that both have the parts that are not alike.
func compare[T any](found map[difference]bool, was, is []T, named func(T) difference, parts func(a, b T) map[What]bool) {
	before := map[difference]T{}
	for _, one := range was {
		before[named(one)] = one
	}
	for _, one := range is {
		name := named(one)
		earlier, there := before[name]
		if !there {
			found[name] = true
			continue
		}
		delete(before, name)
		for what, changed := range parts(earlier, one) {
			if changed {
				part := name
				part.what = what
				found[part] = true
			}
		}
	}
	for name := range before {
		found[name] = true
	}
}

// covers says whether an effect of a fix for one finding says of a difference on a target.
func (e Effect) covers(about Finding, f Fix, target string, d difference, facts change) bool {
	if e.What != d.what || !e.on(about, f, target) {
		return false
	}
	if unit := d.kind == OfEntry || d.kind == OfWagon; e.Kind != d.kind && !(e.Kind == "" && unit) {
		return false
	}
	// An entry can have several queues. A finding about a trigger is about one of them.
	if d.part != "" && e.ID == SameID && about.Subject.Kind == d.kind && d.part != about.Subject.Part {
		return false
	}
	return facts.picks(e.ID, about, f, Finding{Target: target, Subject: Subject{Kind: d.kind, ID: d.id, Part: d.part}})
}

// on says whether an effect is on a target.
func (e Effect) on(about Finding, f Fix, target string) bool {
	switch e.Target {
	case SameTarget:
		return target == about.Target
	case AnyTarget:
		return true
	case ListedTarget:
		return slices.Contains(f.On.items, target)
	case WrittenTarget:
		return target == idWritten(f)
	}
	return false
}

// expected returns what an effect on any target has to show on one of them, by what the target
// had and by who serves the wagon that the finding is about before and after the fix. It is
// worked out from the facts, and not from the result after the fix.
func (e Effect) expected(about Finding, f Fix, target string, was *Resolved, facts change) (out []difference) {
	add := func(kind Kind, id, part string) {
		if d := (difference{e.What, kind, id, part}); e.covers(about, f, target, d, facts) {
			out = append(out, d)
		}
	}
	wagon := about.Subject.ID
	after, _ := facts.after.Wagon(wagon)
	leaves := func(caller string) bool { return !slices.Contains(after.Callers.value.ids, caller) }
	old, now := servedOn(facts.before, target, wagon), servedOn(facts.after, target, wagon)
	sideComes := about.Subject.Kind == OfWagon && old.side != DerivedSide && now.side == DerivedSide
	for _, u := range was.Units {
		kind, id, code := OfEntry, u.Name, u.Name // the entry whose code the unit has
		if u.Kind == UnitServingSide {
			kind, id, code = OfWagon, u.Seam, facts.before.wagons[u.Seam].Provider.value
		}
		for _, s := range u.Settings {
			_, calls := s.From.Peers[wagon]
			_, named, _ := strings.Cut(about.Subject.Part, " ")
			if e.What == SettingsOfUnit && (e.ID == CodeOfID && code == wagon && s.From.Secret == named ||
				e.ID == CallingID && calls && (leaves(code) || old.way != now.way)) {
				add(kind, id, "")
				break
			}
		}
		for _, s := range was.Secrets {
			if e.What == ReadersOfSecret && e.ID == NamedID && code == about.Subject.ID && slices.Contains(s.Readers, u.Name) {
				add(OfSecret, s.Name, "")
			}
		}
	}
	for _, s := range was.Secrets {
		if e.What == ReadersOfSecret && e.ID == ReadID && sideComes || e.What == SourceOfSecret && s.From == string(definition.SecretFromStore) {
			add(OfSecret, s.Name, "")
		}
	}
	for _, s := range was.Seams {
		if e.What == CallersOfWagon && slices.ContainsFunc(s.Callers, leaves) {
			add(OfWagon, s.Interface, "")
		}
	}
	for _, d := range was.Deliveries {
		if e.What == BatchOfDelivery && d.Batch != 1 {
			add(OfTrigger, d.Unit, "queue "+d.Queue)
		}
	}
	for _, r := range was.Resources {
		if e.What == EngineOfResource && facts.before.targets[target].overrides[r.Name].variant == "" && r.Variant != fmt.Sprint(f.Edits[len(f.Edits)-1].Value) {
			add(OfResource, r.Name, "")
		}
	}
	if e.What == TheUnit && sideComes {
		add(OfWagon, wagon, "")
	}
	return out
}

// served is who serves a wagon on a target, and how its callers reach it.
type served struct {
	side Side
	way  Peer
}

func servedOn(f *Facts, target, wagon string) served {
	if _, ok := f.wagons[wagon]; !ok {
		return served{}
	}
	t, _ := f.Target(target)
	s, _ := t.Serving(wagon).Get()
	placement, _ := t.WagonPlacement(wagon).Get()
	switch w := f.wagons[wagon]; {
	case s.Side == ProviderSide:
		return served{s.Side, Peer{Mode: "http", Address: w.Provider.value}}
	case s.Side == DerivedSide && placement == definition.WagonFunction:
		return served{s.Side, Peer{Mode: "function", Address: w.ServiceName.value}}
	case s.Side == DerivedSide:
		return served{s.Side, Peer{Mode: "http", Address: w.ServiceName.value}}
	}
	return served{s.Side, Peer{Mode: "inproc"}}
}

// compared holds what changes in the results of the targets against what a fix for a finding
// says. It returns the changes that no effect says of, and the effects that are not shown
// where they are said to be: on each target that the fix lists and that could be compared, each
// change that an effect on any target has to bring on one, and else on one at least. A target
// with no result can be the one that an effect on any target is about, so that one that was
// expected nowhere is missed only where all were compared. And what an author chooses can be a
// thing without that part, so an effect on each thing of a kind is not missed where something
// is chosen.
func (f Fix) compared(about Finding, was map[string]*Resolved, changes map[string][]difference, facts change) (unsaid []string, unseen []Effect) {
	for _, target := range sortedKeys(changes) {
		for _, d := range changes[target] {
			if !slices.ContainsFunc(f.Effects.items, func(e Effect) bool { return e.covers(about, f, target, d, facts) }) {
				unsaid = append(unsaid, fmt.Sprintf("%s: %+v", target, d))
			}
		}
	}
	for e := range f.Effects.All() {
		on, seen, missed := 0, 0, false
		for target, all := range changes {
			if !e.on(about, f, target) {
				continue
			}
			on++
			if slices.ContainsFunc(all, func(d difference) bool { return e.covers(about, f, target, d, facts) }) {
				seen++
			}
			if e.Target == AnyTarget && was[target] != nil {
				missed = missed || slices.ContainsFunc(e.expected(about, f, target, was[target], facts), func(d difference) bool { return !slices.Contains(all, d) })
			}
		}
		if missed {
			unseen = append(unseen, e)
			continue
		}
		if e.Target == AnyTarget && len(changes) < len(facts.before.targetIDs) || e.ID == EachID && f.Choices.Len() > 0 {
			continue
		}
		if e.What != NotShown && on > 0 && (seen == 0 || e.Target == ListedTarget && seen < on) {
			unseen = append(unseen, e)
		}
	}
	return unsaid, unseen
}

// wholeResult has something of all that a result holds. The target passes credentials, so that
// an entry is granted something.
func wholeResult(t *testing.T) *Resolved {
	t.Helper()
	d := loaded(t, head+strings.Replace(everythingAtOnce, "first: {", "first: {creds_passthrough: true, ", 1))
	return builtOf(t, Check(d, Inputs{Compose: composeFor(d)}, EveryTarget()), "first")
}

// inResult says for each member of a result, and of each thing it has, what a change of it
// is. Two units are told apart, since an entry has its identity in another member than what
// serves a wagon. A member that is not here fails the test below.
var inResult = map[string]What{
	"Target": TheTarget, "Kind": TheTarget,

	"Units": TheUnit,

	"Units/entry/Name": TheUnit, "Units/entry/Kind": TheUnit, "Units/entry/Seam": TheUnit, "Units/entry/Role": TheUnit,
	"Units/entry/Placement": PlacementOfUnit, "Units/entry/CodeSet": CodeOfUnit, "Units/entry/Settings": SettingsOfUnit, "Units/entry/Grants": GrantsOfUnit,

	"Units/serving-side/Name": NameOfUnit, "Units/serving-side/Kind": TheUnit, "Units/serving-side/Seam": TheUnit, "Units/serving-side/Role": TheUnit,
	"Units/serving-side/Placement": PlacementOfUnit, "Units/serving-side/CodeSet": CodeOfUnit, "Units/serving-side/Settings": SettingsOfUnit, "Units/serving-side/Grants": GrantsOfUnit,

	"Resources": TheResource, "Resources/Name": TheResource, "Resources/Type": TheResource,
	"Resources/Variant": EngineOfResource, "Resources/Composition": CompositionOfResource, "Resources/Properties": PropertiesOfResource,

	"Seams": TheWagon, "Seams/Interface": TheWagon,
	"Seams/Provider": ProviderOfWagon, "Seams/Placement": PlacementOfWagon, "Seams/Callers": CallersOfWagon,

	"Secrets": TheSecret, "Secrets/Name": TheSecret, "Secrets/From": SourceOfSecret, "Secrets/ID": SourceOfSecret, "Secrets/Readers": ReadersOfSecret,

	"Deliveries": TheDelivery, "Deliveries/Queue": TheDelivery, "Deliveries/Unit": TheDelivery,
	"Deliveries/Batch": BatchOfDelivery, "Deliveries/By": DelivererOfDelivery,
}

// hidden are the members that have no public name, which a test cannot write to by their
// type. Each is changed here in the first setting of a unit.
var hidden = map[string]func(*Setting){
	"value": func(s *Setting) { s.value = new("another") }, "constant": func(s *Setting) { s.constant = !s.constant }, "of": func(s *Setting) { s.of.id += "x" },
}

// changed calls a function once for each way in which a value can be changed in one member
// that its type has, with the path of the member. The value is changed while it is called,
// and is as it was afterwards. A list and a map also lose what they have.
func changed(t *testing.T, path string, v reflect.Value, each func(path string)) {
	t.Helper()
	was := reflect.New(v.Type()).Elem()
	was.Set(v)
	with := func(other reflect.Value) {
		v.Set(other)
		each(path)
		v.Set(was)
	}
	switch v.Kind() {
	case reflect.String:
		with(reflect.ValueOf(v.String() + "x").Convert(v.Type()))
	case reflect.Bool:
		with(reflect.ValueOf(!v.Bool()).Convert(v.Type()))
	case reflect.Int:
		with(reflect.ValueOf(v.Int() + 1).Convert(v.Type()))
	case reflect.Pointer:
		other := reflect.New(v.Type().Elem())
		if !v.IsNil() {
			with(reflect.Zero(v.Type()))
			other.Elem().Set(v.Elem())
		}
		changed(t, path, other.Elem(), func(path string) { with(other) })
	case reflect.Slice:
		if v.Len() == 0 {
			t.Errorf("%s is empty, so nothing in it is changed", path)
			return
		}
		with(v.Slice(0, v.Len()-1))
		list := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
		reflect.Copy(list, v)
		for i := range list.Len() {
			inside := path
			if kind := list.Index(i); kind.Kind() == reflect.Struct && kind.Type() == reflect.TypeFor[Unit]() {
				inside += "/" + kind.FieldByName("Kind").String()
			}
			changed(t, inside, list.Index(i), func(path string) {
				v.Set(list)
				each(path)
				v.Set(was)
			})
		}
	case reflect.Map:
		for _, key := range v.MapKeys() {
			without, other := reflect.MakeMap(v.Type()), reflect.New(v.Type().Elem()).Elem()
			for _, k := range v.MapKeys() {
				if k.Interface() != key.Interface() {
					without.SetMapIndex(k, v.MapIndex(k))
				}
			}
			with(without)
			other.Set(v.MapIndex(key))
			changed(t, path, other, func(path string) {
				without.SetMapIndex(key, other)
				v.Set(without)
				each(path)
				v.Set(was)
			})
		}
	case reflect.Struct:
		for i := range v.NumField() {
			if f := v.Type().Field(i); f.IsExported() {
				changed(t, path+"/"+f.Name, v.Field(i), each)
			} else if _, ok := hidden[f.Name]; !ok || v.Type() != reflect.TypeFor[Setting]() {
				t.Errorf("%s/%s has no public name, and no change of it is tried", path, f.Name)
			}
		}
	default:
		t.Errorf("%s is a %s, which this test cannot change", path, v.Kind())
	}
}

// Whatever member of a result is changed, it is seen, as a change of what the table has for
// it and of nothing else.
func TestEveryChangeOfAResultIsSeen(t *testing.T) {
	was, is := wholeResult(t), wholeResult(t)
	if d := differencesOf(was, is); len(d) > 0 {
		t.Fatalf("the two are equal, and differ in %+v", d)
	}
	tried := map[string]int{}
	see := func(path string) {
		t.Helper()
		// What is inside a part of a thing belongs to the part.
		member := strings.TrimPrefix(path, "/")
		for tokens := strings.Split(member, "/"); inResult[member] == 0 && len(tokens) > 1; {
			tokens = tokens[:len(tokens)-1]
			if member = strings.Join(tokens, "/"); inResult[member] != 0 && !slices.Contains([]string{"Settings", "Grants"}, tokens[len(tokens)-1]) {
				t.Errorf("%s is not in the table", path)
				return
			}
		}
		tried[member]++
		got := differencesOf(was, is)
		if len(got) == 0 || slices.ContainsFunc(got, func(d difference) bool { return d.what != inResult[member] }) {
			t.Errorf("%s changed: %+v", path, got)
		}
	}
	changed(t, "", reflect.ValueOf(is).Elem(), see)
	for name, change := range hidden {
		setting := &is.Units[0].Settings[0]
		kept := *setting
		change(setting)
		see("/Units/entry/Settings/" + name)
		*setting = kept
	}
	if d := differencesOf(was, is); len(d) > 0 {
		t.Errorf("what was changed is not as it was: %+v", d)
	}
	for member := range inResult {
		if tried[member] == 0 {
			t.Errorf("no change of %s was tried", member)
		}
	}
	t.Logf("changes tried: %v", tried)
}

// insideText has a wagon that is called from outside its provider's code, by one entry of
// three. Where it runs in its callers that is a fault, and there is no result. The provider
// reads a secret, and has another wagon that is served apart.
const insideText = head + `entries:
  home: {path: app, language: go, uses: [token]}
  near: {path: app, language: go}
  far: {path: other, language: go}
secrets: {token: {}}
seams:
  Near: {provider: home, callers: [near]}
  Wide: {provider: home, interface: i}
targets:
  faulty: {runtime: docker-compose}
  apart: {runtime: docker-compose, seams: {Near: container, Wide: container}}
  aside: {runtime: docker-compose, entries: {home: external, near: container}, seams: {Wide: external}}
`

// The fix that leaves a wagon only the callers with its provider's code says what it changes
// in the results of every target, and nothing that it does not. Without one of its effects
// it is refused for what that one says, and with one more for that.
func TestEffectsOfCallersInside(t *testing.T) {
	from, about, fixes := fixesOf(t, insideText, inputCase{compose: "services: {home: {image: x}, near: {image: x}, far: {image: x}}\n"}.inputs(), "definition.caller-outside-code-set")
	if len(fixes) != 1 || about.Target != "faulty" {
		t.Fatalf("%d fixes of %+v", len(fixes), about)
	}
	fix := fixes[0]
	if err := from.follow(t, about, fix, nil); err != nil {
		t.Fatal(err)
	}
	next, err := from.made(t, fix)
	if err != nil {
		t.Fatal(err)
	}
	changes, facts := changesOf(from.result, next.result), change{from.facts, next.facts}
	shared := []difference{
		{TheUnit, OfWagon, "Wide", ""}, {SettingsOfUnit, OfEntry, "home", ""}, {SettingsOfUnit, OfEntry, "near", ""}, {ReadersOfSecret, OfSecret, "token", ""},
	}
	want := map[string][]difference{
		"aside": shared,
		"apart": slices.Concat(shared, []difference{{SettingsOfUnit, OfEntry, "far", ""}, {SettingsOfUnit, OfWagon, "Near", ""}, {CallersOfWagon, OfWagon, "Wide", ""}}),
	}
	if len(changes) != len(want) {
		t.Errorf("compared on %v", sortedKeys(changes))
	}
	for target := range want {
		same(t, textsOf(changes[target]), textsOf(want[target]))
	}
	if unsaid, unseen := fix.compared(about, from.result.built, changes, facts); len(unsaid)+len(unseen) > 0 {
		t.Errorf("unsaid %v, unseen %+v", unsaid, unseen)
	}
	all := slices.Collect(fix.Effects.All())
	for i, e := range all {
		quiet, narrow := fix, fix
		quiet.Effects = listOf(slices.Delete(slices.Clone(all), i, i+1)...)
		e.Target = SameTarget
		narrow.Effects = listOf(append(slices.Delete(slices.Clone(all), i, i+1), e)...)
		for name, f := range map[string]Fix{"left out": quiet, "on one target": narrow} {
			unsaid, _ := f.compared(about, from.result.built, changes, facts)
			if len(unsaid) == 0 {
				t.Errorf("%+v %s: nothing is unsaid", e, name)
			}
			if err := from.follow(t, about, f, nil); err == nil || !strings.Contains(err.Error(), "changes what it does not say") {
				t.Errorf("%+v %s: %v", e, name, err)
			}
		}
	}
	more := fix
	untrue := Effect{EngineOfResource, OfResource, SameID, ListedTarget}
	more.On = listOf("aside")
	more.Effects = listOf(append(slices.Clone(all), untrue)...)
	if unsaid, unseen := more.compared(about, from.result.built, changes, facts); len(unsaid) > 0 || !slices.Equal(unseen, []Effect{untrue}) {
		t.Errorf("one more: unsaid %v, unseen %+v", unsaid, unseen)
	}
	more.Class = Nearest
	if err := from.follow(t, about, more, nil); err == nil || !strings.Contains(err.Error(), "does not change what it says") {
		t.Errorf("one more, of the class that says all: %v", err)
	}
}

func textsOf(all []difference) []string {
	var out []string
	for _, d := range all {
		out = append(out, fmt.Sprintf("%+v", d))
	}
	return out
}

// An effect covers a change of its own thing, on its own targets, and no other.
func TestWhatAnEffectCovers(t *testing.T) {
	from := startOf(t, insideText, Inputs{})
	facts := change{from.facts, from.facts}
	trigger := Finding{Target: "apart", Subject: Subject{Kind: OfTrigger, ID: "home", Part: "queue jobs"}}
	for _, c := range []struct {
		name   string
		e      Effect
		target string
		d      difference
		want   bool
	}{
		{"its own", Effect{BatchOfDelivery, OfTrigger, SameID, SameTarget}, "apart", difference{BatchOfDelivery, OfTrigger, "home", "queue jobs"}, true},
		{"another queue", Effect{BatchOfDelivery, OfTrigger, SameID, SameTarget}, "apart", difference{BatchOfDelivery, OfTrigger, "home", "queue mail"}, false},
		{"another entry", Effect{BatchOfDelivery, OfTrigger, SameID, SameTarget}, "apart", difference{BatchOfDelivery, OfTrigger, "near", "queue jobs"}, false},
		{"something else of it", Effect{BatchOfDelivery, OfTrigger, SameID, SameTarget}, "apart", difference{TheDelivery, OfTrigger, "home", "queue jobs"}, false},
		{"another target", Effect{BatchOfDelivery, OfTrigger, SameID, SameTarget}, "aside", difference{BatchOfDelivery, OfTrigger, "home", "queue jobs"}, false},
		{"every target", Effect{BatchOfDelivery, OfTrigger, SameID, AnyTarget}, "aside", difference{BatchOfDelivery, OfTrigger, "home", "queue jobs"}, true},
		{"no target", Effect{BatchOfDelivery, OfTrigger, SameID, NoTarget}, "apart", difference{BatchOfDelivery, OfTrigger, "home", "queue jobs"}, false},
		{"a unit, for no kind", Effect{SettingsOfUnit, "", SameID, AnyTarget}, "apart", difference{SettingsOfUnit, OfEntry, "home", ""}, true},
		{"a resource, for no kind", Effect{EngineOfResource, "", SameID, AnyTarget}, "apart", difference{EngineOfResource, OfResource, "home", ""}, false},
		{"another kind", Effect{TheUnit, OfWagon, SameID, AnyTarget}, "apart", difference{TheUnit, OfEntry, "home", ""}, false},
	} {
		if got := c.e.covers(trigger, Fix{Edits: []edit.Edit{takenOut("/x")}}, c.target, c.d, facts); got != c.want {
			t.Errorf("%s: %t", c.name, got)
		}
	}
	// What no result shows is never missing, and what stands on a target that was not
	// compared is not either.
	f := Fix{Effects: listOf(Effect{NotShown, OfTrigger, SameID, SameTarget}, Effect{BatchOfDelivery, OfTrigger, SameID, SameTarget})}
	for target, want := range map[string]int{"apart": 1, "aside": 0} {
		if unsaid, unseen := f.compared(trigger, nil, map[string][]difference{target: nil}, facts); len(unsaid) > 0 || len(unseen) != want {
			t.Errorf("only %s compared: unsaid %v, unseen %+v", target, unsaid, unseen)
		}
	}
}

// A fix can have several open values. Each is chosen on its own, and its words tell each
// change, also of a map that the fix makes, and nothing of a name.
func TestFixWithSeveralChanges(t *testing.T) {
	const backend = "/targets/apart/backend"
	open := func(pointer string) edit.Edit { return edit.Edit{Action: edit.Set, Pointer: pointer, Choose: true} }
	kept := Fix{
		Class: Nearest,
		Edits: []edit.Edit{setAt(backend, edit.Freeze(map[string]any{})), open(backend + "/bucket"), open(backend + "/lock_table"), takenOut("/secrets/token")},
		Choices: listOf(
			Choice{Edit: 1, What: `a "bucket"`, Examples: listOf("state", "other")},
			Choice{Edit: 2, What: `a "lock_table"`, Examples: listOf("locks", "more", "most")}),
		Effects: listOf(Effect{NotShown, OfTarget, SameID, SameTarget}),
	}
	from := startOf(t, insideText, Inputs{})
	pairs := func(fixes []Fix) []string {
		var out []string
		for _, f := range fixes {
			if err := shapeOf(from.tree, f); err != nil {
				t.Errorf("%+v: %v", f.Edits, err)
			}
			if _, fault := edit.Apply(from.tree, f.Edits...); fault != nil {
				t.Errorf("%+v: %+v", f.Edits, *fault)
			}
			out = append(out, fmt.Sprint(f.Edits[1].Value, " ", f.Edits[2].Value))
		}
		return out
	}
	same(t, pairs(tried(t, Inputs{}, kept)), []string{"state locks", "state more", "state most", "other locks", "other more", "other most"})
	var names []string
	for i := range mostTogether {
		names = append(names, fmt.Sprint("b", i))
	}
	many := kept
	many.Choices = listOf(Choice{Edit: 1, Examples: listOf(names...)}, kept.Choices.At(1))
	if got := pairs(tried(t, Inputs{}, many)); len(got) != len(names)+2 || !slices.Contains(got, "b15 locks") || !slices.Contains(got, "b0 most") {
		t.Errorf("of many values are tried %q", got)
	}

	w := newCheck(from.d, Inputs{}, EveryTarget(), maxWork).words
	two := Fix{Class: Equal, Edits: []edit.Edit{setAt("/secrets/token/from", "env"), setAt("/entries/home/singleton", false)}}
	named := Fix{Class: Equal, Edits: []edit.Edit{takenOut("/targets/aside/entries/home"), setAt("/targets/aside/entries/far", "external")}}
	renamed := named
	renamed.Class, renamed.Renames = Mending, true
	for want, f := range map[string]Fix{
		`state a "backend" with a "bucket", such as "state" or "other", and a "lock_table", such as "locks", "more" or "most" and remove "token"`: kept,
		`state "from" as "env" and state "singleton" as false`: two,
		`remove "home" and state "far" as "external"`:          named,
		`write "far" in its place`:                             renamed,
	} {
		if got := w.say(key("/targets/aside/entries/home"), []Fix{f}); got != want {
			t.Errorf("got  %s\nwant %s", got, want)
		}
	}
	// An id that may not be shown is in none of them.
	w.view = display.Changed()
	if got, want := w.say(key("/targets/aside/entries/home"), []Fix{named}), `remove this key and state the key as "external"`; got != want {
		t.Errorf("withheld: got  %s\nwant %s", got, want)
	}
}

// One edit of a part that all targets read can change one result and leave another. The fix
// lists the targets that change, and is refused where it lists one too few or one too many.
func TestEffectsOnListedTargets(t *testing.T) {
	const text = head + `entries:
  reader: {uses: [{resource: files, access: read}]}
  worker: {uses: [jobs, {resource: jobs, access: consumer}]}
  called: {uses: [jobs, {resource: jobs, access: consumer}], triggers: [{queue: {from: jobs}}]}
resources: {files: {type: bucket, composition: cloud-managed}, jobs: {type: queue, composition: cloud-managed}}
targets:
  supplied: {runtime: docker-compose}
  passed: {runtime: docker-compose, backend: {bucket: b, lock_table: l}, creds_passthrough: true, region: r}
  cloud: {runtime: aws, backend: {bucket: b, lock_table: l}, region: r}
`
	from := startOf(t, text, inputCase{compose: "services: {reader: {image: x}, worker: {image: x}, called: {image: x}}\n"}.inputs())
	grants := listOf(Effect{GrantsOfUnit, OfEntry, SameID, ListedTarget})
	for _, c := range []struct {
		name, entry    string
		edit           edit.Edit
		on             []string
		unsaid, unseen int
	}{
		{"an access to read alone that is left out", "reader", setAt("/entries/reader/uses/0", "files"), []string{"cloud", "passed"}, 0, 0},
		{"one target too few", "reader", setAt("/entries/reader/uses/0", "files"), []string{"cloud"}, 1, 0},
		{"one target too many", "reader", setAt("/entries/reader/uses/0", "files"), []string{"cloud", "passed", "supplied"}, 0, 1},
		{"an access to receive, with no trigger", "worker", takenOut("/entries/worker/uses/1"), nil, 2, 0},
		{"an access to receive, with a trigger on the queue", "called", takenOut("/entries/called/uses/1"), nil, 0, 0},
	} {
		f := Fix{Class: Equal, Edits: []edit.Edit{c.edit}}
		if c.on != nil {
			f.Class, f.Effects, f.On = Nearest, grants, listOf(c.on...)
		}
		next, err := from.made(t, f)
		if err != nil {
			t.Fatal(err)
		}
		changes := changesOf(from.result, next.result)
		if len(changes) != 3 {
			t.Fatalf("%s: compared on %v", c.name, sortedKeys(changes))
		}
		about := Finding{Target: "supplied", Subject: Subject{Kind: OfEntry, ID: c.entry}}
		unsaid, unseen := f.compared(about, from.result.built, changes, change{from.facts, next.facts})
		if len(unsaid) != c.unsaid || len(unseen) != c.unseen {
			t.Errorf("%s: unsaid %v, unseen %+v", c.name, unsaid, unseen)
		}
	}

	w := newCheck(from.d, Inputs{}, EveryTarget(), maxWork).words
	e := Effect{CallersOfWagon, OfWagon, SameID, ListedTarget}
	for want, on := range map[string][]string{
		` on the target "cloud"`: {"cloud"}, ` on the targets "cloud" and "passed"`: {"cloud", "passed"},
	} {
		if got := w.where(Fix{On: listOf(on...)}, e); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}
