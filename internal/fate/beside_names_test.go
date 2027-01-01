package fate

import (
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"
)

// Two buckets are declared and one is used, beside a queue that whoever runs the compose file
// supplies.
const (
	ofCaller   = "the region that whoever runs the compose file supplies"
	twoBuckets = "resources: {assets: {type: bucket}, archive: {type: bucket}, jobs: {type: queue, composition: cloud-managed}}\n"
	oneQueue   = "resources: {jobs: {type: queue, composition: cloud-managed}}\n"
	onPlain    = "targets: {dev: {runtime: docker-compose}}\n"
	withRegion = "targets: {dev: {runtime: docker-compose, region: us-east-1}}\n"
	withKeys   = "targets: {dev: {runtime: docker-compose, creds_passthrough: true, region: eu-west-1, backend: {bucket: b, lock_table: l}}}\n"
	itsWagon   = "seams: {Render: {provider: api, uses: [jobs]}}\n"
)

func secretPath(path string) string { return "secrets: {where: {path: " + path + "}}\n" }

const (
	pathIsName = `; "name" is the setting that a secret from the environment is read and delivered under: a setting name, which is a capital letter or "_", then capital letters, digits or "_"`
	onlyOne    = ", and an entry can have a name from one source only: "
	oneChanges = "decide which of these bindings changes"
	reads      = "decide which of them the code reads under that name"
	renames    = `rename "path" to "name"`
)

// reserved are files where an entry gets the region of a target, or can, or has a bucket that
// can give a name, and something else is to have that name. offers has every row that offers
// something, with how much, and hints the whole hint of some.
var reserved = []struct {
	name, text string
	offers     map[string]int
	hints      map[string]string
}{
	{"a key of a bucket beside a managed queue",
		"entries: {api: {uses: [photos, jobs, where]}}\nresources: {photos: {type: bucket}, jobs: {type: queue, composition: cloud-managed}}\n" + secretPath("AWS_ACCESS_KEY_ID") + onPlain,
		map[string]int{"bucket-region": 1},
		map[string]string{"secret-path-environment": `the entry "api" would get one setting name from the secret "where", and the resource "photos" can give it that name` + onlyOne + oneChanges + pathIsName}},
	{"the same with all of it local",
		"entries: {api: {uses: [photos, jobs, where]}}\nresources: {photos: {type: bucket}, jobs: {type: queue}}\n" + secretPath("AWS_ACCESS_KEY_ID") + onPlain,
		map[string]int{},
		map[string]string{"secret-path-environment": `the entry "api" would get one setting name from the secret "where", and it already gets that name from the resource "photos"` + onlyOne + oneChanges + pathIsName}},
	{"a key, and the map leaves the entry out",
		"entries: {api: {uses: [assets, where]}, web: {}}\n" + twoBuckets + secretPath("AWS_ACCESS_KEY_ID") + "targets: {dev: {runtime: docker-compose, entries: {web: container}}}",
		map[string]int{"entry-left-out": 1},
		map[string]string{"secret-path-environment": `the entry "api" would get one setting name from the resource "assets" and from the secret "where"` + onlyOne + reads + pathIsName}},
	{"the same once the entry is listed",
		"entries: {api: {uses: [assets, where]}, web: {}}\n" + twoBuckets + secretPath("AWS_ACCESS_KEY_ID") + "targets: {dev: {runtime: docker-compose, entries: {api: container, web: container}}}",
		map[string]int{},
		map[string]string{"secret-path-environment": `the entry "api" would get one setting name from the resource "assets" and from the secret "where"` + onlyOne + reads + pathIsName}},

	{"the region beside a managed queue",
		"entries: {api: {uses: [assets, jobs, where]}}\n" + twoBuckets + secretPath("AWS_REGION") + onPlain,
		map[string]int{"bucket-region": 1, "shared-type-name": 1},
		map[string]string{"secret-path-environment": `the entry "api" would get one setting name from the secret "where", and it already gets that name from ` + ofCaller + `` + onlyOne + oneChanges + pathIsName}},
	{"the same once the region is stated",
		"entries: {api: {uses: [assets, jobs, where]}}\n" + twoBuckets + secretPath("AWS_REGION") + withRegion,
		map[string]int{"shared-type-name": 1},
		map[string]string{"secret-path-environment": `the entry "api" would get one setting name from the secret "where", and it already gets that name from the region of the target` + onlyOne + oneChanges + pathIsName}},
	{"the region with credentials",
		"entries: {api: {uses: [jobs, where]}}\n" + oneQueue + secretPath("AWS_REGION") + withKeys,
		map[string]int{},
		map[string]string{"secret-path-environment": `the entry "api" would get one setting name from the secret "where", and it already gets that name from the region of the target` + onlyOne + oneChanges + pathIsName}},
	{"the region with credentials and nothing but the secret",
		"entries: {api: {uses: [where]}}\n" + secretPath("AWS_REGION") + withKeys,
		map[string]int{},
		map[string]string{"secret-path-environment": `the entry "api" would get one setting name from the secret "where", and it already gets that name from the region of the target` + onlyOne + oneChanges + pathIsName}},
	{"the region beside a queue that a trigger names",
		"entries: {api: {uses: [assets, where], triggers: [{queue: {from: jobs}}]}}\n" + twoBuckets + secretPath("AWS_REGION") + onPlain,
		map[string]int{"bucket-region": 1, "shared-type-name": 1},
		map[string]string{"secret-path-environment": `the entry "api" would get one setting name from the secret "where", and it already gets that name from ` + ofCaller + `` + onlyOne + oneChanges + pathIsName}},
	{"the region, and the map leaves the entry out",
		"entries: {api: {uses: [assets, jobs, where]}, web: {}}\n" + twoBuckets + secretPath("AWS_REGION") + "targets: {dev: {runtime: docker-compose, entries: {web: container}}}",
		map[string]int{"entry-left-out": 1},
		map[string]string{
			"secret-path-environment": `the entry "api" would get one setting name from the secret "where", and ` + ofCaller + ` can give it that name` + onlyOne + oneChanges + pathIsName,
			"entry-left-out":          `list it as "container" to keep them, which also gives it the settings of its wagons; the two access keys of its local bucket do not come back by any edit of the definition, because it also uses a managed resource; what it read as "S3_ENDPOINT_URL" then has another name, because its resource is not the only one of its type, unless "settings" of the resource state the old one; whatever it asks for then counts on this target too, and is refused where it is not supported yet; a map that is stated is now the whole list of the target's entries`,
		}},

	{"another name beside a managed queue",
		"entries: {api: {uses: [assets, jobs, where]}}\n" + twoBuckets + secretPath("PARTNER_TOKEN") + onPlain,
		map[string]int{"bucket-region": 1, "shared-type-name": 1, "secret-path-environment": 1},
		map[string]string{"secret-path-environment": renames}},
	{"another name with credentials",
		"entries: {api: {uses: [jobs, where]}}\n" + oneQueue + secretPath("PARTNER_TOKEN") + withKeys,
		map[string]int{"secret-path-environment": 1},
		map[string]string{"secret-path-environment": renames}},
	{"another name with credentials and nothing but the secret",
		"entries: {api: {uses: [where]}}\n" + secretPath("PARTNER_TOKEN") + withKeys,
		map[string]int{"secret-path-environment": 1},
		map[string]string{"secret-path-environment": renames}},
	{"a managed queue without a bucket",
		"entries: {api: {uses: [jobs, where]}}\n" + oneQueue + secretPath("AWS_REGION") + onPlain,
		map[string]int{"secret-path-environment": 1},
		map[string]string{"secret-path-environment": renames}},

	{"a second entry with the bucket alone",
		"entries: {api: {uses: [assets, jobs]}, solo: {uses: [assets]}}\n" + twoBuckets + onPlain,
		map[string]int{"bucket-region": 1, "shared-type-name": 1},
		map[string]string{"shared-type-name": `state under "settings" of the resource "bucket" as "S3_BUCKET", "endpoint" as "S3_ENDPOINT_URL", "region" as "AWS_REGION", "access_key_id" as "AWS_ACCESS_KEY_ID" and "secret_access_key" as "AWS_SECRET_ACCESS_KEY" to use these names for the entries that use it ("api" and "solo"); "AWS_REGION" goes to the entry "solo", while the entry "api" has the region from whoever runs the compose file under that name either way; "AWS_ACCESS_KEY_ID" and "AWS_SECRET_ACCESS_KEY" go to the entry "solo", while the entry "api" gets none of them either way`}},

	{"a wagon that brings the queue",
		"entries: {api: {uses: [assets, where]}}\n" + itsWagon + twoBuckets + secretPath("AWS_REGION") + onPlain,
		map[string]int{"wagon-uses": 1},
		map[string]string{"secret-path-environment": `the entry "api" would get one setting name from ` + ofCaller + ` and from the secret "where"` + onlyOne + reads + pathIsName}},
	{"a trigger that can be for the queue",
		"entries: {api: {uses: [assets, where], triggers: [{queue: {from: missing}}]}}\n" + twoBuckets + secretPath("AWS_REGION") + onPlain,
		map[string]int{"queue-from": 2},
		map[string]string{"queue-from": `name a resource with the type "queue", or remove the trigger`}},
	{"a wagon that brings the queue, and another name",
		"entries: {api: {uses: [assets, where]}}\n" + itsWagon + twoBuckets + secretPath("PARTNER_TOKEN") + onPlain,
		map[string]int{"wagon-uses": 1, "shared-type-name": 1, "secret-path-environment": 1},
		map[string]string{"wagon-uses": `add "jobs" to "uses" of the entry "api", and remove "uses" here`}},
	{"a trigger that can be for the queue, and another name",
		"entries: {api: {uses: [assets, where], triggers: [{queue: {from: missing}}]}}\n" + twoBuckets + secretPath("PARTNER_TOKEN") + onPlain,
		map[string]int{"queue-from": 2, "shared-type-name": 1, "secret-path-environment": 1},
		map[string]string{"queue-from": `name a resource with the type "queue", or remove the trigger`}},

	{"a wagon that brings the queue to a secret with the name",
		"entries: {api: {uses: [assets, where]}}\n" + itsWagon + twoBuckets + "secrets: {where: {name: AWS_REGION}}\n" + onPlain,
		map[string]int{},
		map[string]string{"wagon-uses": `the entry "api" would get one setting name from ` + ofCaller + `, and it already gets that name from the secret "where"` + onlyOne + oneChanges + `; the serving side of a wagon runs what its provider runs, with the settings of its provider, and those come from the "uses" of the provider`}},
	{"a wagon that brings the queue to a secret whose key gives the name",
		"entries: {api: {uses: [assets, aws-region]}}\n" + itsWagon + twoBuckets + "secrets: {aws-region: {}}\n" + onPlain,
		map[string]int{},
		map[string]string{"wagon-uses": `the entry "api" would get one setting name from ` + ofCaller + `, and it already gets that name from the secret "aws-region"` + onlyOne + oneChanges + `; the serving side of a wagon runs what its provider runs, with the settings of its provider, and those come from the "uses" of the provider`}},
	{"a trigger that can be for the queue beside a secret with the name",
		"entries: {api: {uses: [assets, where], triggers: [{queue: {from: missing}}]}}\n" + twoBuckets + "secrets: {where: {name: AWS_REGION}}\n" + onPlain,
		map[string]int{"queue-from": 1},
		map[string]string{"queue-from": `the entry "api" would get one setting name from ` + ofCaller + `, and it already gets that name from the secret "where"` + onlyOne + oneChanges + "; remove the trigger"}},
	{"a trigger that can be for the queue beside a secret whose key gives the name",
		"entries: {api: {uses: [assets, aws-region], triggers: [{queue: {from: missing}}]}}\n" + twoBuckets + "secrets: {aws-region: {}}\n" + onPlain,
		map[string]int{"queue-from": 1},
		map[string]string{"queue-from": `the entry "api" would get one setting name from ` + ofCaller + `, and it already gets that name from the secret "aws-region"` + onlyOne + oneChanges + "; remove the trigger"}},

	{"two buckets with one name for the region",
		"entries: {api: {uses: [assets, archive]}}\nresources: {assets: {type: bucket, settings: {bucket: A, endpoint: B, region: AWS_REGION}}, archive: {type: bucket, settings: {bucket: C, endpoint: D, region: AWS_REGION}}}\n" +
			"targets: {prod: {runtime: fargate, region: r, backend: {bucket: b, lock_table: l, region: r, key: k}, default_composition: cloud-managed, entries: {api: container}}}",
		map[string]int{"runtime-fargate": 1},
		map[string]string{"runtime-fargate": `write "aws"`}},
	{"a runtime where the entry has the region already",
		"entries: {api: {uses: [assets, jobs, where]}}\n" + twoBuckets + "secrets: {where: {name: AWS_REGION}}\n" +
			"targets: {dev: {runtime: docker-compose, region: us-east-1}, prod: {runtime: fargate, region: r, backend: {bucket: b, lock_table: l, region: r, key: k}, default_composition: cloud-managed, entries: {api: container}}}",
		map[string]int{},
		map[string]string{"runtime-fargate": `the entry "api" would get one setting name from the region of the target "dev" and from the secret "where"` + onlyOne + `one of them has to state another name; "runtime" is "docker-compose" or "aws"`}},
	{"a runtime where the region can come",
		"entries: {api: {uses: [assets, where]}}\n" + itsWagon + twoBuckets + "secrets: {where: {name: AWS_REGION}}\n" +
			"targets: {dev: {runtime: docker-compose}, prod: {runtime: fargate, region: r, backend: {bucket: b, lock_table: l, region: r, key: k}, default_composition: cloud-managed, entries: {api: container}}}",
		map[string]int{"runtime-fargate": 1},
		map[string]string{"runtime-fargate": `write "aws"`}},
	{"a queue that comes to be managed",
		"entries: {api: {uses: [assets, jobs, where]}}\nresources: {assets: {type: bucket, composition: oss-local}, archive: {type: bucket}, jobs: {type: queue, composition: by-id}}\nsecrets: {where: {name: AWS_REGION}}\n" +
			"targets: {dev: {runtime: docker-compose, default_composition: cloud-managed}}",
		map[string]int{},
		map[string]string{"resource-by-id": `the entry "api" would get one setting name from ` + ofCaller + `, and it already gets that name from the secret "where"` + onlyOne + oneChanges + "; the format reserves the word by-id, and has nothing in its place"}},
}

func TestNamesBesideARegion(t *testing.T) {
	for _, c := range reserved {
		t.Run(c.name, func(t *testing.T) {
			s := checked(t, "name: shop\n"+c.text)
			offers, told := map[string]int{}, map[string]bool{}
			for i, f := range s.found {
				if n := len(s.told[i].offers); n > 0 {
					offers[f.row.id] = n
				}
				if want, there := c.hints[f.row.id]; there {
					told[f.row.id] = true
					if got := s.told[i].hint(); got != want {
						t.Errorf("%s says\n  %s\nwant\n  %s", label(f), got, want)
					}
				}
			}
			if fmt.Sprint(offers) != fmt.Sprint(c.offers) {
				t.Errorf("%v are offered, want %v", offers, c.offers)
			}
			if len(told) != len(c.hints) {
				t.Errorf("found %q", labels(s.found))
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

// TestRegionThatCanComeIsNoDuplicate: a name is said to come twice only where the file gives it
// twice.
func TestRegionThatCanComeIsNoDuplicate(t *testing.T) {
	for _, c := range reserved {
		f := fileOf(t, "name: shop\n"+c.text)
		now := twiceGiven(f)
		for _, entry := range f.code().ids {
			for _, setting := range f.holdings(entry).twice {
				if !now[cell{entry, setting}] {
					t.Errorf("%s: %s is said to come twice", c.name, setting)
				}
				delete(now, cell{entry, setting})
			}
		}
		if len(now) > 0 {
			t.Errorf("%s: not known to come twice: %v", c.name, now)
		}
	}
}

// TestNoOfferBringsARegionTwice follows the advice for many files with buckets, queues and a
// secret with one of their names, each set of offers in every order.
func TestNoOfferBringsARegionTwice(t *testing.T) {
	t.Parallel() // after the tests that measure
	r := rand.New(rand.NewSource(11))
	pick := func(of ...string) string { return of[r.Intn(len(of))] }
	files, sets, held, twice := 0, 0, 0, 0
	for range 2500 {
		resource := func(id, kind string) string {
			var says []string
			for _, one := range []string{pick("", "", "composition: cloud-managed", "composition: oss-local", "composition: by-id"), pick("", "", "", "settings: {"+map[string]string{"bucket": "region", "queue": "url"}[kind]+": AWS_REGION}")} {
				if one != "" {
					says = append(says, one)
				}
			}
			return id + ": {" + strings.Join(append(says, "type: "+kind), ", ") + "}"
		}
		all := []string{resource("assets", "bucket"), resource("jobs", "queue")}
		if r.Intn(2) == 0 {
			all = append(all, resource("archive", "bucket"))
		}
		uses := func(of ...string) string {
			return "[" + strings.Join(slices.DeleteFunc(of, func(string) bool { return r.Intn(3) == 0 }), ", ") + "]"
		}
		target := func(id string) string {
			says := []string{"runtime: " + pick("docker-compose", "docker-compose", "docker-compose", "fargate")}
			if says[0] == "runtime: fargate" || r.Intn(4) == 0 {
				says = append(says, "region: r", "aws_profile: me", "backend: {bucket: b, lock_table: l, region: r, key: k}")
				if says[0] != "runtime: fargate" {
					says = append(says, "creds_passthrough: true")
				}
			}
			for _, one := range []string{
				pick("", "default_composition: cloud-managed", "default_composition: by-id"),
				pick("", "", "composition: {jobs: cloud-managed}", "composition: {jobs: by-id}", "composition: {assets: oss-local}", "composition: {assets: by-id}"),
				pick("", "entries: {api: container}", "entries: {web: container}"),
			} {
				if one != "" {
					says = append(says, one)
				}
			}
			return id + ": {" + strings.Join(says, ", ") + "}"
		}
		text := "name: shop\nentries: {api: {uses: " + uses("assets", "jobs", "where") + pick("", "", ", triggers: [{queue: {from: jobs}}]", ", triggers: [{queue: {from: missing}}]") + "}, web: {}}\n" +
			"resources: {" + strings.Join(all, ", ") + "}\n" +
			"secrets: {where: {" + pick("path: AWS_REGION", "name: AWS_REGION", "path: AWS_ACCESS_KEY_ID") + "}}\n" +
			pick("", "seams: {Render: {provider: api, uses: "+uses("assets", "jobs", "where")+"}}\n") +
			"targets: {" + target("dev") + pick("", ", "+target("other")) + "}\n"
		s := checked(t, text)
		files++
		for range 6 {
			offering := 0
			for i := range s.told {
				offering += min(1, len(s.told[i].offers))
				held += len(s.told[i].reasons)
			}
			twice += len(twiceGiven(s.f))
			if offering == 0 {
				break
			}
			if offering <= 5 {
				sets += heldToNames(t, text, s)
			}
			s, _ = s.atOnce(t, 0)
		}
		if t.Failed() {
			return
		}
	}
	t.Logf("%d files, %d sets of offers, %d reasons against one, %d names twice from the start", files, sets, held, twice)
	if sets < 20_000 || held < 1000 {
		t.Error("too few to show anything")
	}
}
