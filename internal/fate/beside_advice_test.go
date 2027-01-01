package fate

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/edit"
)

// listNothing is a file with n targets that list no entry, before one that lists all n.
func listNothing(n int) string {
	return repeatedly("name: shop\nresources: {f: {type: bucket}, q: {type: queue, composition: cloud-managed}}\nentries:\n", "  e#: {uses: [f, q]}\n", n) +
		repeatedly("targets:\n", "  t#: {runtime: docker-compose, entries: {}}\n", n) + repeatedly("  z:\n    runtime: docker-compose\n    entries:\n", "      e#: container\n", n)
}

// toldOnMany is a file in which what is said of a hundred buckets names entries on some of n
// targets.
func toldOnMany(n int) string {
	return repeatedly("name: shop\nresources:\n  q: {type: queue}\n", "  r#: {type: bucket}\n", 100) +
		repeatedly("entries:\n", "  a#: {uses: [r#, q]}\n  b#: {uses: [r#, q]}\n  c#: {uses: [r#]}\n", 100) +
		repeatedly("targets:\n  x: {runtime: docker-compose, composition: {q: cloud-managed}}\n", "  t#: {runtime: docker-compose}\n", n)
}

// TestWorkOfWhatIsTold holds what is said, which is not counted, to the memory of what is counted,
// and the notices to the entries that a target lists.
func TestWorkOfWhatIsTold(t *testing.T) {
	for _, c := range []struct {
		name  string
		text  func(int) string
		sizes []int
		steps int // for each of n, with some for the start
	}{
		{"targets that list nothing", listNothing, []int{1000, 3000}, 100},
		{"entries told of on many targets", toldOnMany, []int{2500, 10_000, 30_000}, 50},
	} {
		for _, n := range c.sizes {
			text := c.text(n)
			if n == c.sizes[0] && formerPlan(text) == nil {
				t.Fatalf("%s: the old format does not take it", c.name)
			}
			took := costOf(t, text)
			t.Logf("%s, %d: %d KB, %d steps, %d KB of memory, %v", c.name, n, len(text)>>10, took.steps, took.bytes>>10, took.took)
			if tooLarge(took.found) || took.steps > 50_000+c.steps*n || took.bytes > 10<<20+uint64(len(text))*100 {
				t.Errorf("%s, %d: %d steps and %d KB of memory for %d KB", c.name, n, took.steps, took.bytes>>10, len(text)>>10)
			}
		}
	}
}

// TestPairsOfMaps: the notices about a bucket are for the entries that a map lists, for all where
// a target has no map, and for none where the map is empty. The maps of two targets that are one
// text stand at one place, so those notices are in the order of the entries.
func TestPairsOfMaps(t *testing.T) {
	const head = "name: shop\nresources: {f: {type: bucket}, q: {type: queue, composition: cloud-managed}}\nentries: {b: {uses: [f, q]}, a: {uses: [f, q]}, c: {}}\ntargets:\n"
	for _, c := range []struct{ name, targets, told, left string }{
		{"no map", "  dev: {runtime: docker-compose}\n", "dev a, dev b", ""},
		{"an empty map", "  dev: {runtime: docker-compose, entries: {}}\n", "", "dev a, dev b"},
		{"a map that is null", "  dev: {runtime: docker-compose, entries: null}\n", "", ""},
		{"a map with one of them", "  dev: {runtime: docker-compose, entries: {b: container, c: container}}\n", "dev b", "dev a"},
		{"each kind of map", "  one: {runtime: docker-compose, entries: {c: container}}\n  two: {runtime: docker-compose}\n  six: {runtime: docker-compose, entries: {a: container}}\n",
			"two a, two b, six a", "one a, one b, six b"},
		{"one text twice", "  one: &t {runtime: docker-compose, entries: {a: container, b: container}}\n  two: *t\n", "one a, one b, two a, two b", ""},
		{"one text twice, with a map that leaves both out", "  one: &t {runtime: docker-compose, entries: {c: container}}\n  two: *t\n", "", "one a, two a, one b, two b"},
	} {
		s := checked(t, head+c.targets)
		got := map[string][]string{}
		for _, f := range s.found {
			got[f.row.id] = append(got[f.row.id], f.names[0]+" "+f.entry)
		}
		for row, want := range map[string]string{"bucket-region": c.told, "bucket-keys": c.told, "entry-left-out": c.left} {
			if told := strings.Join(got[row], ", "); told != want {
				t.Errorf("%s, %s: about %q, want %q", c.name, row, told, want)
			}
		}
	}
}

// TestListingSaysWhatComesBack follows the edit that lists an entry and the one that states the old
// names, in both orders. Before each step, the names that listing brings back are those that the
// advice does not take out, by what the resolver gives.
func TestListingSaysWhatComesBack(t *testing.T) {
	const leaves = "{runtime: docker-compose, entries: {web: container}%s}"
	dev := fmt.Sprintf("targets: {dev: "+leaves+"}\n", "")
	besideManaged := fmt.Sprintf("targets: {dev: "+leaves+", eu: {runtime: docker-compose, default_composition: cloud-managed}}\n", "")
	const two = "resources: {assets: {type: bucket%s}, archive: {type: bucket}, jobs: {type: queue, composition: cloud-managed}}\n"
	for _, c := range []struct{ name, text, api string }{
		{"no other target", fmt.Sprintf(two, "") + dev, "uses: [assets]"},
		{"one name told of for another target", fmt.Sprintf(two, "") + besideManaged, "uses: [assets]"},
		{"the first name stated already", fmt.Sprintf(two, ", settings: {bucket: S3_BUCKET}") + besideManaged, "uses: [assets]"},
		{"all but the first name stated", fmt.Sprintf(two, ", settings: {endpoint: S3_ENDPOINT_URL, region: AWS_REGION, access_key_id: AWS_ACCESS_KEY_ID, secret_access_key: AWS_SECRET_ACCESS_KEY}") + dev, "uses: [assets]"},
		{"beside a managed queue", fmt.Sprintf(two, "") + besideManaged, "uses: [assets, jobs]"},
		{"a region that the target states", fmt.Sprintf(two, "") + fmt.Sprintf("targets: {dev: "+leaves+"}\n", ", region: us-east-1"), "uses: [assets, jobs]"},
		{"two databases", "resources: {db: {type: db.sql, database: a}, two: {type: db.sql, database: b}}\n" + dev, "uses: [db]"},
		{"two queues, one by a trigger", "resources: {jobs: {type: queue}, more: {type: queue}, hits: {type: cache}, misses: {type: cache}}\n" + dev, "uses: [hits], triggers: [{queue: {from: jobs}}]"},
		{"the only bucket", "resources: {assets: {type: bucket}}\n" + dev, "uses: [assets]"},
	} {
		text := "name: shop\nentries: {api: {" + c.api + "}, web: {}}\n" + c.text
		before := formerSettings(t, text, "dev", "api")
		if len(before) == 0 {
			t.Fatalf("%s: the old compiler gave the entry nothing", c.name)
		}
		for _, first := range []string{"entry-left-out", "shared-type-name"} {
			t.Run(c.name+", first "+first, func(t *testing.T) {
				s := checked(t, text)
				offered := func(row string) []edit.Edit {
					i := slices.IndexFunc(s.found, func(f finding) bool { return f.row.id == row && (row != "entry-left-out" || f.names[0] == "dev") })
					if i < 0 || len(s.told[i].offers) == 0 {
						return nil
					}
					if row == "entry-left-out" {
						now, hint := settingsNow(t, s.next(t, s.told[i].offers[0].edits).tree, "dev", "api"), s.told[i].hint()
						for name := range before {
							_, back := now[name]
							taken := strings.Contains(hint, quote(name)) || strings.Contains(name, "ACCESS_KEY") && strings.Contains(hint, besideKeys)
							if back == taken {
								t.Errorf("listing brings back %s: %v, and it says\n  %s", name, back, hint)
							}
						}
					}
					return s.told[i].offers[0].edits
				}
				rows := []string{first, "entry-left-out", "shared-type-name"}
				for range 2 {
					for _, row := range rows {
						if edits := offered(row); edits != nil {
							s = s.next(t, edits)
						}
					}
				}
				left := lacks(settingsNow(t, s.tree, "dev", "api"), before)
				if strings.Contains(c.api, "assets, jobs") {
					left = slices.DeleteFunc(left, func(name string) bool { return strings.Contains(engineKeys, name) })
				}
				if len(left) > 0 {
					t.Errorf("with both edits the entry lacks %q", left)
				}
			})
		}
	}
}

// TestWhoseRegion holds the words for the region of an entry to who gives it, and where.
func TestWhoseRegion(t *testing.T) {
	const (
		cloud  = "region: r, default_composition: cloud-managed, backend: {bucket: b, lock_table: l, region: r, key: k}"
		hybrid = "hybrid: {runtime: docker-compose, creds_passthrough: true, " + cloud + "}"
		ofDB   = "entries: {api: {uses: [db, where]}, web: {}}\nresources: {db: {type: db.sql, database: x}}\nsecrets: {where: {name: AWS_REGION}}\n"
		gets   = "entries: {api: {uses: [assets, jobs, where]}}\n"
	)
	many := repeatedly("targets:\n", "  t#: {runtime: docker-compose}\n", 15)
	for _, c := range []struct{ name, text, row, says string }{
		{"a runtime, and another target gives it", ofDB + "targets: {prod: {runtime: fargate, " + cloud + ", entries: {api: container}}, " + hybrid + "}\n",
			"runtime-fargate", `from the region of the target "hybrid" and`},
		{"an entry to list, and another target gives it", ofDB + "targets: {dev: {runtime: docker-compose, entries: {web: container}}, " + hybrid + "}\n",
			"entry-left-out", `the region of the target "hybrid"`},
		{"one target that states it", gets + twoBuckets + secretPath("AWS_REGION") + withRegion,
			"secret-path-environment", `already gets that name from the region of the target, and`},
		{"one target that does not", gets + twoBuckets + secretPath("AWS_REGION") + onPlain,
			"secret-path-environment", `already gets that name from ` + ofCaller + `, and`},
		{"two that are alike but for it", gets + twoBuckets + secretPath("AWS_REGION") + "targets: {eu: {runtime: docker-compose, region: eu-west-1}, dev: {runtime: docker-compose}}\n",
			"secret-path-environment", `the region of the target "eu" or the one that whoever runs the compose file supplies on the target "dev"`},
		{"two that do not state it", gets + twoBuckets + secretPath("AWS_REGION") + "targets: {one: {runtime: docker-compose}, dev: {runtime: docker-compose}}\n",
			"secret-path-environment", ofCaller + ` on the targets "dev" and "one"`},
		{"more than are listed", gets + twoBuckets + secretPath("AWS_REGION") + many,
			"secret-path-environment", ofCaller + ` on some targets`},
		{"no target has the entry", gets[:len(gets)-2] + ", web: {}}\n" + twoBuckets + secretPath("AWS_REGION") + "targets: {eu: {runtime: docker-compose, region: r, entries: {web: container}}, dev: {runtime: docker-compose, entries: {web: container}}}\n",
			"secret-path-environment", `the region of the target "eu" or the one that whoever runs the compose file supplies on the target "dev" can give it that name`},
		{"a change that brings it, on some target", "entries: {api: {uses: [assets, where]}}\n" + itsWagon + twoBuckets + "secrets: {where: {name: AWS_REGION}}\ntargets: {eu: {runtime: docker-compose, region: r}, dev: {runtime: docker-compose}}\n",
			"wagon-uses", "from the region of a target or of whoever runs it, and"},
	} {
		s := checked(t, "name: shop\n"+c.text)
		i := slices.IndexFunc(s.found, func(f finding) bool { return f.row.id == c.row })
		if i < 0 {
			t.Errorf("%s: found %q", c.name, labels(s.found))
		} else if hint := s.told[i].hint(); !strings.Contains(hint, c.says) {
			t.Errorf("%s: it says\n  %s\nand not\n  %s", c.name, hint, c.says)
		}
	}

	// What is said of the names of a resource is held to where the region of each target is from.
	text := "name: shop\nentries: {api: {uses: [assets, jobs]}, solo: {uses: [assets]}}\n" + twoBuckets + "targets: {eu: {runtime: docker-compose, region: eu-west-1}, dev: {runtime: docker-compose}, us: {runtime: docker-compose, region: ''}}\n"
	s := checked(t, text)
	i := slices.IndexFunc(s.found, func(f finding) bool { return f.row.id == "shared-type-name" })
	hint := s.told[i].hint()
	for _, says := range []string{`the entry "api" on the target "eu" has the region of the target under that name`, `the entry "api" on the targets "dev" and "us" has the region from whoever runs the compose file under that name`} {
		if !strings.Contains(hint, says) {
			t.Errorf("it says\n  %s\nand not\n  %s", hint, says)
		}
	}
	all := given(t, s.next(t, []edit.Edit{{Action: edit.Remove, Pointer: "/targets/us/region"}}).tree)
	for target, want := range map[string]string{"eu": `{"literal":"eu-west-1"}`, "dev": caller, "us": caller} {
		if got := all["api@"+target]["AWS_REGION"]; got != want {
			t.Errorf("on %s the region is from %s, want %s", target, got, want)
		}
	}
}

// TestEmptyRegionIsNone: a region that is written and empty is one that is not stated. It has one
// edit, which the notice about the bucket offers, or the one about the backend where there is one.
func TestEmptyRegionIsNone(t *testing.T) {
	for _, empty := range []string{"null", "''"} {
		for _, backed := range []bool{false, true} {
			more, offers, value := "", "bucket-region", "us-east-1"
			if backed {
				more, offers, value = ", backend: {bucket: b, lock_table: l, region: r, key: k}", "backend-lacks-region", "eu-west-1"
			}
			name := "region: " + empty + more
			text := fmt.Sprintf(besideOnPlain, "", ", region: "+empty+more)
			if formerPlan(text) == nil {
				t.Errorf("%s: the old format does not take it", name)
			}
			s := checked(t, text)
			edits := 0
			for i, f := range s.found {
				for _, o := range s.told[i].offers {
					if o.edits[0].Pointer != "/targets/dev/region" {
						continue
					}
					if edits++; f.row.id != offers || len(o.edits) != 1 || !backed && textOfTree(t, o.edits) != textOfTree(t, []edit.Edit{set("/targets/dev/region", value)}) {
						t.Errorf("%s: %s offers %v", name, f.row.id, o.edits)
					}
				}
			}
			if edits != 1 {
				t.Errorf("%s: %d edits of the region", name, edits)
			}
			after := s.next(t, []edit.Edit{set("/targets/dev/region", value)})
			if got := settingsNow(t, after.tree, "dev", "api")["AWS_REGION"]; got != `{"literal":"`+value+`"}` {
				t.Errorf("%s: with the edit the region is from %s", name, got)
			}
			if slices.ContainsFunc(after.found, func(f finding) bool { return f.row.id == "backend-lacks-region" }) {
				t.Errorf("%s: the edit of the region leaves %q", name, labels(after.found))
			}
		}
	}
}
