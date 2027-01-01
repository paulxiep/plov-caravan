package resolve

import (
	"maps"
	"testing"
)

// The names that the settings of a resource have: those of its type for the only one of it,
// else its id with the detail, and whatever "settings" says before either.
func TestGivenNamesOfDetails(t *testing.T) {
	const web = "entries: {web: {uses: [orders]}}\n"
	sole := []string{
		"DATABASE_URL* output orders.url | detail orders.url", "DATABASE_HOST output orders.host | detail orders.host",
		"DATABASE_PORT output orders.port | detail orders.port", "DATABASE_NAME output orders.database | detail orders.database",
		"DATABASE_USER output orders.user | detail orders.user", "DATABASE_PASSWORD* output orders.password | detail orders.password",
	}
	for _, c := range []struct {
		name, resources string
		settings        []string
	}{
		{"the only one", "orders: {type: db.sql}", sole},
		{"the only one of its type", "orders: {type: db.sql}, stock: {type: cache}", sole},
		{"a second one that nothing uses", "orders: {type: db.sql}, stock: {type: db.sql}", []string{
			"ORDERS_URL* output orders.url | detail orders.url", "ORDERS_HOST output orders.host | detail orders.host",
			"ORDERS_PORT output orders.port | detail orders.port", "ORDERS_DATABASE output orders.database | detail orders.database",
			"ORDERS_USER output orders.user | detail orders.user", "ORDERS_PASSWORD* output orders.password | detail orders.password",
		}},
		{"two names stated", "orders: {type: db.sql, settings: {url: SHOP_DSN, password: SHOP_PASS}}, stock: {type: db.sql}", []string{
			"SHOP_DSN* output orders.url | detail orders.url", "ORDERS_HOST output orders.host | detail orders.host",
			"ORDERS_PORT output orders.port | detail orders.port", "ORDERS_DATABASE output orders.database | detail orders.database",
			"ORDERS_USER output orders.user | detail orders.user", "SHOP_PASS* output orders.password | detail orders.password",
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := givenOf(t, web+"resources: {"+c.resources+"}\n"+givenLocal)
			givenFindings(t, r)
			givenUsable(t, r, "local", true)
			givenSettings(t, givenUnit(t, givenBuilt(t, r, "local"), "web"), c.settings...)
		})
	}
}

// A name for a detail that no resource of the type has is refused once, however many
// targets there are. It delivers nothing, and the rest is as it would be without it.
func TestGivenUnknownDetail(t *testing.T) {
	const twoTargets = "targets: {one: {runtime: docker-compose}, two: {runtime: docker-compose}}\n"
	ofQueue := []string{"QUEUE_URL* output thing.url | detail thing.url", "CARAVAN_QUEUE_BACKEND literal redis-streams | selector queue"}
	for _, c := range []struct {
		resource, unknown, detail string
		settings                  []string
	}{
		{"type: queue", "adress", "url", ofQueue},
		{"type: queue", "main", "url", ofQueue},
		{"type: bucket", "url", "bucket", []string{
			"S3_BUCKET output thing.bucket | detail thing.bucket", "S3_ENDPOINT_URL output thing.endpoint | detail thing.endpoint",
			"AWS_REGION literal us-east-1 | engine's region", "CARAVAN_BLOB_BACKEND literal local-fs | selector bucket",
			"AWS_ACCESS_KEY_ID output thing.access_key_id | detail thing.access_key_id", "AWS_SECRET_ACCESS_KEY* output thing.secret_access_key | detail thing.secret_access_key",
		}},
		{"type: cache", "host", "url", []string{"REDIS_URL* output thing.url | detail thing.url"}},
		{"type: search", "endpoint", "url", []string{"OPENSEARCH_URL output thing.url | detail thing.url"}},
		{"type: db.sql", "name", "database", []string{
			"DATABASE_URL* output thing.url | detail thing.url", "DATABASE_HOST output thing.host | detail thing.host",
			"DATABASE_PORT output thing.port | detail thing.port", "DATABASE_NAME output thing.database | detail thing.database",
			"DATABASE_USER output thing.user | detail thing.user", "DATABASE_PASSWORD* output thing.password | detail thing.password",
		}},
	} {
		t.Run(c.resource+", "+c.unknown, func(t *testing.T) {
			check := func(settings string) Result {
				return givenOf(t, "entries: {web: {uses: [thing]}}\nresources: {thing: {"+c.resource+settings+"}}\n"+twoTargets)
			}
			r := check(", settings: {" + c.unknown + ": THE_NAME}")
			givenFindings(t, r, givenFinding{code: givenUnknownDetail, about: []Subject{{Kind: OfResource, ID: "thing"}}, at: []string{"/resources/thing/settings/" + c.unknown}})
			for _, target := range []string{"one", "two"} {
				givenUsable(t, r, target, false)
				givenSettings(t, givenUnit(t, givenBuilt(t, r, target), "web"), c.settings...)
			}
			known := check(", settings: {" + c.detail + ": THE_NAME}")
			givenFindings(t, known)
			for _, target := range []string{"one", "two"} {
				givenUsable(t, known, target, true)
				if got := givenNamed(givenUnit(t, givenBuilt(t, known, target), "web"), "THE_NAME"); len(got) != 1 {
					t.Errorf("THE_NAME is delivered as %q", got)
				}
			}
		})
	}
	// A volume has no detail to name.
	r := givenOf(t, "entries: {web: {}}\nresources: {disk: {type: volume, size_gib: 1, settings: {path: DISK}}}\n"+givenLocal)
	givenFindings(t, r, givenFinding{code: givenUnknownDetail, about: []Subject{{Kind: OfResource, ID: "disk"}}, at: []string{"/resources/disk/settings/path"}})
}

// A detail that the type has, and that this target does not deliver, can be named all the
// same.
func TestGivenDetailThatIsNotDelivered(t *testing.T) {
	r := givenOf(t, "entries: {web: {uses: [assets]}}\n"+
		"resources: {assets: {type: bucket, settings: {endpoint: ASSETS_AT, access_key_id: ASSETS_KEY, secret_access_key: ASSETS_SECRET}}}\n"+
		"targets: {cloud: {"+givenCloud+"}, local: {runtime: docker-compose}}\n")
	givenFindings(t, r)
	givenUsable(t, r, "cloud", true)
	givenSettings(t, givenUnit(t, givenBuilt(t, r, "cloud"), "web"),
		"S3_BUCKET output assets.bucket | detail assets.bucket", "AWS_REGION literal eu-west-1 | target's region", "CARAVAN_BLOB_BACKEND literal s3 | selector bucket")
	givenSettings(t, givenUnit(t, givenBuilt(t, r, "local"), "web"),
		"S3_BUCKET output assets.bucket | detail assets.bucket", "ASSETS_AT output assets.endpoint | detail assets.endpoint",
		"AWS_REGION literal us-east-1 | engine's region", "CARAVAN_BLOB_BACKEND literal local-fs | selector bucket",
		"ASSETS_KEY output assets.access_key_id | detail assets.access_key_id", "ASSETS_SECRET* output assets.secret_access_key | detail assets.secret_access_key")
}

// What one target overrides changes what that target gets, and no other.
func TestGivenOverrideOfOneTarget(t *testing.T) {
	const definition = "entries: {web: {uses: [jobs]}}\nresources: {jobs: {type: queue}}\ntargets: {one: {runtime: docker-compose}, two: {runtime: docker-compose"
	local := func(engine string) []string {
		return []string{"QUEUE_URL* output jobs.url | detail jobs.url", "CARAVAN_QUEUE_BACKEND literal " + engine + " | selector queue"}
	}
	for _, c := range []struct {
		override, resource string
		settings           []string
	}{
		{"", "jobs queue redis-streams oss-local", local("redis-streams")},
		{", composition: {jobs: {mode: oss-local, variant: rabbitmq}}", "jobs queue rabbitmq oss-local", local("rabbitmq")},
		{", composition: {jobs: cloud-managed}", "jobs queue sqs cloud-managed", givenSuppliedQueue},
	} {
		r := givenOf(t, definition+c.override+"}}\n")
		givenFindings(t, r)
		one, two := givenBuilt(t, r, "one"), givenBuilt(t, r, "two")
		same(t, givenResources(one), []string{"jobs queue redis-streams oss-local"})
		givenSettings(t, givenUnit(t, one, "web"), local("redis-streams")...)
		same(t, givenResources(two), []string{c.resource})
		givenSettings(t, givenUnit(t, two, "web"), c.settings...)
	}
}

// The name of a database is the one it states, or its id.
func TestGivenDatabaseName(t *testing.T) {
	for _, c := range []struct{ stated, want string }{{"", "orders"}, {", database: shop_main", "shop_main"}} {
		r := givenOf(t, "entries: {web: {uses: [orders]}}\nresources: {orders: {type: db.sql"+c.stated+"}}\n"+
			"targets: {local: {runtime: docker-compose}, cloud: {"+givenCloud+"}}\n")
		givenFindings(t, r)
		for _, target := range []string{"local", "cloud"} {
			givenUsable(t, r, target, true)
			got := givenBuilt(t, r, target)
			if len(got.Resources) != 1 || !maps.Equal(got.Resources[0].Properties, map[string]string{"database": c.want}) {
				t.Errorf("%s: the resources are %+v", target, got.Resources)
			}
		}
		for _, s := range givenUnit(t, givenBuilt(t, r, "local"), "web").Settings {
			if s.Name == "DATABASE_NAME" && (s.value == nil || *s.value != c.want) {
				t.Errorf("DATABASE_NAME does not hold %s", c.want)
			}
		}
	}
}
