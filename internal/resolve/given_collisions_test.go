package resolve

import (
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
)

// Two settings of one unit that have one name and deliver two things, through each way a
// name can come about. The control beside each differs in one part.
var givenCollisions = []struct {
	name, text string
	// change is what the control has in place of a part of the text.
	change [2]string
	// setting is the name, and gives the settings that have it.
	setting string
	gives   []string
	at      []string
}{
	{"two supplied queues that state one name",
		"entries: {web: {uses: [orders, refunds]}}\nresources: {orders: {type: queue, composition: cloud-managed, settings: {url: INBOX}}, refunds: {type: queue, composition: cloud-managed, settings: {url: INBOX}}}\n",
		[2]string{"refunds: {type: queue, composition: cloud-managed, settings: {url: INBOX}}", "refunds: {type: queue, composition: cloud-managed, settings: {url: OUTBOX}}"},
		"INBOX", []string{"INBOX caller | detail orders.url", "INBOX caller | detail refunds.url"},
		[]string{"/resources/orders/settings/url", "/resources/refunds/settings/url"}},
	{"the same, used the other way round",
		"entries: {web: {uses: [refunds, orders]}}\nresources: {orders: {type: queue, composition: cloud-managed, settings: {url: INBOX}}, refunds: {type: queue, composition: cloud-managed, settings: {url: INBOX}}}\n",
		[2]string{"orders: {type: queue, composition: cloud-managed, settings: {url: INBOX}}", "orders: {type: queue, composition: cloud-managed, settings: {url: OUTBOX}}"},
		"INBOX", []string{"INBOX caller | detail orders.url", "INBOX caller | detail refunds.url"},
		[]string{"/resources/orders/settings/url", "/resources/refunds/settings/url"}},
	{"the same, one of them by a trigger",
		"entries: {web: {uses: [orders], triggers: [{queue: {from: refunds}}]}}\nresources: {orders: {type: queue, composition: cloud-managed, settings: {url: INBOX}}, refunds: {type: queue, composition: cloud-managed, settings: {url: INBOX}}}\n",
		[2]string{"from: refunds", "from: orders"},
		"INBOX", []string{"INBOX caller | detail orders.url", "INBOX caller | detail refunds.url"},
		[]string{"/resources/orders/settings/url", "/resources/refunds/settings/url", "/entries/web/triggers/0", "/entries/web/triggers/0/queue/from"}},
	{"two details of one supplied database",
		"entries: {web: {uses: [orders]}}\nresources: {orders: {type: db.sql, composition: cloud-managed, settings: {host: ORDERS_AT, port: ORDERS_AT}}}\n",
		[2]string{"port: ORDERS_AT", "port: ORDERS_ON"},
		"ORDERS_AT", []string{"ORDERS_AT caller | detail orders.host", "ORDERS_AT caller | detail orders.port"},
		[]string{"/resources/orders/settings", "/resources/orders/settings/host", "/resources/orders/settings/port"}},
	{"the name of the only resource of a type, and the id of a secret",
		"entries: {web: {uses: [jobs, queue_url]}}\nresources: {jobs: {type: queue, composition: cloud-managed}}\nsecrets: {queue_url: {}}\n",
		[2]string{"secrets: {queue_url: {}}", "secrets: {queue_url: {name: PARTNER_TOKEN}}"},
		"QUEUE_URL", []string{"QUEUE_URL caller | detail jobs.url", "QUEUE_URL* secret queue_url | secret queue_url"},
		[]string{"/resources/jobs", "/secrets/queue_url"}},
	{"the name of the only resource of a type, and one that another states",
		"entries: {web: {uses: [sessions, jobs]}}\nresources: {sessions: {type: cache}, jobs: {type: queue, settings: {url: REDIS_URL}}}\n",
		[2]string{"url: REDIS_URL", "url: JOBS_AT"},
		"REDIS_URL", []string{"REDIS_URL* output jobs.url | detail jobs.url", "REDIS_URL* output sessions.url | detail sessions.url"},
		[]string{"/resources/sessions", "/resources/jobs/settings/url"}},
	{"a name from an id, and the id of a secret",
		"entries: {web: {uses: [orders, orders_url]}}\nresources: {orders: {type: db.sql}, stock: {type: db.sql}}\nsecrets: {orders_url: {}}\n",
		[2]string{"secrets: {orders_url: {}}", "secrets: {orders_url: {name: PARTNER_TOKEN}}"},
		"ORDERS_URL", []string{"ORDERS_URL* output orders.url | detail orders.url", "ORDERS_URL* secret orders_url | secret orders_url"},
		[]string{"/resources/orders", "/secrets/orders_url"}},
	{"a name from an id, and one that another states",
		"entries: {web: {uses: [short, jobs]}}\nresources: {short: {type: cache}, long: {type: cache}, jobs: {type: queue, settings: {url: SHORT_URL}}}\n",
		[2]string{"url: SHORT_URL", "url: JOBS_AT"},
		"SHORT_URL", []string{"SHORT_URL* output jobs.url | detail jobs.url", "SHORT_URL* output short.url | detail short.url"},
		[]string{"/resources/short", "/resources/jobs/settings/url"}},
	{"names from two ids that differ in a hyphen",
		"entries: {web: {uses: [in_box, in-box]}}\nresources: {in_box: {type: queue, composition: cloud-managed}, in-box: {type: queue, composition: cloud-managed}}\n",
		[2]string{"in-box: {type: queue, composition: cloud-managed}", "in-box: {type: queue, composition: cloud-managed, settings: {url: OUTBOX}}"},
		"IN_BOX_URL", []string{"IN_BOX_URL caller | detail in-box.url", "IN_BOX_URL caller | detail in_box.url"},
		[]string{"/resources/in_box", "/resources/in-box"}},
	{"a name that a secret states, and one that a resource states",
		"entries: {web: {uses: [jobs, partner]}}\nresources: {jobs: {type: queue, settings: {url: INBOX}}}\nsecrets: {partner: {name: INBOX}}\n",
		[2]string{"name: INBOX", "name: PARTNER_TOKEN"},
		"INBOX", []string{"INBOX* output jobs.url | detail jobs.url", "INBOX* secret partner | secret partner"},
		[]string{"/resources/jobs/settings/url", "/secrets/partner/name"}},
	{"two secrets that state one name",
		"entries: {web: {uses: [partner, supplier]}}\nsecrets: {partner: {name: TOKEN}, supplier: {name: TOKEN}}\n",
		[2]string{"supplier: {name: TOKEN}", "supplier: {}"},
		"TOKEN", []string{"TOKEN* secret partner | secret partner", "TOKEN* secret supplier | secret supplier"},
		[]string{"/secrets/partner/name", "/secrets/supplier/name"}},
	{"the setting that tells the engine, and a name that a resource states",
		"entries: {web: {uses: [jobs, sessions]}}\nresources: {jobs: {type: queue}, sessions: {type: cache, settings: {url: CARAVAN_QUEUE_BACKEND}}}\n",
		[2]string{"url: CARAVAN_QUEUE_BACKEND", "url: SESSIONS_AT"},
		"CARAVAN_QUEUE_BACKEND", []string{"CARAVAN_QUEUE_BACKEND literal redis-streams | selector queue", "CARAVAN_QUEUE_BACKEND* output sessions.url | detail sessions.url"},
		[]string{"/resources/jobs", "/resources/sessions/settings/url"}},
	{"the setting that tells the engine, and a name of the same resource",
		"entries: {web: {uses: [assets]}}\nresources: {assets: {type: bucket, settings: {bucket: CARAVAN_BLOB_BACKEND}}}\n",
		[2]string{"bucket: CARAVAN_BLOB_BACKEND", "bucket: ASSETS"},
		"CARAVAN_BLOB_BACKEND", []string{"CARAVAN_BLOB_BACKEND literal local-fs | selector bucket", "CARAVAN_BLOB_BACKEND output assets.bucket | detail assets.bucket"},
		[]string{"/resources/assets", "/resources/assets/settings/bucket"}},
	{"the setting that tells the engine, and the name of a secret",
		"entries: {web: {uses: [assets, partner]}}\nresources: {assets: {type: bucket}}\nsecrets: {partner: {name: CARAVAN_BLOB_BACKEND}}\n",
		[2]string{"name: CARAVAN_BLOB_BACKEND", "name: PARTNER_TOKEN"},
		"CARAVAN_BLOB_BACKEND", []string{"CARAVAN_BLOB_BACKEND literal local-fs | selector bucket", "CARAVAN_BLOB_BACKEND* secret partner | secret partner"},
		[]string{"/resources/assets", "/secrets/partner/name"}},
}

func TestGivenOneNameForTwoThings(t *testing.T) {
	for _, c := range givenCollisions {
		t.Run(c.name, func(t *testing.T) {
			r := givenOf(t, c.text+givenLocal)
			givenFindings(t, r, givenFinding{code: givenCollision, target: "local", about: givenAboutWeb, at: givenAt(c.at...)})
			same(t, givenNamed(givenUnit(t, givenBuilt(t, r, "local"), "web"), c.setting), c.gives)
			givenUsable(t, r, "local", false)

			if n := strings.Count(c.text, c.change[0]); n != 1 {
				t.Fatalf("the part to change is there %d times", n)
			}
			control := givenOf(t, strings.Replace(c.text, c.change[0], c.change[1], 1)+givenLocal)
			givenFindings(t, control)
			if got := givenNamed(givenUnit(t, givenBuilt(t, control, "local"), "web"), c.setting); len(got) > 1 {
				t.Errorf("the control gives %q", got)
			}
		})
	}
}

// Each name that meets another is a finding of its own, and two queues have one setting
// that tells the engine.
func TestGivenTwoNamesThatMeet(t *testing.T) {
	r := givenOf(t, "entries: {web: {uses: [orders, stock]}}\n"+
		"resources: {orders: {type: db.sql, composition: cloud-managed, settings: {host: DB_AT, port: DB_ON}}, stock: {type: db.sql, composition: cloud-managed, settings: {host: DB_AT, port: DB_ON}}}\n"+givenLocal)
	one := givenFinding{code: givenCollision, target: "local", about: givenAboutWeb, at: givenAt("/resources/orders/settings/host", "/resources/orders/settings/port", "/resources/stock/settings/host", "/resources/stock/settings/port")}
	givenFindings(t, r, one, one)

	r = givenOf(t, "entries: {web: {uses: [orders, refunds]}}\nresources: {orders: {type: queue, composition: cloud-managed}, refunds: {type: queue, composition: cloud-managed}}\n"+givenLocal)
	givenFindings(t, r)
	givenSettings(t, givenUnit(t, givenBuilt(t, r, "local"), "web"),
		"ORDERS_URL caller | detail orders.url", "REFUNDS_URL caller | detail refunds.url", "CARAVAN_QUEUE_BACKEND literal sqs | selector queue")
}

// One name with one thing behind it is no fault, and nor is one name in two units.
func TestGivenOneNameThatMeetsNothing(t *testing.T) {
	const queues = "resources: {orders: {type: queue, composition: cloud-managed, settings: {url: INBOX}}, refunds: {type: queue, composition: cloud-managed, settings: {url: INBOX}}}\n"
	const selector = "CARAVAN_QUEUE_BACKEND literal sqs | selector queue"
	for _, c := range []struct {
		name, entries string
		units         map[string][]string
	}{
		{"a trigger and an item of uses", "web: {uses: [orders], triggers: [{queue: {from: orders}}]}", map[string][]string{
			"web": {"INBOX caller | detail orders.url", selector},
		}},
		{"two entries with one each", "web: {uses: [orders]}, worker: {uses: [refunds]}", map[string][]string{
			"web": {"INBOX caller | detail orders.url", selector}, "worker": {"INBOX caller | detail refunds.url", selector},
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := givenOf(t, "entries: {"+c.entries+"}\n"+queues+givenLocal)
			givenFindings(t, r)
			givenUsable(t, r, "local", true)
			for name, settings := range c.units {
				givenSettings(t, givenUnit(t, givenBuilt(t, r, "local"), name), settings...)
			}
		})
	}
}

// A collision is a finding of the target it is on. Where the two are not together, or one
// of them has no such name, there is none.
func TestGivenCollisionOnOneTarget(t *testing.T) {
	r := givenOf(t, "entries: {web: {uses: [assets, partner]}}\nresources: {assets: {type: bucket, settings: {endpoint: PLACE}}}\nsecrets: {partner: {name: PLACE}}\n"+
		"targets: {local: {runtime: docker-compose}, empty: {runtime: docker-compose, entries: {}}, cloud: {"+givenCloud+"}}\n")
	givenFindings(t, r, givenFinding{code: givenCollision, target: "local", about: givenAboutWeb, at: givenAt("/resources/assets/settings/endpoint", "/secrets/partner/name")})
	givenUsable(t, r, "cloud", true)
	givenUsable(t, r, "empty", true)
	givenUsable(t, r, "local", false)
}

// Two resources can come to one name of what a local engine creates for them.
func TestGivenDerivedNamesOfResources(t *testing.T) {
	const entries = "entries: {web: {uses: [invoice_blobs]}, worker: {uses: [OTHER]}}\n"
	both := []Subject{{Kind: OfResource, ID: "invoice_blobs"}, {Kind: OfResource, ID: "invoice-blobs"}}
	at := []string{"/resources/invoice_blobs", "/resources/invoice-blobs"}
	for _, c := range []struct {
		name, other, resource, first, target string
		collides                             bool
	}{
		{"both local", "invoice-blobs", "type: bucket", "", "runtime: docker-compose", true},
		{"another id", "invoice-images", "type: bucket", "", "runtime: docker-compose", false},
		{"one of them managed", "invoice-blobs", "type: bucket", ", composition: cloud-managed", "runtime: docker-compose", false},
		// The author wrote this name twice, and gets one database.
		{"two databases that state one name", "invoice-blobs", "type: db.sql, database: invoices", "", "runtime: docker-compose", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := givenOf(t, strings.ReplaceAll(entries, "OTHER", c.other)+
				"resources: {invoice_blobs: {"+c.resource+c.first+"}, "+c.other+": {"+c.resource+"}}\ntargets: {local: {"+c.target+"}}\n")
			if !c.collides {
				givenFindings(t, r)
				givenUsable(t, r, "local", true)
				return
			}
			givenFindings(t, r, givenFinding{code: givenCollision, target: "local", about: both, at: at})
			for _, f := range givenRefused(r) {
				if m := f.Diagnostic.Message + f.Diagnostic.Hint; !strings.Contains(m, "invoice_blobs") || !strings.Contains(m, "invoice-blobs") {
					t.Errorf("the finding does not name both: %s", f.Diagnostic.Text())
				}
			}
			givenUsable(t, r, "local", false)
			if got := givenBuilt(t, r, "local"); len(got.Resources) != 2 {
				t.Errorf("the resources are %q", givenResources(got))
			}
		})
	}
}

// The settings of one wagon alone are named after it, and two wagons can come to one name.
// It matters to an entry that provides or calls both.
func TestGivenWagonsWithOneSuffix(t *testing.T) {
	const entries = "entries: {web: {path: app, language: go}, api: {path: app, language: go}, job: {path: app, language: go}}\n"
	for _, c := range []struct {
		name, first, second string
		knows               bool
	}{
		{"provides both", "provider: web, callers: []", "provider: web, callers: []", true},
		{"calls both", "provider: api, callers: [web]", "provider: job, callers: [web]", true},
		{"provides one and calls the other", "provider: web, callers: []", "provider: api, callers: [web]", true},
		{"one entry for each", "provider: web, callers: []", "provider: api, callers: [job]", false},
	} {
		check := func(other string) Result {
			return givenOf(t, entries+"seams: {HTTPClient: {"+c.first+"}, "+other+": {"+c.second+"}}\n"+givenLocal)
		}
		t.Run(c.name, func(t *testing.T) {
			r := check("HttpClient")
			var want []givenFinding
			if c.knows {
				want = []givenFinding{{code: givenCollision, target: "local", orNone: true,
					about: []Subject{{Kind: OfEntry, ID: "web"}, {Kind: OfWagon, ID: "HTTPClient"}, {Kind: OfWagon, ID: "HttpClient"}},
					at:    []string{"/seams/HttpClient"}}}
			}
			givenFindings(t, r, want...)
			givenUsable(t, r, "local", !c.knows)
			givenFindings(t, check("HttpCaller"))
		})
	}
}

// Some names mean something to every process already, and no setting can take one.
func TestGivenReservedNames(t *testing.T) {
	stated := func(name string) string {
		return "entries: {web: {uses: [jobs]}}\nresources: {jobs: {type: queue, settings: {url: " + name + "}}}\n"
	}
	secret := func(id, name string) string {
		return "entries: {web: {uses: [" + id + "]}}\nsecrets: {" + id + ": {" + name + "}}\n"
	}
	derived := func(id string) string {
		return "entries: {web: {uses: [" + id + "]}}\nresources: {" + id + ": {type: cache}, other: {type: cache}}\n"
	}
	var (
		ofJobs = []string{"/resources/jobs", "/resources/jobs/settings/url"}
		about  = func(kind Kind, id string) []Subject {
			return []Subject{{Kind: OfEntry, ID: "web"}, {Kind: kind, ID: id}}
		}
	)
	for _, c := range []struct {
		name, bad, good string
		about           []Subject
		at              []string
	}{
		{"PORT, stated", stated("PORT"), stated("PORTS"), about(OfResource, "jobs"), ofJobs},
		{"the wagon settings, stated", stated("CARAVAN_RPC_PEERS"), stated("CARAVAN_PEERS"), about(OfResource, "jobs"), ofJobs},
		{"any name for wagons, stated", stated("CARAVAN_RPC_ANYTHING"), stated("CARAVAN_RPCS"), about(OfResource, "jobs"), ofJobs},
		{"PORT, a secret's name", secret("partner", "name: PORT"), secret("partner", "name: PORT_NUMBER"), about(OfSecret, "partner"), []string{"/secrets/partner", "/secrets/partner/name"}},
		{"a name for wagons, a secret's name", secret("partner", "name: CARAVAN_RPC_SHARED_SECRET"), secret("partner", "name: SHARED_SECRET"), about(OfSecret, "partner"), []string{"/secrets/partner", "/secrets/partner/name"}},
		{"PORT, a secret's id", secret("port", ""), secret("port", "name: HTTP_PORT"), about(OfSecret, "port"), []string{"/secrets/port"}},
		{"a name for wagons, a secret's id", secret("caravan-rpc-token", ""), secret("caravan-token", ""), about(OfSecret, "caravan-rpc-token"), []string{"/secrets/caravan-rpc-token"}},
		{"a name for wagons, a resource's id", derived("caravan_rpc"), derived("caravan"), about(OfResource, "caravan_rpc"), []string{"/resources/caravan_rpc"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := givenOf(t, c.bad+givenLocal)
			givenFindings(t, r, givenFinding{code: givenCollision, target: "local", orNone: true, about: c.about, at: givenAt(c.at...)})
			givenUsable(t, r, "local", false)
			givenFindings(t, givenOf(t, c.good+givenLocal))
		})
	}
}

// Both codes about settings have cases here. Another one needs its own.
func TestGivenCodesOfSettings(t *testing.T) {
	var codes []string
	for _, code := range diag.Codes() {
		if code.Area() == "settings" {
			codes = append(codes, code.String())
		}
	}
	same(t, codes, []string{givenCollision, givenUnknownDetail})
}

// Two supplied queues under one name leave both settings, and one that tells the engine, in
// whichever order they are used.
func TestGivenBothSettingsOfOneNameAreKept(t *testing.T) {
	for _, uses := range []string{"orders, refunds", "refunds, orders"} {
		r := givenOf(t, "entries: {web: {uses: ["+uses+"]}}\n"+
			"resources: {orders: {type: queue, composition: cloud-managed, settings: {url: INBOX}}, refunds: {type: queue, composition: cloud-managed, settings: {url: INBOX}}}\n"+givenLocal)
		givenSettings(t, givenUnit(t, givenBuilt(t, r, "local"), "web"),
			"INBOX caller | detail orders.url", "INBOX caller | detail refunds.url", "CARAVAN_QUEUE_BACKEND literal sqs | selector queue")
	}
}
