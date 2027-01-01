package naming

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/paulxiep/caravan/schema"
)

func names(r Resource) []string {
	var out []string
	for _, n := range r.Names() {
		out = append(out, n.Detail+"="+n.Setting)
	}
	return out
}

func TestNames(t *testing.T) {
	for _, c := range []struct {
		resource Resource
		want     []string
	}{
		{Resource{ID: "orders-db", Type: "db.sql", Sole: true}, []string{"url=DATABASE_URL", "host=DATABASE_HOST", "port=DATABASE_PORT",
			"database=DATABASE_NAME", "user=DATABASE_USER", "password=DATABASE_PASSWORD"}},
		{Resource{ID: "orders-db", Type: "db.sql"}, []string{"url=ORDERS_DB_URL", "host=ORDERS_DB_HOST", "port=ORDERS_DB_PORT",
			"database=ORDERS_DB_DATABASE", "user=ORDERS_DB_USER", "password=ORDERS_DB_PASSWORD"}},
		{Resource{ID: "jobs", Type: "queue", Sole: true}, []string{"url=QUEUE_URL"}},
		{Resource{ID: "files", Type: "bucket", Sole: true}, []string{"bucket=S3_BUCKET", "endpoint=S3_ENDPOINT_URL", "region=AWS_REGION",
			"access_key_id=AWS_ACCESS_KEY_ID", "secret_access_key=AWS_SECRET_ACCESS_KEY"}},
		{Resource{ID: "files", Type: "bucket", Stated: map[string]string{"region": "WHERE", "colour": "X"}}, []string{"bucket=FILES_BUCKET",
			"endpoint=FILES_ENDPOINT", "region=WHERE", "access_key_id=FILES_ACCESS_KEY_ID", "secret_access_key=FILES_SECRET_ACCESS_KEY"}},
		{Resource{ID: "hits", Type: "cache", Sole: true, Stated: map[string]string{"url": "DATABASE_URL"}}, []string{"url=DATABASE_URL"}},
		{Resource{ID: "hits", Type: "cache", Sole: true}, []string{"url=REDIS_URL"}},
		{Resource{ID: "k", Type: "kv", Sole: true}, []string{"url=KV_URL"}},
		{Resource{ID: "s", Type: "search", Sole: true}, []string{"url=OPENSEARCH_URL"}},
		{Resource{ID: "disk", Type: "volume", Sole: true}, nil},
		{Resource{ID: "x", Type: "stream", Sole: true}, nil},
	} {
		if got := names(c.resource); !slices.Equal(got, c.want) {
			t.Errorf("%+v:\n got %q\nwant %q", c.resource, got, c.want)
		}
	}
}

func TestSelector(t *testing.T) {
	got := fmt.Sprint(Selector("bucket"), " ", Selector("queue"), " ", Selector("db.sql")+Selector("volume")+Selector("stream"))
	if got != "CARAVAN_BLOB_BACKEND CARAVAN_QUEUE_BACKEND " {
		t.Errorf("the selectors are %q", got)
	}
}

// The secrecy of a detail follows from the engine, and so does the value of a selector.
func TestWhatFollowsFromTheEngine(t *testing.T) {
	for _, c := range []struct {
		kind, detail, engine string
		want                 bool
	}{
		{"queue", "url", "rabbitmq", true}, {"queue", "url", "redis-streams", true}, {"queue", "url", "sqs", false},
		{"db.sql", "url", "postgres", true}, {"db.sql", "host", "postgres", false}, {"db.sql", "colour", "postgres", false},
		{"bucket", "secret_access_key", "minio", true}, {"bucket", "access_key_id", "minio", false}, {"stream", "url", "x", false},
	} {
		if got := SecretDetail(c.kind, c.detail, c.engine); got != c.want {
			t.Errorf("%s of a %s on %s is secret: %t", c.detail, c.kind, c.engine, got)
		}
	}
	for _, c := range []struct{ kind, engine, want string }{
		{"bucket", "minio", "local-fs"}, {"bucket", "s3", "s3"}, {"queue", "sqs", "sqs"}, {"queue", "minio", ""}, {"cache", "redis", ""},
	} {
		if got, ok := SelectorValue(c.kind, c.engine); got != c.want || ok != (c.want != "") {
			t.Errorf("the selector of a %s on %s is %q", c.kind, c.engine, got)
		}
	}
	if got := Main("db.sql") + " " + Main("bucket") + " " + Main("volume") + Main("stream"); got != "url bucket " {
		t.Errorf("the main details are %q", got)
	}
}

func TestReserved(t *testing.T) {
	for name, want := range map[string]bool{"PORT": true, "CARAVAN_RPC_PEERS": true, "CARAVAN_RPC_": true,
		"PORTS": false, "DATABASE_PORT": false, "CARAVAN_RPC": false, "CARAVAN_QUEUE_BACKEND": false, "": false} {
		if Reserved(name) != want {
			t.Errorf("%q is reserved: %t", name, !want)
		}
	}
}

func TestSecret(t *testing.T) {
	if a, b := Secret("api-key", ""), Secret("api-key", "TOKEN"); a != "API_KEY" || b != "TOKEN" {
		t.Errorf("%q and %q", a, b)
	}
}

func TestKnown(t *testing.T) {
	if !Known("volume") || Known("stream") || Known("") {
		t.Error("the known types are not those of the table")
	}
}

// TestTableIsTheWholeFile: the table is read once, when the package starts, and a file that
// did not read would leave it empty or short without a word. So the file is read again here,
// with its error looked at, and the table must hold every type of it.
func TestTableIsTheWholeFile(t *testing.T) {
	var file struct {
		Types map[string]typeOfResource `json:"types"`
	}
	if err := json.Unmarshal(schema.Settings(), &file); err != nil {
		t.Fatalf("the file of setting names does not read: %v", err)
	}
	if len(file.Types) == 0 || len(table) != len(file.Types) {
		t.Fatalf("the file has %d types and the table %d", len(file.Types), len(table))
	}
	for name, want := range file.Types {
		if got, ok := table[name]; !ok || !reflect.DeepEqual(got, want) {
			t.Errorf("the table does not hold %q as the file states it", name)
		}
	}
}

// TestNamesDoNotGiveOutTheTable: what a caller writes into a returned name stays with that
// caller, so the next call gives the engines of the table again.
func TestNamesDoNotGiveOutTheTable(t *testing.T) {
	r := Resource{ID: "files", Type: "bucket", Sole: true}
	first := r.Names()
	i := slices.IndexFunc(first, func(n Name) bool { return len(n.Engines) > 0 })
	if i < 0 {
		t.Fatal("no detail of a bucket is for some engines only")
	}
	want := slices.Clone(first[i].Engines)
	was := first[i].Engines[0]
	// Put back, so that a table that was changed does not fail other tests as well.
	defer func() { first[i].Engines[0] = was }()
	first[i].Engines[0] = "unrelated"
	if got := r.Names()[i].Engines; !slices.Equal(got, want) {
		t.Errorf("after a write into the first result, %q is for %q, want %q", first[i].Detail, got, want)
	}
}
