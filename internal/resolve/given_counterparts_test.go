package resolve

import (
	"slices"
	"strings"
	"testing"
)

// What a bucket, a queue and a target deliver to an entry that also has a secret, and
// whether the name of that secret meets one of theirs. Each row stands for a definition of
// the old format in which the secret could be given such a name.

// givenSecret is a secret of the entry: its id, the name it states or none, and the name it
// is delivered under.
type givenSecret struct{ id, states, name string }

var (
	givenPartner        = givenSecret{"partner", "PARTNER_TOKEN", "PARTNER_TOKEN"}
	givenPartnerAsKey   = givenSecret{"partner", "AWS_ACCESS_KEY_ID", "AWS_ACCESS_KEY_ID"}
	givenPartnerAsPlace = givenSecret{"partner", "AWS_REGION", "AWS_REGION"}
	givenIDAsPlace      = givenSecret{"aws-region", "", "AWS_REGION"}
)

// in puts the secret into a text, which has SECRET where an entry names it.
func (s givenSecret) in(text string) string {
	stated := "{}"
	if s.states != "" {
		stated = "{name: " + s.states + "}"
	}
	return strings.ReplaceAll(text, "SECRET", s.id) + "secrets: {" + s.id + ": " + stated + "}\n"
}

func (s givenSecret) setting() string { return s.name + "* secret " + s.id + " | secret " + s.id }

const (
	givenOneBucket  = "resources: {assets: {type: bucket}, jobs: {type: queue, composition: cloud-managed}}\n"
	givenTwoBuckets = "resources: {assets: {type: bucket}, archive: {type: bucket}, jobs: {type: queue, composition: cloud-managed}}\n"
	givenOneQueue   = "resources: {jobs: {type: queue, composition: cloud-managed}}\n"
)

// What reaches the entry of each thing it uses.
var (
	givenSuppliedQueue = []string{"QUEUE_URL caller | detail jobs.url", "CARAVAN_QUEUE_BACKEND literal sqs | selector queue"}
	givenSoleBucket    = []string{"S3_BUCKET output assets.bucket | detail assets.bucket", "S3_ENDPOINT_URL output assets.endpoint | detail assets.endpoint", "CARAVAN_BLOB_BACKEND literal local-fs | selector bucket"}
	givenSoleKeys      = []string{"AWS_ACCESS_KEY_ID output assets.access_key_id | detail assets.access_key_id", "AWS_SECRET_ACCESS_KEY* output assets.secret_access_key | detail assets.secret_access_key"}
	givenOneOfTwo      = []string{"ASSETS_BUCKET output assets.bucket | detail assets.bucket", "ASSETS_ENDPOINT output assets.endpoint | detail assets.endpoint", "ASSETS_REGION literal us-east-1 | engine's region", "CARAVAN_BLOB_BACKEND literal local-fs | selector bucket"}
	givenKeysOfOne     = []string{"ASSETS_ACCESS_KEY_ID output assets.access_key_id | detail assets.access_key_id", "ASSETS_SECRET_ACCESS_KEY* output assets.secret_access_key | detail assets.secret_access_key"}

	givenRegionOfCaller = []string{"AWS_REGION caller | caller's region"}
	givenRegionOfEngine = []string{"AWS_REGION literal us-east-1 | engine's region"}
)

var givenCounterparts = []struct {
	name, text string
	// settings are those of the entry, but for the secret's.
	settings []string
	// apart are secrets that meet nothing, and meets are those that take a name which the
	// entry has already.
	apart, meets []givenSecret
}{
	// The key of the bucket is not delivered beside a managed queue, so its name is free.
	{"a local bucket beside a managed queue",
		"entries: {web: {uses: [assets, jobs, SECRET]}}\n" + givenOneBucket + givenLocal,
		slices.Concat(givenSoleBucket, givenSuppliedQueue, givenRegionOfCaller),
		[]givenSecret{givenPartner, givenPartnerAsKey}, []givenSecret{givenPartnerAsPlace}},
	{"the same without the queue",
		"entries: {web: {uses: [assets, SECRET]}}\n" + givenOneBucket + givenLocal,
		slices.Concat(givenSoleBucket, givenSoleKeys, givenRegionOfEngine),
		[]givenSecret{givenPartner}, []givenSecret{givenPartnerAsKey, givenPartnerAsPlace}},

	{"one of two buckets, listed",
		"entries: {web: {uses: [assets, SECRET]}}\n" + givenTwoBuckets + "targets: {local: {runtime: docker-compose, entries: {web: container}}}\n",
		slices.Concat(givenOneOfTwo, givenKeysOfOne),
		[]givenSecret{givenPartner, givenPartnerAsKey}, nil},
	{"one of two buckets, listed, with the old name of its key",
		"entries: {web: {uses: [assets, SECRET]}}\n" +
			"resources: {assets: {type: bucket, settings: {access_key_id: AWS_ACCESS_KEY_ID}}, archive: {type: bucket}}\n" +
			"targets: {local: {runtime: docker-compose, entries: {web: container}}}\n",
		slices.Concat(givenOneOfTwo, []string{"AWS_ACCESS_KEY_ID output assets.access_key_id | detail assets.access_key_id", "ASSETS_SECRET_ACCESS_KEY* output assets.secret_access_key | detail assets.secret_access_key"}),
		[]givenSecret{givenPartner}, []givenSecret{givenPartnerAsKey}},

	{"one of two buckets beside a supplied queue, no region",
		"entries: {web: {uses: [assets, jobs, SECRET]}}\n" + givenTwoBuckets + givenLocal,
		slices.Concat(givenOneOfTwo, givenSuppliedQueue, givenRegionOfCaller),
		[]givenSecret{givenPartner}, []givenSecret{givenPartnerAsPlace, givenIDAsPlace}},
	{"the same with the region that the old format gave",
		"entries: {web: {uses: [assets, jobs, SECRET]}}\n" + givenTwoBuckets + "targets: {local: {runtime: docker-compose, region: us-east-1}}\n",
		slices.Concat(givenOneOfTwo, givenSuppliedQueue, []string{"AWS_REGION literal us-east-1 | target's region"}),
		[]givenSecret{givenPartner}, []givenSecret{givenPartnerAsPlace, givenIDAsPlace}},
	{"the same with another region",
		"entries: {web: {uses: [assets, jobs, SECRET]}}\n" + givenTwoBuckets + "targets: {local: {runtime: docker-compose, region: eu-west-1}}\n",
		slices.Concat(givenOneOfTwo, givenSuppliedQueue, []string{"AWS_REGION literal eu-west-1 | target's region"}),
		[]givenSecret{givenPartner}, []givenSecret{givenPartnerAsPlace}},

	{"credentials passed on, a managed queue and no bucket",
		"entries: {web: {uses: [jobs, SECRET]}}\n" + givenOneQueue + "targets: {local: {runtime: docker-compose, backend: {bucket: b, lock_table: l}, creds_passthrough: true, region: eu-west-1}}\n",
		[]string{"QUEUE_URL output jobs.url | detail jobs.url", "CARAVAN_QUEUE_BACKEND literal sqs | selector queue", "AWS_REGION literal eu-west-1 | target's region"},
		[]givenSecret{givenPartner}, []givenSecret{givenPartnerAsPlace}},
	{"credentials passed on, and nothing but the secret",
		"entries: {web: {uses: [SECRET]}}\n" + givenOneQueue + "targets: {local: {runtime: docker-compose, backend: {bucket: b, lock_table: l}, creds_passthrough: true, region: eu-west-1}}\n",
		[]string{"AWS_REGION literal eu-west-1 | target's region"},
		[]givenSecret{givenPartner}, []givenSecret{givenPartnerAsPlace}},

	{"the queue reached by a trigger alone",
		"entries: {web: {uses: [assets, SECRET], triggers: [{queue: {from: jobs}}]}}\n" + givenTwoBuckets + givenLocal,
		slices.Concat(givenOneOfTwo, givenSuppliedQueue, givenRegionOfCaller),
		[]givenSecret{givenPartner}, []givenSecret{givenPartnerAsPlace, givenIDAsPlace}},
	{"an entry that the map left out, once it is listed",
		"entries: {web: {uses: [assets, jobs, SECRET]}}\n" + givenTwoBuckets + "targets: {local: {runtime: docker-compose, entries: {web: container}}}\n",
		slices.Concat(givenOneOfTwo, givenSuppliedQueue, givenRegionOfCaller),
		[]givenSecret{givenPartner}, []givenSecret{givenPartnerAsPlace}},

	{"a supplied queue and no bucket",
		"entries: {web: {uses: [jobs, SECRET]}}\n" + givenOneQueue + givenLocal,
		givenSuppliedQueue,
		[]givenSecret{givenPartner, givenPartnerAsPlace, givenIDAsPlace}, nil},

	// The queue is declared, and nothing brings it to the entry yet.
	{"the queue unused",
		"entries: {web: {uses: [assets, SECRET]}}\n" + givenTwoBuckets + givenLocal,
		slices.Concat(givenOneOfTwo, givenKeysOfOne),
		[]givenSecret{givenPartner, givenPartnerAsPlace, givenIDAsPlace}, nil},
	{"the queue unused, and the entry provides a wagon",
		"entries: {web: {language: go, uses: [assets, SECRET]}}\nseams: {Billing: {provider: web, callers: []}}\n" + givenTwoBuckets + givenLocal,
		slices.Concat(givenOneOfTwo, givenKeysOfOne),
		[]givenSecret{givenPartner, givenPartnerAsPlace, givenIDAsPlace}, nil},
	{"the queue moved from the wagon to its provider",
		"entries: {web: {language: go, uses: [assets, jobs, SECRET]}}\nseams: {Billing: {provider: web, callers: []}}\n" + givenTwoBuckets + givenLocal,
		slices.Concat(givenOneOfTwo, givenSuppliedQueue, givenRegionOfCaller),
		[]givenSecret{givenPartner}, []givenSecret{givenPartnerAsPlace, givenIDAsPlace}},
}

func TestGivenSecretBesideBucketAndQueue(t *testing.T) {
	for _, c := range givenCounterparts {
		check := func(s givenSecret, meets bool) {
			t.Run(c.name+", "+s.id+" as "+s.name, func(t *testing.T) {
				r := givenOf(t, s.in(c.text))
				var want []givenFinding
				if meets {
					want = []givenFinding{{code: givenCollision, target: "local", about: givenAboutWeb, at: givenAt(
						"/secrets/"+s.id, "/secrets/"+s.id+"/name", "/targets/local", "/targets/local/region",
						"/resources/assets", "/resources/assets/settings/access_key_id")}}
				}
				givenFindings(t, r, want...)
				u := givenUnit(t, givenBuilt(t, r, "local"), "web")
				givenSettings(t, u, slices.Concat(c.settings, []string{s.setting()})...)
				if got := len(givenNamed(u, s.name)); meets != (got == 2) {
					t.Errorf("%d settings have the name %s", got, s.name)
				}
				if meets {
					givenUsable(t, r, "local", false)
				}
			})
		}
		for _, s := range c.apart {
			check(s, false)
		}
		for _, s := range c.meets {
			check(s, true)
		}
	}
}

// An entry that the map leaves out has no unit, so no name of it meets another.
func TestGivenSecretOfEntryLeftOut(t *testing.T) {
	for _, s := range []givenSecret{givenPartner, givenPartnerAsKey, givenPartnerAsPlace} {
		for _, uses := range []string{"assets, SECRET", "assets, jobs, SECRET"} {
			r := givenOf(t, s.in("entries: {web: {uses: ["+uses+"]}}\n"+givenTwoBuckets+"targets: {local: {runtime: docker-compose, entries: {}}}\n"))
			givenFindings(t, r)
			same(t, givenUnits(givenBuilt(t, r, "local")), nil)
		}
	}
}

// The region of a bucket under the name that a unit has a region by already is the same
// setting, on each of these targets.
func TestGivenRegionOfBucketsUnderOneName(t *testing.T) {
	const oldNames = "{bucket: S3_BUCKET, endpoint: S3_ENDPOINT_URL, region: AWS_REGION, access_key_id: AWS_ACCESS_KEY_ID, secret_access_key: AWS_SECRET_ACCESS_KEY}"
	shared := func(settings string) string {
		return "entries: {web: {uses: [assets, jobs]}, worker: {uses: [assets]}}\n" +
			"resources: {assets: {type: bucket" + settings + "}, archive: {type: bucket}, jobs: {type: queue, composition: cloud-managed}}\n" + givenLocal
	}
	for _, c := range []struct {
		name, text, target string
		settings           map[string][]string
	}{
		{"two entries share a bucket", shared(""), "local", map[string][]string{
			"web":    slices.Concat(givenOneOfTwo, givenSuppliedQueue, givenRegionOfCaller),
			"worker": slices.Concat(givenOneOfTwo, givenKeysOfOne),
		}},
		{"two entries share a bucket that has its old names", shared(", settings: " + oldNames), "local", map[string][]string{
			"web":    slices.Concat(givenSoleBucket, givenSuppliedQueue, givenRegionOfCaller),
			"worker": slices.Concat(givenSoleBucket, givenSoleKeys, givenRegionOfEngine),
		}},
		{"two managed buckets", "entries: {web: {uses: [assets, archive]}}\n" +
			"resources: {assets: {type: bucket, settings: {region: AWS_REGION}}, archive: {type: bucket, settings: {region: AWS_REGION}}}\n" +
			"targets: {cloud: {" + givenCloud + ", entries: {web: container}}}\n", "cloud", map[string][]string{
			"web": {
				"ARCHIVE_BUCKET output archive.bucket | detail archive.bucket", "ASSETS_BUCKET output assets.bucket | detail assets.bucket",
				"AWS_REGION literal eu-west-1 | target's region", "CARAVAN_BLOB_BACKEND literal s3 | selector bucket",
			},
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := givenOf(t, c.text)
			givenFindings(t, r)
			givenUsable(t, r, c.target, true)
			for unit, settings := range c.settings {
				givenSettings(t, givenUnit(t, givenBuilt(t, r, c.target), unit), settings...)
			}
		})
	}
}
