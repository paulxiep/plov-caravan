package resolve

import (
	"strings"
	"testing"
)

// providedAlone is what an entry gets from the resource the_one, the only one of its type.
type providedAlone struct {
	engine   string
	settings []string
}

// The three ways in which a target provides a resource.
const (
	gateLocal        = "local"
	givenProvisioned = "provisioned"
	givenSupplied    = "supplied"
)

// givenTable is the resolution table, written out. The region of a bucket depends on the
// target too, and has tests of its own: here it is in the comparison alone.
var givenTable = []struct {
	name, resource string
	modes          map[string]providedAlone
}{
	{"a queue", "type: queue", map[string]providedAlone{
		gateLocal: {"redis-streams", []string{
			"CARAVAN_QUEUE_BACKEND = literal redis-streams",
			"QUEUE_URL secret = output the_one.url: redis://redis:6379",
		}},
		givenProvisioned: {"sqs", []string{"CARAVAN_QUEUE_BACKEND = literal sqs", "QUEUE_URL = output the_one.url"}},
		givenSupplied:    {"sqs", []string{"CARAVAN_QUEUE_BACKEND = literal sqs", "QUEUE_URL = caller"}},
	}},
	{"a queue of the other engine", "type: queue, variant: rabbitmq", map[string]providedAlone{
		gateLocal: {"rabbitmq", []string{
			"CARAVAN_QUEUE_BACKEND = literal rabbitmq",
			"QUEUE_URL secret = output the_one.url: amqp://guest:guest@rabbitmq:5672",
		}},
		givenProvisioned: {"sqs", []string{"CARAVAN_QUEUE_BACKEND = literal sqs", "QUEUE_URL = output the_one.url"}},
		givenSupplied:    {"sqs", []string{"CARAVAN_QUEUE_BACKEND = literal sqs", "QUEUE_URL = caller"}},
	}},
	{"a bucket", "type: bucket", map[string]providedAlone{
		gateLocal: {"minio", []string{
			"AWS_ACCESS_KEY_ID = output the_one.access_key_id: minioadmin",
			"AWS_SECRET_ACCESS_KEY secret = output the_one.secret_access_key: minioadmin",
			"CARAVAN_BLOB_BACKEND = literal local-fs",
			"S3_BUCKET = output the_one.bucket: the-one",
			"S3_ENDPOINT_URL = output the_one.endpoint: http://minio:9000",
		}},
		givenProvisioned: {"s3", []string{"CARAVAN_BLOB_BACKEND = literal s3", "S3_BUCKET = output the_one.bucket"}},
		givenSupplied:    {"s3", []string{"CARAVAN_BLOB_BACKEND = literal s3", "S3_BUCKET = caller"}},
	}},
	{"a database", "type: db.sql", map[string]providedAlone{
		gateLocal: {"postgres", []string{
			"DATABASE_HOST = output the_one.host: postgres",
			"DATABASE_NAME = output the_one.database: the_one",
			"DATABASE_PASSWORD secret = output the_one.password: caravan",
			"DATABASE_PORT = output the_one.port: 5432",
			"DATABASE_URL secret = output the_one.url: postgresql://caravan:caravan@postgres:5432/the_one",
			"DATABASE_USER = output the_one.user: caravan",
		}},
		givenProvisioned: {"postgres", []string{
			"DATABASE_HOST = output the_one.host",
			"DATABASE_NAME = output the_one.database",
			"DATABASE_PASSWORD secret = output the_one.password",
			"DATABASE_PORT = output the_one.port",
			"DATABASE_URL secret = output the_one.url",
			"DATABASE_USER = output the_one.user",
		}},
		givenSupplied: {"postgres", []string{
			"DATABASE_HOST = caller",
			"DATABASE_NAME = caller",
			"DATABASE_PASSWORD secret = caller",
			"DATABASE_PORT = caller",
			"DATABASE_URL secret = caller",
			"DATABASE_USER = caller",
		}},
	}},
	{"a cache", "type: cache", map[string]providedAlone{
		gateLocal:        {"redis", []string{"REDIS_URL secret = output the_one.url: redis://redis:6379"}},
		givenProvisioned: {"redis", []string{"REDIS_URL secret = output the_one.url"}},
		givenSupplied:    {"redis", []string{"REDIS_URL secret = caller"}},
	}},
	{"a search index", "type: search", map[string]providedAlone{
		gateLocal:        {"opensearch", []string{"OPENSEARCH_URL = output the_one.url: http://opensearch:9200"}},
		givenProvisioned: {"opensearch", []string{"OPENSEARCH_URL = output the_one.url"}},
		givenSupplied:    {"opensearch", []string{"OPENSEARCH_URL = caller"}},
	}},
}

// givenTargets are the kinds of targets, with the mode that each composition has there.
// An empty mode is one that the target does not have.
var givenTargets = []struct {
	name, target   string
	local, managed string
	region         map[string]string // of a unit with a bucket, by mode
	always         string            // the region of every unit that gets anything
}{
	{"plain Compose", onPlain, gateLocal, givenSupplied, map[string]string{gateLocal: "AWS_REGION = literal us-east-1"}, ""},
	{"hybrid Compose", onHybrid, gateLocal, givenProvisioned, nil, "AWS_REGION = literal eu-west-1"},
	{"aws", onAWS, "", givenProvisioned, map[string]string{givenProvisioned: "AWS_REGION = literal eu-west-1"}, ""},
}

// givenWays are who decides the composition. Each states the other one wherever a weaker
// place could.
var givenWays = []struct {
	name             string
	resource, target func(it, other string) string
	only             string // the one composition that it can decide, or empty
}{
	{"nothing", func(_, _ string) string { return "" }, func(_, _ string) string { return "" }, "oss-local"},
	{"the target's default", func(_, _ string) string { return "" }, func(it, _ string) string { return ", default_composition: " + it }, ""},
	{"the resource", func(it, _ string) string { return ", composition: " + it }, func(_, other string) string { return ", default_composition: " + other }, ""},
	{"the target's override", func(_, other string) string { return ", composition: " + other },
		func(it, other string) string {
			return ", default_composition: " + other + ", composition: {the_one: " + it + "}"
		}, ""},
	{"the mode of the target's override", func(_, other string) string { return ", composition: " + other },
		func(it, other string) string {
			return ", default_composition: " + other + ", composition: {the_one: {mode: " + it + "}}"
		}, ""},
}

func TestResolutionTable(t *testing.T) {
	for _, row := range givenTable {
		for _, target := range givenTargets {
			for _, way := range givenWays {
				for _, it := range []string{"oss-local", "cloud-managed"} {
					if way.only != "" && way.only != it {
						continue
					}
					mode, other := target.local, "cloud-managed"
					if it == "cloud-managed" {
						mode, other = target.managed, "oss-local"
					}
					t.Run(row.name+", "+it+" by "+way.name+" on "+target.name, func(t *testing.T) {
						// Something has to be managed where credentials are passed on. Nobody uses it.
						anchor := "cache"
						if row.resource == "type: cache" {
							anchor = "search"
						}
						r := givenBy(t, "entries: {web: {uses: [the_one]}, idle: {}}\nresources: {the_one: {"+row.resource+way.resource(it, other)+
							"}, anchor: {type: "+anchor+", composition: cloud-managed}}\n"+onOne(target.target+way.target(it, other)))
						if mode == "" {
							if got := givenState(r, "t"); got != "lacks resource the_one: no local engine" {
								t.Errorf("the target is %q", got)
							}
							return
						}
						built, want := gateBuilt(t, r, "t"), row.modes[mode]
						settings := append([]string{}, want.settings...)
						switch {
						case target.always != "":
							settings = append(settings, target.always)
						case row.resource == "type: bucket" && target.region[mode] != "":
							settings = append(settings, target.region[mode])
						}
						same(t, withoutKnownName(mode, gateSettings(gateUnit(t, built, "web"))), settings)
						same(t, gateSettings(gateUnit(t, built, "idle")), nil)
						describes(t, built, row.resource, want.engine, it)
					})
				}
			}
		}
	}
}

// withoutKnownName leaves out the name of a database that the target does not run itself.
// The definition says it, so that a result may know it.
func withoutKnownName(mode string, settings []string) []string {
	if mode != gateLocal {
		for i, s := range settings {
			if strings.HasPrefix(s, "DATABASE_NAME ") {
				settings[i] = strings.TrimSuffix(s, ": the_one")
			}
		}
	}
	return settings
}

// describes fails unless a result describes the_one so, and the resource that nobody uses
// beside it.
func describes(t *testing.T, r Resolved, resource, engine, composition string) {
	t.Helper()
	if len(r.Resources) != 2 {
		t.Fatalf("the resources are %+v", r.Resources)
	}
	for _, d := range r.Resources {
		if d.Name != "the_one" {
			continue
		}
		if !strings.HasPrefix(resource+",", "type: "+string(d.Type)+",") || d.Variant != engine || string(d.Composition) != composition {
			t.Errorf("the resource is %+v, and not of %s and %s", d, engine, composition)
		}
		if d.Type == "db.sql" {
			if len(d.Properties) != 1 || d.Properties["database"] != "the_one" {
				t.Errorf("the properties are %v", d.Properties)
			}
		} else if len(d.Properties) != 0 {
			t.Errorf("the properties are %v", d.Properties)
		}
		return
	}
	t.Errorf("the_one is not described: %+v", r.Resources)
}

// What a target's override says of an engine, and what a resource says of itself.
func TestEngineAndProperties(t *testing.T) {
	const redis, rabbit, sqs = "redis-streams", "rabbitmq", "sqs"
	for _, c := range []struct{ name, resource, target, engine, setting string }{
		{"a queue by default", "type: queue", onPlain, redis, "QUEUE_URL secret = output the_one.url: redis://redis:6379"},
		{"the engine of the override", "type: queue", onPlain + ", composition: {the_one: {variant: rabbitmq}}", rabbit, "QUEUE_URL secret = output the_one.url: amqp://guest:guest@rabbitmq:5672"},
		{"the engine of the override, over one of the resource", "type: queue, variant: rabbitmq", onPlain + ", composition: {the_one: {variant: redis-streams}}", redis, "QUEUE_URL secret = output the_one.url: redis://redis:6379"},
		{"both members of the override", "type: queue, composition: cloud-managed", onPlain + ", composition: {the_one: {mode: oss-local, variant: rabbitmq}}", rabbit, "QUEUE_URL secret = output the_one.url: amqp://guest:guest@rabbitmq:5672"},
		{"a managed queue that names a local engine", "type: queue, variant: rabbitmq", onPlain + onManaged, sqs, "QUEUE_URL = caller"},
		{"a managed queue that names none", "type: queue", onPlain + onManaged, sqs, "QUEUE_URL = caller"},
		{"a database with a name", "type: db.sql, database: books", onPlain, "postgres", "DATABASE_NAME = output the_one.database: books"},
		{"the address of a database with a name", "type: db.sql, database: books", onPlain, "postgres", "DATABASE_URL secret = output the_one.url: postgresql://caravan:caravan@postgres:5432/books"},
		{"the name of a setting", "type: queue, settings: {url: INBOX}", onPlain, redis, "INBOX secret = output the_one.url: redis://redis:6379"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := gateBuilt(t, givenBy(t, "entries: {web: {uses: [the_one]}}\nresources: {the_one: {"+c.resource+"}}\n"+onOne(c.target)), "t")
			if r.Resources[0].Variant != c.engine {
				t.Errorf("the engine is %s, not %s", r.Resources[0].Variant, c.engine)
			}
			if strings.Contains(c.resource, "books") && r.Resources[0].Properties["database"] != "books" {
				t.Errorf("the properties are %v", r.Resources[0].Properties)
			}
			got := gateSettings(gateUnit(t, r, "web"))
			for _, s := range got {
				if s == c.setting {
					return
				}
			}
			t.Errorf("%q is not in %q", c.setting, got)
		})
	}
}

// A database engine that no target has gives no result, wherever it is decided, and one
// that a target's override hides does no harm.
func TestEngineInEffect(t *testing.T) {
	const lacks = "lacks resource the_one: no such engine"
	for _, target := range []struct{ name, target string }{{"plain Compose", onPlain}, {"supplied", onPlain + onManaged}, {"aws", onAWS + onManaged}} {
		for _, c := range []struct{ name, resource, override, want string }{
			{"on the resource", "type: db.sql, variant: mysql", "", lacks},
			{"in the override", "type: db.sql", ", composition: {the_one: {variant: mysql}}", lacks},
			{"in the override, over another", "type: db.sql, variant: postgres", ", composition: {the_one: {variant: mysql}}", lacks},
			{"hidden by the override", "type: db.sql, variant: mysql", ", composition: {the_one: {variant: postgres}}", "a result"},
			{"nowhere", "type: db.sql", "", "a result"},
		} {
			t.Run(c.name+", "+target.name, func(t *testing.T) {
				r := givenBy(t, "entries: {web: {uses: [the_one]}}\nresources: {the_one: {"+c.resource+"}}\n"+onOne(target.target+c.override))
				if c.want == lacks {
					if got := givenState(r, "t"); got != lacks {
						t.Errorf("the target is %q", got)
					}
					return
				}
				if built := gateBuilt(t, r, "t"); built.Resources[0].Variant != "postgres" {
					t.Errorf("the engine is %s", built.Resources[0].Variant)
				}
			})
		}
	}
}

// The passwords that a local engine is fixed to are marked, and nothing else that is
// secret or managed is.
func TestFixedCredentials(t *testing.T) {
	text := `entries: {web: {uses: [jobs, files, orders, api_key]}}
resources: {jobs: {type: queue, variant: rabbitmq}, files: {type: bucket}, orders: {type: db.sql}}
secrets: {api_key: {}}
`
	marked := func(target string) map[string]bool {
		out := map[string]bool{}
		for _, s := range gateUnit(t, gateBuilt(t, givenBy(t, text+onOne(target)), "t"), "web").Settings {
			out[s.Name] = s.constant
		}
		return out
	}
	local := marked(onPlain)
	for _, name := range []string{"QUEUE_URL", "DATABASE_URL", "DATABASE_PASSWORD", "AWS_SECRET_ACCESS_KEY"} {
		if !local[name] {
			t.Errorf("%s is not marked", name)
		}
	}
	for _, name := range []string{"API_KEY", "AWS_REGION", "CARAVAN_QUEUE_BACKEND", "CARAVAN_BLOB_BACKEND"} {
		if is, there := local[name]; is || !there {
			t.Errorf("%s: there %v, marked %v", name, there, is)
		}
	}
	for _, target := range []string{onPlain + onManaged, onHybrid + onManaged, onAWS + onManaged} {
		for name, is := range marked(target) {
			if is {
				t.Errorf("%s is marked on a target with %s", name, target)
			}
		}
	}
}
