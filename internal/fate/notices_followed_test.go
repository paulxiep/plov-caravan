package fate

import (
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/compiler"
	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/edit"
	"github.com/paulxiep/caravan/internal/load"
	"github.com/paulxiep/caravan/internal/resolve"
)

// These tests ask the old compiler what a file did, and hold it to the file with the edit
// that a notice names. What a setting holds is not compared: only its name, and the name of
// a database.

// TestWhichNoticesNameAnEdit: the rows here are those that the tests below follow. The
// other notices only tell.
func TestWhichNoticesNameAnEdit(t *testing.T) {
	offers := map[string]bool{}
	for _, file := range everyOldFile(t) {
		old := fileOf(t, file.text)
		for _, f := range old.findings() {
			if f.row.code == diag.FateDefaultChanged && len(old.changeOf(f.hit).offers) > 0 {
				offers[f.row.id] = true
			}
		}
	}
	if got, want := sortedKeys(offers), []string{"bucket-region", "database-name-default", "database-name-null", "entry-left-out", "shared-type-name"}; !slices.Equal(got, want) {
		t.Errorf("%q name an edit, and %q are followed", got, want)
	}
}

// formerSettings are the settings that the old compiler gave an entry on a target.
func formerSettings(t testing.TB, text, target, entry string) map[string]string {
	t.Helper()
	plan := formerPlan(text)
	if plan == nil {
		t.Fatalf("the old format does not take\n%s", text)
	}
	return compiler.Resolve(plan, target, &compiler.Diagnostics{}).ResourceEnvVars[entry]
}

// settingsNow are the settings that an entry gets on a target in this version, each with where
// it is from: none where the target leaves the entry out. The resolver is asked, with a compose
// file that has a service for each entry, and the target has to be one that it can be used for.
func settingsNow(t testing.TB, tree any, target, entry string) map[string]string {
	t.Helper()
	loaded, found := load.Definition("caravan.yaml", []byte(textOfTree(t, versioned(t, tree))))
	if len(found) > 0 {
		t.Fatalf("%s does not load:\n%s", textOfTree(t, tree), found.Text())
	}
	services := map[string]any{}
	for id := range mapOf(mapOf(tree)["entries"]) {
		services[id] = map[string]any{"image": "x"}
	}
	in := resolve.Inputs{Compose: &resolve.ComposeFile{Name: "compose.yaml", Data: []byte(textOfTree(t, map[string]any{"services": services}))}}
	result := resolve.Check(loaded.Definition, in, resolve.EveryTarget())
	resolved, usable := result.Resolved(target)
	if !usable {
		t.Fatalf("the target %s of %s cannot be used:\n%s", target, textOfTree(t, tree), result.Diagnostics.Text())
	}
	out := map[string]string{}
	for _, unit := range resolved.Units {
		if unit.Kind == resolve.UnitEntry && unit.Name == entry {
			for _, s := range unit.Settings {
				out[s.Name] = textOfTree(t, s.From)
			}
		}
	}
	return out
}

func lacks(now, before map[string]string) []string {
	return slices.DeleteFunc(sortedKeys(before), func(name string) bool { _, there := now[name]; return there })
}

// keepsSettings follows the notice of one row, and holds what the entry gets on the
// target to what it got. Without the edit it lacks something.
func keepsSettings(t *testing.T, name, text, target, entry, row string) {
	t.Helper()
	before := formerSettings(t, text, target, entry)
	if len(before) == 0 {
		t.Errorf("%s: the old compiler gave the entry nothing", name)
	}
	s := checked(t, text)
	at := slices.IndexFunc(s.found, func(f finding) bool { return f.row.id == row })
	if at < 0 {
		t.Errorf("%s: %q", name, labels(s.found))
		return
	}
	if without := lacks(settingsNow(t, s.tree, target, entry), before); len(without) == 0 {
		t.Errorf("%s: nothing is lost without the edit", name)
	}
	after := s.next(t, s.pick(t, at, 0))
	if lost := lacks(settingsNow(t, after.tree, target, entry), before); len(lost) > 0 {
		t.Errorf("%s: with the edit the entry no longer gets %q", name, lost)
	}
}

func TestAnEntryListedKeepsItsSettings(t *testing.T) {
	for _, kind := range []string{"db", "queue", "bucket", "cache", "search"} {
		name := "entries/compose-left-out-" + kind
		text := fixtureText(t, name)
		f := fileOf(t, text)
		targets := sortedKeys(f.section("targets"))
		if len(targets) != 1 {
			t.Fatalf("%s has the targets %q", name, targets)
		}
		left := "" // the entry that the map leaves out
		for _, one := range f.findings() {
			if one.row.id == "entry-left-out" {
				left = one.entry
			}
		}
		keepsSettings(t, name, text, targets[0], left, "entry-left-out")
	}
}

func TestANameRestoredIsTheOldOne(t *testing.T) {
	for _, kind := range []string{"databases", "queues", "buckets", "caches", "searches"} {
		for _, composition := range []string{local, managed} {
			name := "settings/two-" + kind + "-one-used"
			text := fixtureText(t, name) + "targets:\n  dev:\n    runtime: docker-compose\n    default_composition: " + composition + "\n    entries: {api: container}\n"
			keepsSettings(t, name+", "+composition, text, "dev", "api", "shared-type-name")
		}
	}
}

// databaseBefore is the name of the database in the address that the old compiler wrote.
func databaseBefore(t testing.TB, text string) string {
	t.Helper()
	url := formerSettings(t, text, "dev", "api")["DATABASE_URL"]
	return url[strings.LastIndexByte(url, '/')+1:]
}

// databaseNow is the name of the database db in this version: the one that is stated, or
// the id.
func databaseNow(t testing.TB, tree any) string {
	t.Helper()
	d, found := load.Definition("caravan.yaml", []byte(textOfTree(t, versioned(t, tree))))
	if len(found) > 0 {
		t.Fatalf("it does not load:\n%s", found.Text())
	}
	if name := d.Definition.Resources["db"].Database; name != nil {
		return *name
	}
	return "db"
}

func TestADatabaseKeepsItsName(t *testing.T) {
	const text = `name: shop
entries: {api: {uses: [db]}}
targets: {dev: {runtime: docker-compose, entries: {api: container}}}
resources:
  db:
    type: db.sql
`
	for _, c := range []struct{ member, row, before string }{
		{"", "database-name-default", "caravan"},
		{"    dbname: ''\n", "database-name-default", "caravan"},
		{"    dbname:\n", "database-name-null", "caravan"},
		{"    dbname: null\n", "database-name-null", "null"},
		{"    dbname: ~\n", "database-name-null", "~"},
	} {
		if got := databaseBefore(t, text+c.member); got != c.before {
			t.Errorf("%q: the database was named %q, want %q", c.member, got, c.before)
		}
		s := checked(t, text+c.member)
		at := slices.IndexFunc(s.found, func(f finding) bool { return f.row.id == c.row })
		if at < 0 || len(s.told[at].offers) != 1 {
			t.Errorf("%q: %q", c.member, labels(s.found))
			continue
		}
		gone := []edit.Edit{}
		if c.member != "" {
			gone = append(gone, remove("/resources/db/dbname")) // what the error beside it asks for
		}
		if got := databaseNow(t, s.next(t, gone).tree); got != "db" {
			t.Errorf("%q: without the edit the database is named %q", c.member, got)
		}
		edits := slices.Clone(s.told[at].offers[0].edits)
		for i, e := range edits {
			if e.Choose { // the author writes the name there was, as the hint says
				edits[i] = e.With(c.before)
			}
		}
		if got := databaseNow(t, s.next(t, append(edits, gone...)).tree); got != c.before {
			t.Errorf("%q: with the edit the database is named %q", c.member, got)
		}
	}
}
