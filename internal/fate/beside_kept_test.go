package fate

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/load"
	"github.com/paulxiep/caravan/internal/resolve"
)

// What an entry gets beside the region of a target is held here to the resolver: an offer is
// kept back where following it ends in a name from two sources and nowhere else, and a notice
// says what the built target gives.

// passingOn has credentials, with which the region of the target comes to an entry with its
// first setting of any kind. Such a target needs something managed.
const passingOn = "targets: {hybrid: {runtime: docker-compose, creds_passthrough: true, region: r, default_composition: cloud-managed, backend: {bucket: b, lock_table: l}}}\n"

// meetsTwice says whether the resolver refuses a file because an entry gets a name twice. It has
// to take the file otherwise, but for the use of the secret "where", which a target of this
// kind does not deliver yet.
func meetsTwice(t *testing.T, text string) bool {
	t.Helper()
	tree := read(t, text).Tree
	loaded, found := load.Definition("caravan.yaml", []byte(textOfTree(t, versioned(t, tree))))
	if len(found) > 0 {
		t.Fatalf("%s does not load:\n%s", text, found.Text())
	}
	services := map[string]any{}
	for id := range mapOf(mapOf(tree)["entries"]) {
		services[id] = map[string]any{"image": "x"}
	}
	in := resolve.Inputs{Compose: &resolve.ComposeFile{Name: "compose.yaml", Data: []byte(textOfTree(t, map[string]any{"services": services}))}}
	twice, refused := false, 0
	for _, d := range resolve.Check(loaded.Definition, in, resolve.EveryTarget()).Diagnostics {
		switch {
		case d.Code == diag.SettingsCollision.String():
			twice = true
		case d.Code == diag.TargetSecretNotDelivered.String() && strings.Contains(d.Message, `"where"`):
			refused++
		case d.Severity == diag.SeverityError:
			t.Fatalf("%s is refused for something else:\n%s", text, d.Text())
		}
	}
	if want := strings.Count(text, "where]"); refused != want {
		t.Errorf("%s: the secret is refused %d times, want %d", text, refused, want)
	}
	return twice
}

// TestOffersThatBringARegion: each file is given with what it becomes once its findings are
// followed, those without an offer by hand.
func TestOffersThatBringARegion(t *testing.T) {
	for _, c := range []struct {
		name, text string
		offers     map[string]int
		followed   string
		twice      bool
	}{
		{"one wagon brings the region, and another one a cache",
			"entries: {api: {}}\nresources: {photos: {type: bucket}, jobs: {type: queue, composition: cloud-managed}, pages: {type: cache}}\nsecrets: {where: {name: AWS_REGION}}\n" +
				"seams: {First: {provider: api, uses: [photos, jobs, where]}, Second: {provider: api, uses: [pages]}}\n" + onPlain,
			map[string]int{"wagon-uses": 1},
			"entries: {api: {uses: [pages]}}\nresources: {photos: {type: bucket}, jobs: {type: queue, composition: cloud-managed}, pages: {type: cache}}\nsecrets: {where: {name: AWS_REGION}}\n" +
				"seams: {First: {provider: api}, Second: {provider: api}}\n" + onPlain,
			false},
		{"a wagon brings the first setting, with credentials",
			"entries: {api: {}}\nresources: {db: {type: db.sql, database: x}}\nsecrets: {where: {name: AWS_REGION}}\nseams: {First: {provider: api, uses: [where]}}\n" + passingOn,
			map[string]int{},
			"entries: {api: {uses: [where]}}\nresources: {db: {type: db.sql, database: x}}\nsecrets: {where: {name: AWS_REGION}}\nseams: {First: {provider: api}}\n" + passingOn,
			true},
		{"a wagon brings the first setting under another name",
			"entries: {api: {}}\nresources: {db: {type: db.sql, database: x}}\nsecrets: {where: {name: PARTNER_TOKEN}}\nseams: {First: {provider: api, uses: [where]}}\n" + passingOn,
			map[string]int{"wagon-uses": 1},
			"entries: {api: {uses: [where]}}\nresources: {db: {type: db.sql, database: x}}\nsecrets: {where: {name: PARTNER_TOKEN}}\nseams: {First: {provider: api}}\n" + passingOn,
			false},
		{"either of two entries can implement a wagon with the secret, and both have the region",
			"entries: {api: {path: a, uses: [db]}, web: {path: a, uses: [db]}}\nresources: {db: {type: db.sql, database: x}}\nsecrets: {where: {path: AWS_REGION}}\nseams: {First: {path: a, uses: [where]}}\n" + passingOn,
			map[string]int{"wagon-path": 1},
			"entries: {api: {path: a, uses: [db, where]}, web: {path: a, uses: [db]}}\nresources: {db: {type: db.sql, database: x}}\nsecrets: {where: {name: AWS_REGION}}\nseams: {First: {provider: api}}\n" + passingOn,
			true},
		{"the same, and the secret brings the region",
			"entries: {api: {path: a}, web: {path: a}}\nresources: {db: {type: db.sql, database: x}}\nsecrets: {where: {path: AWS_REGION}}\nseams: {First: {path: a, uses: [where]}}\n" + passingOn,
			map[string]int{"wagon-path": 1},
			"entries: {api: {path: a, uses: [where]}, web: {path: a}}\nresources: {db: {type: db.sql, database: x}}\nsecrets: {where: {name: AWS_REGION}}\nseams: {First: {provider: api}}\n" + passingOn,
			true},
		{"the same with another name",
			"entries: {api: {path: a, uses: [db]}, web: {path: a, uses: [db]}}\nresources: {db: {type: db.sql, database: x}}\nsecrets: {where: {path: PARTNER_TOKEN}}\nseams: {First: {path: a, uses: [where]}}\n" + passingOn,
			map[string]int{"wagon-path": 1, "secret-path-environment": 1},
			"entries: {api: {path: a, uses: [db, where]}, web: {path: a, uses: [db]}}\nresources: {db: {type: db.sql, database: x}}\nsecrets: {where: {name: PARTNER_TOKEN}}\nseams: {First: {provider: api}}\n" + passingOn,
			false},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := checked(t, "name: shop\n"+c.text)
			offers := map[string]int{}
			for i, f := range s.found {
				if n := len(s.told[i].offers); n > 0 {
					offers[f.row.id] += n
				}
			}
			if fmt.Sprint(offers) != fmt.Sprint(c.offers) {
				t.Errorf("%v are offered, want %v", offers, c.offers)
			}
			if twice := meetsTwice(t, "name: shop\n"+c.followed); twice != c.twice {
				t.Errorf("followed to the end, an entry gets a name twice: %v, want %v", twice, c.twice)
			}
			way, ends := s.toTheEnd(t, 0)
			for _, one := range way {
				heldToNames(t, c.name, one)
			}
			if !ends {
				t.Error("the advice does not come to an end")
			}
		})
	}
}

// TestWagonThatHasTheRegion: a notice says that nothing has to change only where the entry can have
// what its wagon uses.
func TestWagonThatHasTheRegion(t *testing.T) {
	for setting, twice := range map[string]bool{"AWS_REGION": true, "PARTNER_TOKEN": false} {
		rest := "resources: {db: {type: db.sql, database: x}}\nsecrets: {where: {name: " + setting + "}}\n" + passingOn
		s := checked(t, "name: shop\nentries: {api: {path: a, uses: [db]}}\nseams: {First: {path: a, uses: [where]}}\n"+rest)
		at := slices.IndexFunc(s.found, func(f finding) bool { return f.row.id == "entries-default-compose" })
		if at < 0 {
			t.Fatalf("found %q", labels(s.found))
		}
		if hint := s.told[at].hint(); strings.Contains(hint, "nothing has to change") == twice {
			t.Errorf("%s: it says\n  %s", setting, hint)
		}
		if got := meetsTwice(t, "name: shop\nentries: {api: {path: a, uses: [db, where]}}\nseams: {First: {provider: api}}\n"+rest); got != twice {
			t.Errorf("%s: the entry gets it twice: %v, want %v", setting, got, twice)
		}
	}
}

// TestKeysOfAnEntryListed: an entry that is listed gets the two keys of its local bucket, or is said
// not to, whatever is managed beside that.
func TestKeysOfAnEntryListed(t *testing.T) {
	for _, kind := range []string{"db.sql, database: x", "queue", "cache", "search"} {
		for _, how := range []string{"oss-local", "cloud-managed"} {
			s := checked(t, "name: shop\nentries: {api: {uses: [photos, other]}, web: {}}\nresources: {photos: {type: bucket}, other: {type: "+kind+", composition: "+how+"}}\n"+
				"targets: {dev: {runtime: docker-compose, entries: {web: container}}}")
			at := slices.IndexFunc(s.found, func(f finding) bool { return f.row.id == "entry-left-out" })
			if at < 0 || len(s.told[at].offers) != 1 {
				t.Fatalf("%s, %s: found %q", kind, how, labels(s.found))
			}
			now := settingsNow(t, s.next(t, s.told[at].offers[0].edits).tree, "dev", "api")
			gets := strings.Contains(fmt.Sprint(now), "access_key_id")
			if hint := s.told[at].hint(); strings.Contains(hint, besideKeys) == gets {
				t.Errorf("%s, %s: with the keys %v, it says\n  %s", kind, how, gets, hint)
			}
			if gets != (how == "oss-local") {
				t.Errorf("%s, %s: the entry gets %v", kind, how, now)
			}
		}
	}
}

// TestNamesToldBesideAReservedWord: the names that an edit is said to keep are given once every
// offer is followed, also where a queue is provided in a way that the format does not have.
func TestNamesToldBesideAReservedWord(t *testing.T) {
	s := checked(t, "name: shop\nentries: {api: {uses: [assets, jobs]}}\n"+
		"resources: {assets: {type: bucket, composition: oss-local}, archive: {type: bucket}, jobs: {type: queue, composition: by-id}}\n"+
		"targets: {dev: {runtime: docker-compose, default_composition: cloud-managed}}")
	at := slices.IndexFunc(s.found, func(f finding) bool { return f.row.id == "shared-type-name" })
	if at < 0 || len(s.told[at].offers) != 1 {
		t.Fatalf("found %q", labels(s.found))
	}
	_, told, _ := strings.Cut(s.found[at].diagnostic.Message, "the type: ")
	way, ends := s.toTheEnd(t, 0)
	if !ends || told == "" {
		t.Fatalf("it says %q, and the advice ends: %v", s.found[at].diagnostic.Message, ends)
	}
	now := settingsNow(t, way[len(way)-1].tree, "dev", "api")
	for _, name := range strings.Fields(strings.NewReplacer(",", "", " and ", " ").Replace(told)) {
		if now[name] == "" {
			t.Errorf("%s is said to be kept, and the entry gets %v", name, now)
		}
	}
}
