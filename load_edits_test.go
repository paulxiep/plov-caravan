package caravan_test

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/paulxiep/caravan/definition"
	"github.com/paulxiep/caravan/internal/load"
	"github.com/paulxiep/caravan/internal/resolve"
)

// valueOf loads a text that has to load with nothing said of it, and returns its value
// without the positions, which say how the text is laid out.
func valueOf(t *testing.T, text string) definition.Definition {
	t.Helper()
	d, ds := loadText(text)
	if d == nil || len(ds) > 0 {
		t.Fatalf("diagnostics %+v of\n%s", ds, text)
	}
	value := *d
	value.Positions = definition.Positions{}
	return value
}

// writtenBack requires that a definition that was loaded is written as what its text holds.
func writtenBack(t *testing.T, text string) {
	t.Helper()
	d, ds := loadText(text)
	if d == nil {
		t.Fatalf("diagnostics %+v of\n%s", ds, text)
	}
	data, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	before, _ := load.Read("f", []byte(text))
	after, found := load.Read("f", data)
	if len(found) > 0 || !reflect.DeepEqual(before.Tree, after.Tree) {
		t.Errorf("%s\nis written back as\n%s", text, data)
	}
}

// TestLoadEditedInEitherOrder has a definition of the old format whose runtime and version
// are edited before its map of entries, and after it. Each author adds what is new where they
// are in the file, so the two texts that come out are laid out in two ways. They load to one
// value, which holds the map as it is written.
func TestLoadEditedInEitherOrder(t *testing.T) {
	const (
		missing = versionMissing + "\t"
		renamed = "fate.value-renamed\t/targets/prod/runtime"
		tells   = "fate.default-changed\t/targets/prod"
	)
	type step struct {
		text string
		want []string // nil where the text loads with nothing said of it
	}
	const (
		top   = "name: shop\nentries:\n  api: {}\n  worker: {}\ntargets:\n  prod:\n"
		cloud = "    region: r\n    backend: { bucket: b, lock_table: l }\n"
		old   = top + "    runtime: fargate\n" + cloud
		aws   = "caravan: \"0.1\"\n" + top + "    runtime: aws\n" + cloud
		last  = "caravan: \"0.1\"\n"
	)
	type placed = map[string]definition.EntryPlacement
	for _, c := range []struct {
		name string
		// before is the text as it was. versionFirst is the text with the version and the
		// runtime edited, and then with the map edited too; mapFirst has the map edited first.
		before                 step
		versionFirst, mapFirst [2]step
		want                   placed
	}{
		{
			name:   "a map is added",
			before: step{old, []string{missing, tells, tells, renamed}},
			versionFirst: [2]step{
				{aws, nil}, // with no map every entry is deployed, which is a definition too
				{aws + "    entries: { api: container }\n", nil},
			},
			mapFirst: [2]step{
				{top + "    entries: { api: container }\n    runtime: fargate\n" + cloud, []string{missing, tells, renamed}},
				{top + "    entries: { api: container }\n    runtime: aws\n" + cloud + last, nil},
			},
			want: placed{"api": definition.EntryContainer},
		},
		{
			name:   "an entry is added to the map",
			before: step{old + "    entries: { api: container }\n", []string{missing, tells, renamed}},
			versionFirst: [2]step{
				{aws + "    entries: { api: container }\n", nil},
				{aws + "    entries: { api: container, worker: external }\n", nil},
			},
			mapFirst: [2]step{
				{old + "    entries: { worker: external, api: container }\n", []string{missing, tells, renamed}},
				{top + cloud + "    entries: { worker: external, api: container }\n    runtime: aws\n" + last, nil},
			},
			want: placed{"api": definition.EntryContainer, "worker": definition.EntryExternal},
		},
		{
			name:   "an entry placed lambda leaves the map",
			before: step{old + "    entries: { api: container, worker: lambda }\n", []string{missing, tells, renamed, "fate.not-carried\t/targets/prod/entries/worker"}},
			versionFirst: [2]step{
				{aws + "    entries: { api: container, worker: lambda }\n", []string{"definition.reserved\t/targets/prod/entries/worker"}},
				{aws + "    entries: { api: container }\n", nil},
			},
			mapFirst: [2]step{
				{old + "    entries: { api: container }\n", []string{missing, tells, renamed}},
				{top + cloud + "    entries: { api: container }\n    runtime: aws\n" + last, nil},
			},
			want: placed{"api": definition.EntryContainer},
		},
	} {
		for _, s := range []step{c.before, c.versionFirst[0], c.versionFirst[1], c.mapFirst[0], c.mapFirst[1]} {
			d, ds := loadText(s.text)
			if got := asListed(ds); (d == nil) != (s.want != nil) || !sameLines(got, s.want) {
				t.Errorf("%s: a definition: %t, diagnostics %q, want %q, of\n%s", c.name, d != nil, got, s.want, s.text)
			}
		}
		if c.versionFirst[1].text == c.mapFirst[1].text {
			t.Errorf("%s: the two orders end in one text, so nothing is compared", c.name)
		}
		one, other := valueOf(t, c.versionFirst[1].text), valueOf(t, c.mapFirst[1].text)
		if !reflect.DeepEqual(one, other) {
			t.Errorf("%s: the two orders load to\n%+v\nand\n%+v", c.name, one, other)
		}
		for _, d := range []definition.Definition{one, other} {
			if got := d.Targets["prod"].Entries; !reflect.DeepEqual(got, c.want) {
				t.Errorf("%s: the map is %v, want %v", c.name, got, c.want)
			}
		}
	}
}

// TestLoadBackendWithoutDefaults has a backend that states neither its region nor its key,
// on a docker-compose target that passes no credentials. Both have a default now. The value
// holds what is written, so they stay left out of it, and of what it is written as.
func TestLoadBackendWithoutDefaults(t *testing.T) {
	const (
		top     = "name: shop\nentries: { api: {} }\ntargets:\n  local:\n    runtime: docker-compose\n"
		region  = "    region: r\n"
		backend = "    backend: { bucket: b, lock_table: l }\n"
	)
	compose := &resolve.ComposeFile{Name: "compose.yaml", Data: []byte("services: { api: { image: api } }\n")}
	rules := func(d *definition.Definition) []string {
		return asListed(resolve.Check(d, resolve.Inputs{Compose: compose}, resolve.EveryTarget()).Diagnostics)
	}
	for _, c := range []struct {
		name, text string
		former     []string // of the file as it was, beside the missing version
		refused    []string // by the rules, of the value with its version stated
	}{
		{"the target has a region", top + region + backend,
			[]string{"fate.default-changed\t/targets/local/backend"}, nil},
		{"the target has none", top + backend,
			[]string{"fate.default-changed\t/targets/local/backend", "fate.changed\t/targets/local"}, []string{"definition.region-required\t/targets/local"}},
	} {
		d, ds := loadText(c.text)
		if got, want := asListed(ds), append(c.former, versionMissing+"\t"); d != nil || !sameLines(got, want) {
			t.Errorf("%s: a definition: %t, diagnostics %q, want %q", c.name, d != nil, got, want)
		}

		// The change of a default asks for no edit, so the version is all that is added.
		d, ds = loadText(stated + c.text)
		if d == nil || len(ds) > 0 {
			t.Errorf("%s: with its version it gives %+v", c.name, ds)
			continue
		}
		target := d.Targets["local"]
		if b := target.Backend; b == nil || b.Bucket != "b" || b.LockTable != "l" || b.Region != nil || b.Key != nil {
			t.Errorf("%s: the backend is %+v", c.name, b)
		}
		if (target.Region == nil) != (c.refused != nil) {
			t.Errorf("%s: the region of the target is %v", c.name, target.Region)
		}
		writtenBack(t, stated+c.text)
		if got := rules(d); !sameLines(got, c.refused) {
			t.Errorf("%s: the rules find %q, want %q", c.name, got, c.refused)
		}
	}

	// Without one of the two that a backend needs there is no value.
	for _, left := range []string{"{ bucket: b }", "{ lock_table: l }"} {
		d, ds := loadText(stated + top + region + "    backend: " + left + "\n")
		if got := asListed(ds); d != nil || !reflect.DeepEqual(got, []string{"definition.missing-key\t/targets/local/backend"}) {
			t.Errorf("%s: a definition: %t, diagnostics %q", left, d != nil, got)
		}
	}
}
