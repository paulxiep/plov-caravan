package fate

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/edit"
	"github.com/paulxiep/caravan/internal/load"
	"github.com/paulxiep/caravan/internal/resolve"
)

// What advice says of many entries, and of names that stay as they are, is held here to what the
// old compiler gave and what the resolver gives. The checks of the replay that let something pass
// are held to what they are to let pass.

// followOne follows the one offer of a row, and returns what was said and what each entry gains.
func followOne(t *testing.T, text, row string) (hint string, gains map[string]string, s step) {
	t.Helper()
	s = checked(t, text)
	i := slices.IndexFunc(s.found, func(f finding) bool { return f.row.id == row })
	if i < 0 || len(s.told[i].offers) != 1 {
		t.Fatalf("found %q in\n%s", labels(s.found), text)
	}
	after := s.next(t, s.told[i].offers[0].edits)
	return s.told[i].hint(), gained(given(t, s.tree), given(t, after.tree)), s
}

// TestEachOutcomeIsTold: how many entries have one outcome does not hide those that have another.
func TestEachOutcomeIsTold(t *testing.T) {
	const keys = `"AWS_ACCESS_KEY_ID" and "AWS_SECRET_ACCESS_KEY"`
	for _, before := range []int{9, 10, 11, 12, 13, 30} {
		for _, oneHasQueue := range []bool{false, true} {
			t.Run(fmt.Sprintf("%d before, the queue at the last alone %v", before, oneHasQueue), func(t *testing.T) {
				last := fmt.Sprintf("e%02d", before)
				var text strings.Builder
				text.WriteString("name: shop\nresources: {assets: {type: bucket}, archive: {type: bucket}, jobs: {type: queue, composition: cloud-managed}}\ntargets: {dev: {runtime: docker-compose}}\nentries:\n")
				var many []string
				for i := range before + 1 {
					id, uses := fmt.Sprintf("e%02d", i), "assets"
					if id != last {
						many = append(many, `the entry "`+id+`"`)
					}
					if (id == last) == oneHasQueue {
						uses += ", jobs"
					}
					fmt.Fprintf(&text, "  %s: {uses: [%s]}\n", id, uses)
				}
				crowd := "some entries"
				if before <= 10 {
					crowd = strings.Join(many[:before-1], ", ") + " and " + many[before-1]
				}
				gets, not, none, has := `the entry "`+last+`"`, crowd, "get none of them", "have"
				if oneHasQueue {
					gets, not, none, has = crowd, `the entry "`+last+`"`, "gets none of them", "has"
				}
				hint, gains, _ := followOne(t, text.String(), "shared-type-name")
				for _, says := range []string{
					`"AWS_REGION" goes to ` + gets + ", while " + not + " " + has + " the region from whoever runs the compose file under that name either way",
					keys + " go to " + gets + ", while " + not + " " + none + " either way",
				} {
					if !strings.Contains(hint, says) {
						t.Errorf("it says\n  %s\nand not\n  %s", hint, says)
					}
				}
				for at, names := range gains {
					if both := strings.Contains(names, "AWS_REGION") && strings.Contains(names, "AWS_SECRET_ACCESS_KEY"); both != (strings.HasPrefix(at, last+"@") != oneHasQueue) {
						t.Errorf("%s gains %s", at, names)
					}
				}
			})
		}
	}
}

// TestOutcomesOfTwoNamesDiffer: two names that many entries get are told of together only where it
// is the same entries.
func TestOutcomesOfTwoNamesDiffer(t *testing.T) {
	text := repeatedly("name: shop\nresources: {assets: {type: bucket}, archive: {type: bucket}, jobs: {type: queue, composition: cloud-managed}, box: {type: cache, composition: cloud-managed}}\ntargets: {dev: {runtime: docker-compose}}\nentries:\n",
		"  a#: {uses: [assets]}\n  b#: {uses: [assets, jobs]}\n", 14) + "  z: {uses: [assets, box]}\n"
	hint, gains, _ := followOne(t, text, "shared-type-name")
	if !strings.Contains(gains["z@dev"], "AWS_REGION") || strings.Contains(gains["z@dev"], "ACCESS_KEY") {
		t.Fatalf("z gains %q", gains["z@dev"])
	}
	if !strings.Contains(hint, `; "AWS_REGION" goes to some entries, while some entries have`) || !strings.Contains(hint, `; "AWS_ACCESS_KEY_ID" and "AWS_SECRET_ACCESS_KEY" go to some entries, while some entries get none`) {
		t.Errorf("it says\n  %s", hint)
	}
}

// TestNamesThatStay: a name that follows from the id of the resource can be the old one, and is
// then neither lost nor offered. A name that the old format never gave was not read.
func TestNamesThatStay(t *testing.T) {
	const (
		out     = "targets: {dev: {runtime: docker-compose, entries: {web: container}}}\n"
		managed = "targets: {dev: {runtime: docker-compose, default_composition: cloud-managed, entries: {web: container}}}\n"
		all     = "targets: {dev: {runtime: docker-compose}}\n"
		renames = "what it read as "
	)
	for _, c := range []struct{ name, resources, uses, targets, lost string }{
		{"a queue", "{queue: {type: queue}, archive: {type: queue}}", "queue", out, ""},
		{"the other queue", "{queue: {type: queue}, archive: {type: queue}}", "archive", out, "QUEUE_URL"},
		{"a bucket whose keys and region stay", "{aws: {type: bucket}, archive: {type: bucket}}", "aws", out, "S3_ENDPOINT_URL"},
		{"any bucket", "{assets: {type: bucket}, archive: {type: bucket}}", "assets", out, "AWS_ACCESS_KEY_ID AWS_REGION AWS_SECRET_ACCESS_KEY S3_ENDPOINT_URL"},
		{"a managed bucket", "{assets: {type: bucket}, archive: {type: bucket}}", "assets", managed, "S3_BUCKET"},
		{"a bucket named for its type", "{s3: {type: bucket}, archive: {type: bucket}}", "s3", managed, ""},
		{"a stated name beside an old one that would stay", "{queue: {type: queue, settings: {url: OTHER}}, archive: {type: queue}}", "queue", out, "QUEUE_URL"},
	} {
		text := "name: shop\nresources: " + c.resources + "\nentries: {api: {uses: [" + c.uses + "]}, web: {}}\n"
		t.Run(c.name+", listed", func(t *testing.T) {
			hint, _, s := followOne(t, text+c.targets, "entry-left-out")
			i := slices.IndexFunc(s.found, func(f finding) bool { return f.row.id == "entry-left-out" })
			after := s.next(t, s.told[i].offers[0].edits)
			if got := strings.Join(lacks(settingsNow(t, after.tree, "dev", "api"), formerSettings(t, text+c.targets, "dev", "api")), " "); got != c.lost {
				t.Fatalf("the entry lacks %q, want %q", got, c.lost)
			}
			_, told, _ := strings.Cut(hint, renames)
			told, _, _ = strings.Cut(told, " then has")
			for _, name := range []string{"QUEUE_URL", "S3_BUCKET", "S3_ENDPOINT_URL", "AWS_REGION", "AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY"} {
				if says := strings.Contains(told, quote(name)); says != slices.Contains(strings.Fields(c.lost), name) {
					t.Errorf("of %s it says %v:\n  %s", name, says, hint)
				}
			}
			if c.lost == "" && strings.Contains(hint, renames) {
				t.Errorf("it says\n  %s", hint)
			}
		})
	}
	for _, c := range []struct{ name, resources, uses, lost string }{
		{"a queue", "{queue: {type: queue}, archive: {type: queue}}", "queue", ""},
		{"a bucket whose keys and region stay", "{aws: {type: bucket}, archive: {type: bucket}}", "aws", "S3_BUCKET and S3_ENDPOINT_URL"},
		{"any bucket", "{assets: {type: bucket}, archive: {type: bucket}}", "assets", "S3_BUCKET, S3_ENDPOINT_URL, AWS_REGION, AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY"},
	} {
		t.Run(c.name+", used", func(t *testing.T) {
			text := "name: shop\nresources: " + c.resources + "\nentries: {api: {uses: [" + c.uses + "]}, web: {}}\n" + all
			s := checked(t, text)
			i := slices.IndexFunc(s.found, func(f finding) bool { return f.row.id == "shared-type-name" && f.names[0] == c.uses })
			if i < 0 {
				if c.lost != "" {
					t.Errorf("found %q", labels(s.found))
				}
				return
			}
			if message := s.found[i].diagnostic.Message; c.lost == "" || !strings.HasSuffix(message, ": "+c.lost) {
				t.Errorf("it says %q, want %q", message, c.lost)
			}
			before := given(t, s.tree)
			now := given(t, s.next(t, s.told[i].offers[0].edits).tree)
			if got := gained(before, now)["api@dev"]; len(strings.Fields(got)) != strings.Count(strings.ReplaceAll(c.lost, " and ", ", "), ", ")+1 {
				t.Errorf("the edit gives %q, and it says %q", got, c.lost)
			}
		})
	}
}

// TestANameThatStaysIsReserved: a name that a resource has by its id is still not offered to
// another one that the same entry gets.
func TestANameThatStaysIsReserved(t *testing.T) {
	const text = "name: shop\nresources: {queue: {type: queue}, archive: {type: queue}}\nentries: {api: {uses: [queue, archive]}, web: {uses: [archive]}}\ntargets: {dev: {runtime: docker-compose}}\n"
	s := checked(t, text)
	i := slices.IndexFunc(s.found, func(f finding) bool { return f.row.id == "shared-type-name" && f.names[0] == "archive" })
	if i < 0 || len(s.told[i].offers) != 0 {
		t.Errorf("found %q", labels(s.found))
	}
	apart := checked(t, strings.Replace(text, "[queue, archive]", "[queue]", 1))
	i = slices.IndexFunc(apart.found, func(f finding) bool { return f.row.id == "shared-type-name" })
	if i < 0 || len(apart.told[i].offers) != 1 {
		t.Fatalf("found %q", labels(apart.found))
	}
	if after := apart.next(t, apart.told[i].offers[0].edits); len(severalOf(originsOf(t, after.tree))) > 0 {
		t.Errorf("%v", severalOf(originsOf(t, after.tree)))
	}
}

// TestWhatRestoresLess: names may be missing after the advice was followed one by one only where
// nobody is left that would get them.
func TestWhatRestoresLess(t *testing.T) {
	file := func(settings, a, dev, more string) any {
		return read(t, "resources: {db: {type: db.sql"+settings+"}, two: {type: db.sql}}\nentries: {a: {"+a+"}, b: {uses: [db]}, c: {}}\ntargets: {dev: {runtime: docker-compose, entries: {"+dev+"}}"+more+"}\n").Tree
	}
	const named, uses, trigger = ", settings: {url: DATABASE_URL}", "uses: [db]", "triggers: [{queue: {from: db}}]"
	for _, c := range []struct {
		name                    string
		a, before, after, other string
		want                    bool
	}{
		{"the last one that gets it goes", uses, "a: container, c: container", "c: container", "", true},
		{"another one is left", uses, "a: container, b: container", "b: container", "", false},
		{"the same one is left on another target", uses, "a: container, c: container", "c: container", ", eu: {runtime: docker-compose, entries: {a: container}}", false},
		{"another target has every entry", uses, "a: container, c: container", "c: container", ", eu: {runtime: docker-compose}", false},
		{"nobody got it before", uses, "c: container", "c: container", "", false},
		{"it is left by a trigger", trigger, "a: container, c: container", "a: container", "", false},
	} {
		before, less, more := file("", c.a, c.before, c.other), file("", c.a, c.after, c.other), file(named, c.a, c.after, c.other)
		if got := restoresLess(before, less, more); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
		if restoresLess(before, more, less) {
			t.Errorf("%s: it takes a name that only the first has", c.name)
		}
	}
	// The entry stays on a compose file that a bucket of somebody else is used with. That has the name
	// of the bucket and not its region, so only the region has nobody left.
	bucket := func(settings, prod string) any {
		return read(t, "resources: {a: {type: bucket, composition: cloud-managed"+settings+"}, b: {type: bucket}}\nentries: {api: {uses: [a]}, c: {}}\n"+
			"targets: {dev: {runtime: docker-compose}, prod: {runtime: aws, region: r, entries: {"+prod+"}}}\n").Tree
	}
	first := bucket("", "api: container, c: container")
	if !restoresLess(first, bucket(", settings: {bucket: S3_BUCKET}", "c: container"), bucket(", settings: {bucket: S3_BUCKET, region: AWS_REGION}", "c: container")) {
		t.Error("it does not take a region that nobody gets any more")
	}
	if restoresLess(first, bucket(", settings: {region: AWS_REGION}", "c: container"), bucket(", settings: {bucket: S3_BUCKET, region: AWS_REGION}", "c: container")) {
		t.Error("it takes the name of a bucket that an entry on another target still gets")
	}
	before, more := file("", uses, "a: container, c: container", ""), file(named, uses, "c: container", "")
	if restoresLess(before, file("", uses, "a: container", ""), more) || restoresLess(before, file(", database: x", uses, "c: container", ""), more) {
		t.Error("it takes files that differ in more than names")
	}
}

// TestWhatWasMetBefore: a collision is an old one only where the entry that has it had it. The
// serving side of a wagon runs the code of its provider, and the resolver says which that is.
func TestWhatWasMetBefore(t *testing.T) {
	const text = "name: shop\nentries: {api: {path: a, language: python, uses: [jobs, more]}, web: {path: a, language: python}, other: {path: c, language: python}}\n" +
		"seams: {Notify: {provider: api, interface: x, callers: [web]}}\n" +
		"resources: {jobs: {type: queue, settings: {url: QUEUE_URL}}, more: {type: queue, settings: {url: QUEUE_URL}}}\n" +
		"targets: {dev: {runtime: docker-compose, entries: {web: container}, seams: {Notify: container}}}\n"
	loaded, found := load.Definition("caravan.yaml", []byte(textOfTree(t, versioned(t, read(t, text).Tree))))
	if len(found) > 0 {
		t.Fatal(found.Text())
	}
	in := resolve.Inputs{Compose: &resolve.ComposeFile{Name: "compose.yaml", Data: []byte("services: {api: {image: x}, web: {image: x}, other: {image: x}}\n")}}
	result := resolve.Check(loaded.Definition, in, resolve.EveryTarget())
	i := slices.IndexFunc(result.Findings, func(f resolve.Finding) bool {
		return f.Code == diag.SettingsCollision && f.Subject.Kind == resolve.OfWagon
	})
	if i < 0 {
		t.Fatalf("no wagon has a name twice:\n%s", result.Diagnostics.Text())
	}
	wagon := result.Findings[i].Subject
	jobs, more := origin{"resources", "jobs", "url"}, origin{"resources", "more", "url"}
	once, twice := map[string][]origin{"QUEUE_URL": {jobs}}, map[string][]origin{"QUEUE_URL": {jobs, more}}
	of := func(kind resolve.Kind, id string) resolve.Subject {
		return resolve.Subject{Kind: kind, ID: id, Part: wagon.Part}
	}
	for _, c := range []struct {
		name       string
		about      resolve.Subject
		api, other map[string][]origin
		want       bool
	}{
		{"the provider had it", wagon, twice, once, true},
		{"an entry apart had it, and the provider not", wagon, once, twice, false},
		{"nobody had it", wagon, once, once, false},
		{"nothing says who provides it", of(resolve.OfWagon, "Nothing"), twice, twice, false},
		{"the entry had it", of(resolve.OfEntry, "api"), twice, once, true},
		{"another entry had it", of(resolve.OfEntry, "api"), once, twice, false},
		{"it is about a resource", of(resolve.OfResource, "jobs"), twice, twice, false},
	} {
		if got := metBefore(map[string]map[string][]origin{"api": c.api, "other": c.other}, result.Facts, c.about); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
	if metBefore(map[string]map[string][]origin{"api": twice}, nil, wagon) {
		t.Error("it takes a wagon without the facts of the definition")
	}
}

// manyOfOne is a file with n entries that use one bucket, half of them beside a managed queue.
func manyOfOne(n int) string {
	return repeatedly("name: shop\nresources: {assets: {type: bucket}, archive: {type: bucket}, jobs: {type: queue, composition: cloud-managed}}\ntargets: {dev: {runtime: docker-compose}}\nentries:\n",
		"  a#: {uses: [assets]}\n  b#: {uses: [assets, jobs]}\n", n/2)
}

// manyThatDiffer is a file with n entries that use one bucket, on n targets of which no two provide
// all queues in the same way.
func manyThatDiffer(n int) string {
	return repeatedly("name: shop\nresources:\n  assets: {type: bucket}\n  archive: {type: bucket}\n", "  q#: {type: queue}\n", n) +
		repeatedly("entries:\n", "  e#: {uses: [assets, q#]}\n", n) +
		repeatedly("targets:\n", "  t#: {runtime: docker-compose, composition: {q#: cloud-managed}}\n", n)
}

// TestOneRegionOfTwoBuckets: all buckets of an entry have one region on a target, so where one of
// them gives it under the old name, no other one has lost that name. Another entry, which has only
// the other bucket, can have lost it all the same.
func TestOneRegionOfTwoBuckets(t *testing.T) {
	const name = "AWS_REGION"
	for _, c := range []struct {
		first, id string
		lost      bool
	}{
		{"aws: {type: bucket}", "aws", false},
		{"assets: {type: bucket, settings: {region: AWS_REGION}}", "assets", false},
		{"assets: {type: bucket}", "assets", true},
	} {
		for _, apart := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, an entry apart %v", c.first, apart), func(t *testing.T) {
				entry, listed := "", ""
				if apart {
					entry, listed = ", only: {uses: [archive]}", ", only: container"
				}
				text := "name: shop\nresources: {" + c.first + ", archive: {type: bucket}}\nentries: {api: {uses: [" + c.id + ", archive]}, web: {}" + entry + "}\n" +
					"targets: {dev: {runtime: docker-compose, entries: {web: container" + listed + "}}}\n"
				s := checked(t, text)
				i := slices.IndexFunc(s.found, func(f finding) bool { return f.row.id == "entry-left-out" })
				if i < 0 || len(s.told[i].offers) != 1 {
					t.Fatalf("found %q", labels(s.found))
				}
				after := s.next(t, s.told[i].offers[0].edits)
				before := formerSettings(t, text, "dev", "api")
				if got := slices.Contains(lacks(settingsNow(t, after.tree, "dev", "api"), before), name); got != c.lost {
					t.Fatalf("the entry lacks it: %v", got)
				}
				_, told, _ := strings.Cut(s.told[i].hint(), "what it read as ")
				if got := strings.Contains(told, quote(name)); got != c.lost {
					t.Errorf("listing it says %v of the name:\n  %s", got, s.told[i].hint())
				}
				// The same of the bucket, held to what stating the name there brings each entry.
				stated := after.next(t, []edit.Edit{set(at("resources", "archive", "settings"), map[string]any{"region": name})})
				gains := gained(given(t, after.tree), given(t, stated.tree))
				if api, only := strings.Contains(gains["api@dev"], name), strings.Contains(gains["only@dev"], name); api != c.lost || only != apart {
					t.Fatalf("stating it brings %v", gains)
				}
				i = slices.IndexFunc(after.found, func(f finding) bool { return f.row.id == "shared-type-name" && f.names[0] == "archive" })
				if i < 0 {
					t.Fatalf("found %q", labels(after.found))
				}
				if got := strings.Contains(after.found[i].diagnostic.Message, name); got != (c.lost || apart) {
					t.Errorf("the bucket says %v of the name:\n  %s", got, after.found[i].diagnostic.Message)
				}
			})
		}
	}
}
