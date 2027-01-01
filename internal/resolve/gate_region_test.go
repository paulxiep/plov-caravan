package resolve

import (
	"slices"
	"strings"
	"testing"
)

// regionCase is a unit, web unless it is named, with every setting it gets whose name has
// REGION in it.
type regionCase struct {
	name, text, unit string
	want             []string
	meets            bool // two of them have one name and are not one thing
}

const (
	targetRegion = "literal eu-west-1"
	localRegion  = "literal us-east-1"

	bucketAlone   = "entries: {web: {uses: [files]}}\nresources: {files: {type: bucket}, orders: {type: db.sql, composition: cloud-managed}}\n"
	bucketRenamed = "entries: {web: {uses: [files]}}\nresources: {files: {type: bucket, settings: {region: BUCKET_REGION}}, orders: {type: db.sql, composition: cloud-managed}}\n"

	bucketAndQueue        = "entries: {web: {uses: [files, jobs]}}\nresources: {files: {type: bucket}, jobs: {type: queue, composition: cloud-managed}}\n"
	bucketAndQueueRenamed = "entries: {web: {uses: [files, jobs]}}\nresources: {files: {type: bucket, settings: {region: BUCKET_REGION}}, jobs: {type: queue, composition: cloud-managed}}\n"
	bucketAndTrigger      = "entries: {web: {uses: [files], triggers: [{queue: {from: jobs}}]}}\nresources: {files: {type: bucket}, jobs: {type: queue, composition: cloud-managed}}\n"
	bucketAndLocalQueue   = "entries: {web: {uses: [files, jobs]}}\nresources: {files: {type: bucket}, jobs: {type: queue}}\n"
	bucketAndQueueApart   = "entries: {web: {uses: [files]}, worker: {uses: [jobs]}}\nresources: {files: {type: bucket}, jobs: {type: queue, composition: cloud-managed}}\n"
	bucketAndDatabase     = "entries: {web: {uses: [files, orders]}}\nresources: {files: {type: bucket}, orders: {type: db.sql, composition: cloud-managed}}\n"
	queueAlone            = "entries: {web: {uses: [jobs]}}\nresources: {jobs: {type: queue, composition: cloud-managed}}\n"

	derivedBucket = "entries: {web: {path: app, language: rust, uses: [files]}}\nseams: {Billing: {}}\nresources: {files: {type: bucket}, orders: {type: db.sql, composition: cloud-managed}}\n"
	derivedBare   = "entries: {web: {path: app, language: rust}}\nseams: {Billing: {callers: []}}\nresources: {orders: {type: db.sql, composition: cloud-managed}}\n"
	besideCaller  = ", seams: {Billing: container}"

	twoBuckets        = "entries: {web: {uses: [assets, archive]}}\nresources: {assets: {type: bucket}, archive: {type: bucket}, orders: {type: db.sql, composition: cloud-managed}}\n"
	twoBucketsRenamed = "entries: {web: {uses: [assets, archive]}}\nresources: {assets: {type: bucket, settings: {region: BUCKET_REGION}}, archive: {type: bucket, settings: {region: BUCKET_REGION}}, orders: {type: db.sql, composition: cloud-managed}}\n"
)

// withSecondQueue is a bucket whose region is renamed, beside two supplied queues, the second
// with this name.
func withSecondQueue(name string) string {
	return "entries: {web: {uses: [files, jobs, mail]}}\nresources: {files: {type: bucket, settings: {region: BUCKET_REGION}}, " +
		"jobs: {type: queue, composition: cloud-managed}, mail: {type: queue, composition: cloud-managed, settings: {url: " + name + "}}}\n"
}

// withCache is a local cache whose address has this name.
func withCache(name string) string {
	return "entries: {web: {uses: [sessions]}}\nresources: {sessions: {type: cache, settings: {url: " + name + "}}, orders: {type: db.sql, composition: cloud-managed}}\n"
}

var regionCases = []regionCase{
	// Compose that passes credentials on: the region of the target, to every unit that gets anything.
	{name: "hybrid, a local bucket and a managed queue", text: bucketAndQueue + onOne(onHybrid), want: []string{"AWS_REGION = " + targetRegion}},
	{name: "hybrid, the same renamed", text: bucketAndQueueRenamed + onOne(onHybrid), want: []string{"AWS_REGION = " + targetRegion, "BUCKET_REGION = " + targetRegion}},
	{name: "hybrid, a local bucket alone", text: bucketAlone + onOne(onHybrid), want: []string{"AWS_REGION = " + targetRegion}},
	{name: "hybrid, a managed bucket", text: bucketAlone + onOne(onHybrid+onManaged), want: []string{"AWS_REGION = " + targetRegion}},
	{name: "hybrid, a managed bucket renamed", text: bucketRenamed + onOne(onHybrid+onManaged), want: []string{"AWS_REGION = " + targetRegion, "BUCKET_REGION = " + targetRegion}},
	{name: "hybrid, a queue", text: queueAlone + onOne(onHybrid), want: []string{"AWS_REGION = " + targetRegion}},
	{name: "hybrid, a secret and nothing else", text: "entries: {web: {uses: [api_key]}}\nsecrets: {api_key: {}}\nresources: {orders: {type: db.sql}}\n" + onOne(onHybrid+onManaged), want: []string{"AWS_REGION = " + targetRegion}},
	{name: "hybrid, a peer table and nothing else", text: "entries: {web: {}}\nseams: {Billing: {}}\nresources: {orders: {type: db.sql}}\n" + onOne(onHybrid+onManaged), want: []string{"AWS_REGION = " + targetRegion}},
	{name: "hybrid, a unit that gets nothing", text: "entries: {web: {}}\nresources: {orders: {type: db.sql}}\n" + onOne(onHybrid+onManaged)},
	{name: "hybrid, a serving side that gets nothing else", text: derivedBare + onOne(onHybrid+besideCaller), unit: "billing", want: []string{"AWS_REGION = " + targetRegion}},
	{name: "hybrid, the provider of that one", text: derivedBare + onOne(onHybrid+besideCaller)},
	{name: "hybrid, a serving side with a bucket", text: derivedBucket + onOne(onHybrid+besideCaller), unit: "billing", want: []string{"AWS_REGION = " + targetRegion}},
	{name: "hybrid, two buckets of one name", text: twoBucketsRenamed + onOne(onHybrid), want: []string{"AWS_REGION = " + targetRegion, "BUCKET_REGION = " + targetRegion}},
	{name: "hybrid, two buckets", text: twoBuckets + onOne(onHybrid), want: []string{"AWS_REGION = " + targetRegion, "ASSETS_REGION = " + targetRegion, "ARCHIVE_REGION = " + targetRegion}},

	// Plain Compose, a local bucket and no managed queue: that of the bucket's engine.
	{name: "plain, a local bucket", text: bucketAlone + onOne(onPlain), want: []string{"AWS_REGION = " + localRegion}},
	{name: "plain with a region, a local bucket", text: bucketAlone + onOne(onStated), want: []string{"AWS_REGION = " + localRegion}},
	{name: "plain, a local bucket renamed", text: bucketRenamed + onOne(onStated), want: []string{"BUCKET_REGION = " + localRegion}},
	{name: "plain, a local bucket and a local queue", text: bucketAndLocalQueue + onOne(onStated), want: []string{"AWS_REGION = " + localRegion}},
	{name: "plain, the managed queue of another entry", text: bucketAndQueueApart + onOne(onStated), want: []string{"AWS_REGION = " + localRegion}},
	{name: "plain, a local bucket and a managed database", text: bucketAndDatabase + onOne(onPlain), want: []string{"AWS_REGION = " + localRegion}},
	{name: "plain with a region, a local bucket and a managed database", text: bucketAndDatabase + onOne(onStated), want: []string{"AWS_REGION = " + localRegion}},
	{name: "plain, a serving side with a bucket", text: derivedBucket + onOne(onStated+besideCaller), unit: "billing", want: []string{"AWS_REGION = " + localRegion}},
	{name: "plain, two buckets of one name", text: twoBucketsRenamed + onOne(onStated), want: []string{"BUCKET_REGION = " + localRegion}},
	{name: "plain, two buckets", text: twoBuckets + onOne(onStated), want: []string{"ASSETS_REGION = " + localRegion, "ARCHIVE_REGION = " + localRegion}},

	// Plain Compose, a local bucket beside a supplied queue: never that of the engine under
	// the name that the client of the queue reads.
	{name: "plain with a region, a local bucket and a supplied queue", text: bucketAndQueue + onOne(onStated), want: []string{"AWS_REGION = " + targetRegion}},
	{name: "plain, a local bucket and a supplied queue", text: bucketAndQueue + onOne(onPlain), want: []string{"AWS_REGION = caller"}},
	{name: "plain with a region, the queue by a trigger alone", text: bucketAndTrigger + onOne(onStated), want: []string{"AWS_REGION = " + targetRegion}},
	{name: "plain, the queue by a trigger alone", text: bucketAndTrigger + onOne(onPlain), want: []string{"AWS_REGION = caller"}},
	{name: "plain with a region, renamed beside a supplied queue", text: bucketAndQueueRenamed + onOne(onStated), want: []string{"AWS_REGION = " + targetRegion, "BUCKET_REGION = " + localRegion}},
	{name: "plain, renamed beside a supplied queue", text: bucketAndQueueRenamed + onOne(onPlain), want: []string{"AWS_REGION = caller", "BUCKET_REGION = " + localRegion}},

	// Plain Compose, no local bucket: none.
	{name: "plain, a supplied queue", text: queueAlone + onOne(onStated)},
	{name: "plain, a supplied bucket", text: bucketAlone + onOne(onStated+onManaged)},
	{name: "plain, a supplied bucket renamed", text: bucketRenamed + onOne(onStated+onManaged)},
	{name: "plain, a serving side that gets nothing", text: derivedBare + onOne(onStated+besideCaller), unit: "billing"},

	// At the cloud provider: with a bucket alone.
	{name: "aws, a bucket", text: bucketAlone + onOne(onAWS+onManaged), want: []string{"AWS_REGION = " + targetRegion}},
	{name: "aws, a bucket renamed", text: bucketRenamed + onOne(onAWS+onManaged), want: []string{"BUCKET_REGION = " + targetRegion}},
	{name: "aws, a queue", text: queueAlone + onOne(onAWS)},
	{name: "aws, two buckets of one name", text: twoBucketsRenamed + onOne(onAWS+onManaged), want: []string{"BUCKET_REGION = " + targetRegion}},
	{name: "aws, a serving side with a bucket", text: derivedBucket + onOne(onAWS+onManaged+besideCaller), unit: "billing", want: []string{"AWS_REGION = " + targetRegion}},
	{name: "aws, a serving side that gets nothing", text: derivedBare + onOne(onAWS+besideCaller), unit: "billing"},

	// One name, and two things that go by it.
	{
		name: "hybrid, something else of that name", text: withCache("AWS_REGION") + onOne(onHybrid), meets: true,
		want: []string{"AWS_REGION = " + targetRegion, "AWS_REGION secret = output sessions.url: redis://redis:6379"},
	},
	{name: "hybrid, the same with another name", text: withCache("SESSIONS") + onOne(onHybrid), want: []string{"AWS_REGION = " + targetRegion}},
	{name: "plain, something else of that name and no region", text: withCache("AWS_REGION") + onOne(onPlain), want: []string{"AWS_REGION secret = output sessions.url: redis://redis:6379"}},
	{
		name: "plain, a second supplied queue of that name", text: withSecondQueue("AWS_REGION") + onOne(onPlain), meets: true,
		want: []string{"AWS_REGION = caller", "AWS_REGION = caller", "BUCKET_REGION = " + localRegion},
	},
	{name: "plain, a second supplied queue of another name", text: withSecondQueue("INBOX") + onOne(onPlain), want: []string{"AWS_REGION = caller", "BUCKET_REGION = " + localRegion}},
}

func TestRegionOfUnits(t *testing.T) {
	for _, c := range regionCases {
		t.Run(c.name, func(t *testing.T) {
			r := givenBy(t, c.text)
			unit := c.unit
			if unit == "" {
				unit = "web"
			}
			got := slices.DeleteFunc(gateSettings(gateUnit(t, gateBuilt(t, r, "t"), unit)), func(s string) bool {
				name, _, _ := strings.Cut(s, " ")
				return !strings.Contains(name, "REGION")
			})
			same(t, got, c.want)
			want := 0
			if c.meets {
				want = 1
			}
			if n := givenCodes(r)["settings.collision@t"]; n != want {
				t.Errorf("%d collisions, not %d: %q", n, want, told(r.Findings))
			}
			if _, usable := r.Resolved("t"); usable && c.meets {
				t.Error("the result can be used")
			}
		})
	}
}

// The two keys of a local bucket are for a unit that uses nothing managed. A client of
// the provider would take them for its own.
func TestKeysOfLocalBucket(t *testing.T) {
	const (
		id     = "AWS_ACCESS_KEY_ID = output files.access_key_id: minioadmin"
		secret = "AWS_SECRET_ACCESS_KEY secret = output files.secret_access_key: minioadmin"
	)
	both := []string{id, secret}
	for _, c := range []struct {
		name, text, unit string
		want             []string
	}{
		{"plain, all local", bucketAndLocalQueue + onOne(onPlain), "web", both},
		{"plain, a bucket alone", bucketAlone + onOne(onPlain), "web", both},
		{"hybrid, a bucket alone", bucketAlone + onOne(onHybrid), "web", both},
		{"plain, beside a supplied queue", bucketAndQueue + onOne(onPlain), "web", nil},
		{"plain, beside a supplied queue of a trigger", bucketAndTrigger + onOne(onPlain), "web", nil},
		{"plain, beside a supplied database", bucketAndDatabase + onOne(onPlain), "web", nil},
		{"hybrid, beside a provisioned queue", bucketAndQueue + onOne(onHybrid), "web", nil},
		{"hybrid, beside a provisioned queue of a trigger", bucketAndTrigger + onOne(onHybrid), "web", nil},
		{"hybrid, beside a provisioned database", bucketAndDatabase + onOne(onHybrid), "web", nil},
		{"plain, the managed queue of another entry", bucketAndQueueApart + onOne(onPlain), "web", both},
		{"plain, beside a secret", "entries: {web: {uses: [files, api_key]}}\nresources: {files: {type: bucket}}\nsecrets: {api_key: {}}\n" + onOne(onPlain), "web", both},
		{"plain, a supplied bucket", bucketAlone + onOne(onPlain+onManaged), "web", nil},
		{"aws", bucketAlone + onOne(onAWS+onManaged), "web", nil},
		{"plain, a serving side", derivedBucket + onOne(onPlain+besideCaller), "billing", both},
		{
			"plain, a serving side beside a supplied queue",
			"entries: {web: {path: app, language: rust, uses: [files], triggers: [{queue: {from: jobs}}]}}\nseams: {Billing: {}}\nresources: {files: {type: bucket}, jobs: {type: queue, composition: cloud-managed}}\n" + onOne(onPlain+besideCaller),
			"billing", nil,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := slices.DeleteFunc(gateSettings(gateUnit(t, gateBuilt(t, givenBy(t, c.text), "t"), c.unit)), func(s string) bool {
				return !strings.Contains(s, "ACCESS_KEY") && !strings.Contains(s, "access_key")
			})
			same(t, got, c.want)
		})
	}
	// Under names of its own it is the same.
	renamed := func(target string) []string {
		return gateSettings(gateUnit(t, gateBuilt(t, givenBy(t, strings.Replace(bucketAndQueue, "{type: bucket}", "{type: bucket, settings: {access_key_id: MINIO_ID, secret_access_key: MINIO_KEY}}", 1)+onOne(target)), "t"), "web"))
	}
	if got := renamed(onPlain + ", composition: {jobs: oss-local}"); !slices.Contains(got, "MINIO_ID = output files.access_key_id: minioadmin") || !slices.Contains(got, "MINIO_KEY secret = output files.secret_access_key: minioadmin") {
		t.Errorf("all local, the unit gets %q", got)
	}
	if got := strings.Join(renamed(onPlain), "\n"); strings.Contains(got, "MINIO") || strings.Contains(got, "access_key") {
		t.Errorf("beside a supplied queue the unit gets\n%s", got)
	}
}
