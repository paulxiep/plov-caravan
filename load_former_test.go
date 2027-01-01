package caravan_test

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan"
	"github.com/paulxiep/caravan/internal/display"
	"github.com/paulxiep/caravan/internal/edit"
	"github.com/paulxiep/caravan/internal/fate"
	"github.com/paulxiep/caravan/internal/load"
	"github.com/paulxiep/caravan/internal/resolve"
)

// former has the keys and the words of the format from before there was a version, each in
// a file that is sound otherwise.
var former = []struct {
	name, pointer string
	// text has an "@" before the value at the place that is asked about. What complete adds
	// is left out.
	text string
	// says is a part of the hint.
	says string
	// followed is the text once the hint is followed.
	followed string
	// key is the key of the format that the old one stands for.
	key string
}{
	{"a secret from elsewhere", "/secrets/key/from", "secrets: { key: { from: @vault } }",
		"with its entry there", "secrets: { key: { from: env } }", ""},
	{"an entry's dockerfile", "/entries/api/dockerfile", "entries: { api: { dockerfile: @D } }",
		`state it as "build.dockerfile"`, "entries: { api: {} }", ""},
	{"an entry's build target", "/entries/api/runtime_target", "entries: { api: { runtime_target: @prod } }",
		`state it as "build.target"`, "entries: { api: {} }", ""},
	{"an entry's env_file", "/entries/api/env_file", "entries: { api: { env_file: @.env } }",
		`state it as "env_file"`, "entries: { api: {} }", ""},
	{"an entry's dockerfile that holds nothing", "/entries/api/dockerfile", "entries: { api: { dockerfile: @'' } }",
		"which holds nothing", "entries: { api: {} }", ""},
	{"a stream trigger", "/entries/api/triggers/0/stream", "entries: { api: { triggers: [ { stream: @{ from: x } } ] } }",
		"remove the trigger: the format has nothing in its place", "entries: { api: { triggers: [] } }", ""},
	{"public of an http trigger", "/entries/api/triggers/0/http/public", "entries: { api: { triggers: [ { http: { port: 80, public: @true } } ] } }",
		"remove it: this version", "entries: { api: { triggers: [ { http: { port: 80 } } ] } }", ""},
	{"public of an http trigger, alone", "/entries/api/triggers/0/http/public", "entries: { api: { triggers: [ { http: { public: @false } } ] } }",
		"remove it and leave an empty map, {}", "entries: { api: { triggers: [ { http: {} } ] } }", ""},
	{"a path of an http trigger", "/entries/api/triggers/0/http/path", "entries: { api: { triggers: [ { http: { path: @/ } } ] } }",
		`remove "path"`, "entries: { api: { triggers: [ { http: {} } ] } }", ""},

	{"a wagon's path", "/seams/Render/path", "entries: { api: { path: api } }\nseams: { Render: { path: @api } }",
		`replace "path" by "provider"`, "entries: { api: { path: api } }\nseams: { Render: { provider: api } }", "provider"},
	{"a wagon's path beside other entries", "/seams/Render/path", "entries: { api: { path: api }, web: { path: web } }\nseams: { Render: { path: @api } }",
		`under "callers"`, "entries: { api: { path: api }, web: { path: web } }\nseams: { Render: { provider: api, callers: [ api ] } }", "provider"},
	{"a wagon's path that several entries have", "/seams/Render/path", "entries: { api: { path: api }, web: { path: api } }\nseams: { Render: { path: @api } }",
		"several entries have this path", "entries: { api: { path: api }, web: { path: api } }\nseams: { Render: { provider: web } }", "provider"},
	{"a wagon's path that no entry has", "/seams/Render/path", "entries: { api: { path: api } }\nseams: { Render: { path: @other } }",
		"no entry is found by this path", "entries: { api: { path: api } }\nseams: { Render: { provider: api } }", "provider"},
	{"a wagon's path beside its provider", "/seams/Render/path", "entries: { api: { path: api } }\nseams: { Render: { path: @api, provider: api } }",
		`remove "path"`, "entries: { api: { path: api } }\nseams: { Render: { provider: api } }", "provider"},
	{"a wagon's path beside another provider", "/seams/Render/path", "entries: { api: { path: api }, web: { path: web } }\nseams: { Render: { path: @api, provider: web } }",
		"decide which holds", "entries: { api: { path: api }, web: { path: web } }\nseams: { Render: { provider: web } }", "provider"},
	{"a wagon's dockerfile", "/seams/Render/dockerfile", "entries: { api: {} }\nseams: { Render: { dockerfile: @D } }",
		`remove "dockerfile"`, "entries: { api: {} }\nseams: { Render: {} }", ""},
	{"a wagon's env_file", "/seams/Render/env_file", "entries: { api: {} }\nseams: { Render: { env_file: @.env } }",
		`remove "env_file"`, "entries: { api: {} }\nseams: { Render: {} }", ""},
	{"a wagon's uses", "/seams/Render/uses", "entries: { api: { uses: [ jobs ] } }\nresources: { jobs: { type: queue } }\nseams: { Render: { uses: @[ jobs ] } }",
		`remove "uses"`, "entries: { api: { uses: [ jobs ] } }\nresources: { jobs: { type: queue } }\nseams: { Render: {} }", ""},
	{"a wagon's uses that its provider lacks", "/seams/Render/uses", "entries: { api: {} }\nresources: { jobs: { type: queue } }\nseams: { Render: { uses: @[ jobs ] } }",
		`remove "uses" here`, "entries: { api: { uses: [ jobs ] } }\nresources: { jobs: { type: queue } }\nseams: { Render: {} }", ""},
	{"a wagon's impl", "/seams/Render/impl", "entries: { api: {} }\nseams: { Render: { impl: @x } }",
		`remove "impl"`, "entries: { api: {} }\nseams: { Render: {} }", ""},
	{"a build stage of a wagon that is no function", "/seams/Render/image_target", "entries: { api: {} }\nseams: { Render: { image_target: @fn } }",
		`remove "image_target"`, "entries: { api: {} }\nseams: { Render: {} }", ""},
	{"a wagon's build stage", "/seams/Render/image_target", "entries: { api: {} }\nseams: { Render: { image_target: @fn } }\ntargets: { prod: { runtime: aws, region: eu-west-1, backend: { bucket: b, lock_table: l }, entries: { api: container }, seams: { Render: function } } }",
		`rename "image_target" to "function_stage"`, "entries: { api: {} }\nseams: { Render: { function_stage: fn } }\ntargets: { prod: { runtime: aws, region: eu-west-1, backend: { bucket: b, lock_table: l }, entries: { api: container }, seams: { Render: function } } }", "function_stage"},
	{"a wagon's build stage beside the same", "/seams/Render/image_target", "entries: { api: {} }\nseams: { Render: { image_target: @fn, function_stage: fn } }\ntargets: { prod: { runtime: aws, region: eu-west-1, backend: { bucket: b, lock_table: l }, entries: { api: container }, seams: { Render: function } } }",
		`remove "image_target", since`, "entries: { api: {} }\nseams: { Render: { function_stage: fn } }\ntargets: { prod: { runtime: aws, region: eu-west-1, backend: { bucket: b, lock_table: l }, entries: { api: container }, seams: { Render: function } } }", "function_stage"},
	{"a wagon's build stage beside another", "/seams/Render/image_target", "entries: { api: {} }\nseams: { Render: { image_target: @fn, function_stage: other } }\ntargets: { prod: { runtime: aws, region: eu-west-1, backend: { bucket: b, lock_table: l }, entries: { api: container }, seams: { Render: function } } }",
		"decide which holds", "entries: { api: {} }\nseams: { Render: { function_stage: fn } }\ntargets: { prod: { runtime: aws, region: eu-west-1, backend: { bucket: b, lock_table: l }, entries: { api: container }, seams: { Render: function } } }", "function_stage"},

	{"a resource's kind", "/resources/db/kind", "resources: { db: { type: db.sql, database: x, kind: @postgres } }",
		`rename "kind" to "variant"`, "resources: { db: { type: db.sql, database: x, variant: postgres } }", "variant"},
	{"a resource's kind beside the same", "/resources/db/kind", "resources: { db: { type: db.sql, database: x, kind: @postgres, variant: postgres } }",
		`remove "kind", since`, "resources: { db: { type: db.sql, database: x, variant: postgres } }", "variant"},
	{"a resource's kind beside another", "/resources/db/kind", "resources: { db: { type: db.sql, database: x, kind: @postgres, variant: mysql } }",
		"decide which holds", "resources: { db: { type: db.sql, database: x, variant: mysql } }", "variant"},
	{"a resource's kind that is no engine", "/resources/db/kind", "resources: { db: { type: db.sql, database: x, kind: @table } }",
		`write one under "variant"`, "resources: { db: { type: db.sql, database: x, variant: mysql } }", "variant"},
	{"a resource's user", "/resources/db/user", "resources: { db: { type: db.sql, database: x, user: @u } }",
		`remove "user"`, "resources: { db: { type: db.sql, database: x } }", ""},
	{"a resource's password", "/resources/db/password", "resources: { db: { type: db.sql, database: x, password: @p } }",
		`remove "password"`, "resources: { db: { type: db.sql, database: x } }", ""},
	{"a database's name", "/resources/db/dbname", "resources: { db: { type: db.sql, dbname: @x } }",
		`rename "dbname" to "database"`, "resources: { db: { type: db.sql, database: x } }", "database"},
	{"a database's name that is a number", "/resources/db/dbname", "resources: { db: { type: db.sql, dbname: @42 } }",
		"put its value in quotes", "resources: { db: { type: db.sql, database: '42' } }", "database"},
	{"a database's name beside the same", "/resources/db/dbname", "resources: { db: { type: db.sql, dbname: @x, database: x } }",
		`remove "dbname", since`, "resources: { db: { type: db.sql, database: x } }", "database"},
	{"a database's name that is null", "/resources/db/dbname", "resources: { db: { type: db.sql, dbname: @null } }",
		`state "database" beside it`, "resources: { db: { type: db.sql, database: x } }", "database"},
	{"a database's name beside another", "/resources/db/dbname", "resources: { db: { type: db.sql, dbname: @x, database: y } }",
		"decide which holds", "resources: { db: { type: db.sql, database: x } }", "database"},
	{"a queue's database name", "/resources/jobs/dbname", "resources: { jobs: { type: queue, dbname: @x } }",
		`remove "dbname"`, "resources: { jobs: { type: queue } }", ""},

	{"a secret's path in the environment", "/secrets/key/path", "secrets: { key: { from: env, path: @API_KEY } }",
		`rename "path" to "name"`, "secrets: { key: { from: env, name: API_KEY } }", "name"},
	{"a secret's path that is no setting name", "/secrets/key/path", "secrets: { key: { from: env, path: @prod/key } }",
		`write one under "name"`, "secrets: { key: { from: env, name: API_KEY } }", "name"},
	{"a secret's path beside a name", "/secrets/key/path", "secrets: { key: { from: env, path: @API_KEY, name: OTHER } }",
		"decide which holds", "secrets: { key: { from: env, name: API_KEY } }", "name"},
	{"a secret's path in a store", "/secrets/key/path", "secrets: { key: { from: store, path: @prod/key } }",
		`rename "path" to "id"`, "secrets: { key: { from: store, id: prod/key } }", "id"},
	{"a secret's path in a store that is a number", "/secrets/key/path", "secrets: { key: { from: store, path: @42 } }",
		"put its value in quotes", "secrets: { key: { from: store, id: '42' } }", "id"},
	{"a secret's path in a store that holds nothing", "/secrets/key/path", "secrets: { key: { from: store, path: @'' } }",
		`and state "id"`, "secrets: { key: { from: store, id: prod/key } }", "id"},
	{"a secret's path beside an id", "/secrets/key/path", "secrets: { key: { from: store, path: @prod/key, id: other } }",
		"decide which holds", "secrets: { key: { from: store, id: other } }", "id"},

	{"a target's profile", "/targets/cloud/aws_profile", "targets: { cloud: { runtime: aws, region: r, aws_profile: @p } }",
		"AWS_PROFILE", "targets: { cloud: { runtime: aws, region: r } }", ""},
	{"a target's network", "/targets/cloud/vpc", "targets: { cloud: { runtime: aws, region: r, vpc: @v } }",
		"remove it: a network", "targets: { cloud: { runtime: aws, region: r } }", ""},
	{"a target's namespace", "/targets/cloud/cloud_map_namespace", "targets: { cloud: { runtime: aws, region: r, cloud_map_namespace: @v } }",
		"remove it: a namespace", "targets: { cloud: { runtime: aws, region: r } }", ""},
	{"a target's cluster", "/targets/cloud/ecs_cluster_name", "targets: { cloud: { runtime: aws, region: r, ecs_cluster_name: @v } }",
		"remove it: a cluster", "targets: { cloud: { runtime: aws, region: r } }", ""},
	{"a kind on a target", "/targets/cloud/composition/db/kind", database + "targets: { cloud: { runtime: aws, region: r, composition: { db: { mode: cloud-managed, kind: @postgres } } } }",
		`rename "kind" to "variant"`, database + "targets: { cloud: { runtime: aws, region: r, composition: { db: { mode: cloud-managed, variant: postgres } } } }", "variant"},
	{"a kind on a target beside another variant", "/targets/cloud/composition/db/kind", database + "targets: { cloud: { runtime: aws, region: r, composition: { db: { variant: mysql, kind: @postgres } } } }",
		"decide which holds", database + "targets: { cloud: { runtime: aws, region: r, composition: { db: { variant: postgres } } } }", "variant"},
	{"a kind of a managed queue on a target", "/targets/cloud/composition/jobs/kind", queue + "targets: { cloud: { runtime: aws, region: r, composition: { jobs: { mode: cloud-managed, kind: @rabbitmq } } } }",
		`remove "kind"`, queue + "targets: { cloud: { runtime: aws, region: r, composition: { jobs: { mode: cloud-managed } } } }", ""},

	{"the type stream", "/resources/jobs/type", "resources: { jobs: { type: @stream } }",
		"remove the resource", "resources: {}", ""},
	{"the type llm", "/resources/jobs/type", "resources: { jobs: { type: @llm } }",
		"a model is not a resource", "resources: {}", ""},
	{"by-id for a resource", "/resources/jobs/composition", "resources: { jobs: { type: queue, composition: @by-id } }",
		"the default of the target then applies", queue, ""},
	{"by-id for a target", "/targets/cloud/default_composition", "targets: { cloud: { runtime: aws, region: r, default_composition: @by-id } }",
		`"oss-local" then applies`, "targets: { cloud: { runtime: aws, region: r } }", ""},
	{"by-id for a resource on a target", "/targets/cloud/composition/jobs", queue + "targets: { cloud: { runtime: aws, region: r, composition: { jobs: @by-id } } }",
		"the composition of the resource or the default of the target then applies", queue + "targets: { cloud: { runtime: aws, region: r, composition: {} } }", ""},
	{"by-id as a mode on a target", "/targets/cloud/composition/db/mode", database + "targets: { cloud: { runtime: aws, region: r, composition: { db: { mode: @by-id, variant: mysql } } } }",
		"remove it", database + "targets: { cloud: { runtime: aws, region: r, composition: { db: { variant: mysql } } } }", ""},
	{"by-id as all that a target states", "/targets/cloud/composition/jobs/mode", queue + "targets: { cloud: { runtime: aws, region: r, composition: { jobs: { mode: @by-id } } } }",
		`remove what this target states for the resource, which is "mode" alone`, queue + "targets: { cloud: { runtime: aws, region: r, composition: {} } }", ""},
	{"the runtime fargate", "/targets/cloud/runtime", "targets: { cloud: { runtime: @fargate, region: r } }",
		`write "aws"`, "targets: { cloud: { runtime: aws, region: r } }", ""},

	{"an entry as lambda on aws", "/targets/cloud/entries/api", "entries: { api: {}, web: {} }\ntargets: { cloud: { runtime: aws, region: r, entries: { api: @lambda, web: container } } }",
		"remove the entry from the map", "entries: { api: {}, web: {} }\ntargets: { cloud: { runtime: aws, region: r, entries: { web: container } } }", ""},
	{"an entry as batch on aws", "/targets/cloud/entries/api", "entries: { api: {}, web: {} }\ntargets: { cloud: { runtime: aws, region: r, entries: { api: @batch, web: container } } }",
		"remove the entry from the map", "entries: { api: {}, web: {} }\ntargets: { cloud: { runtime: aws, region: r, entries: { web: container } } }", ""},
	{"the only entry of a map as lambda on aws", "/targets/cloud/entries/api", "targets: { cloud: { runtime: aws, region: r, entries: { api: @lambda } } }",
		"keep the map", "targets: { cloud: { runtime: aws, region: r, entries: { api: container } } }", ""},
	{"an entry as lambda on docker-compose", "/targets/dev/entries/api", "targets: { dev: { runtime: docker-compose, entries: { api: @lambda } } }",
		`write "container"`, "targets: { dev: { runtime: docker-compose, entries: { api: container } } }", ""},
	{"an entry as batch on docker-compose", "/targets/dev/entries/api", "targets: { dev: { runtime: docker-compose, entries: { api: @batch } } }",
		`write "container"`, "targets: { dev: { runtime: docker-compose, entries: { api: container } } }", ""},
	{"a wagon as lambda on aws", "/targets/cloud/seams/Render", "seams: { Render: {} }\ntargets: { cloud: { runtime: aws, region: r, seams: { Render: @lambda } } }",
		`write "function"`, "seams: { Render: {} }\ntargets: { cloud: { runtime: aws, region: r, seams: { Render: function } } }", ""},
	{"a wagon as lambda on docker-compose", "/targets/dev/seams/Render", "seams: { Render: {} }\ntargets: { dev: { runtime: docker-compose, seams: { Render: @lambda } } }",
		`or "inproc"`, "seams: { Render: {} }\ntargets: { dev: { runtime: docker-compose, seams: { Render: inproc } } }", ""},
}

const (
	database = "resources: { db: { type: db.sql, database: x } }\n"
	queue    = "resources: { jobs: { type: queue } }\n"
)

// complete adds what every definition needs and a text does not have.
func complete(text string) string {
	text += "\nname: shop\n"
	for key, member := range map[string]string{"entries": "{ api: {} }", "targets": "{ local: { runtime: docker-compose } }"} {
		if !strings.HasPrefix(text, key+":") && !strings.Contains(text, "\n"+key+":") {
			text += key + ": " + member + "\n"
		}
	}
	return text
}

// formerFindings are the findings of the rows of the older format that ask for a change.
func formerFindings(ds caravan.Diagnostics) caravan.Diagnostics {
	return slices.DeleteFunc(slices.Clone(ds), func(d caravan.Diagnostic) bool {
		return d.Code == "definition.version-missing" || d.Code == "fate.default-changed"
	})
}

// unnamed takes the names of the author's things out of a hint for a file without a
// version. The hint for one that states its version has none.
var unnamed = strings.NewReplacer(` ("api")`, "", ` ("web")`, "", ` ("api" and "web")`, "", `the entry "api"`, "the entry that implements the wagon", `add "jobs" to`, "add what is named here and not there to")

var tellsAnEdit = regexp.MustCompile(`(^|[ ,:] ?)(rename|remove|replace|write|add|put|decide) `)

// TestLoadOneAnswer: an old key or word gets one finding and one answer, whether or not
// the file states its version, and at text that is read in more than one place one rule
// and no edit. Once the answer is followed, nothing is left to do. The key it names is
// the same whether or not an edit may be told, and none is to be renamed to a key that is
// there.
func TestLoadOneAnswer(t *testing.T) {
	for _, c := range former {
		for mark, plain := range map[string]bool{"": true, "&shared ": false} {
			text := complete(strings.Replace(c.text, "@", mark, 1))
			_, without := loadText(text)
			d, with := loadText(stated + text)
			without = formerFindings(without)
			if d != nil || len(without) != 1 || len(with) != 1 || without[0].Pointer != c.pointer || !strings.HasPrefix(c.pointer, with[0].Pointer) {
				t.Errorf("%s: without the version\n%+v\nand with it\n%+v", c.name, without, with)
				continue
			}
			hint := with[0].Hint
			if hint != unnamed.Replace(without[0].Hint) {
				t.Errorf("%s: without the version\n%s\nand with it\n%s", c.name, without[0].Hint, hint)
			}
			if plain && (!strings.Contains(hint, c.says) || strings.Contains(hint, display.EditReachesFurther)) {
				t.Errorf("%s: %q does not say %q", c.name, hint, c.says)
			}
			if rule, shared := strings.CutSuffix(hint, "; "+display.EditReachesFurther); !plain && (!shared || strings.Contains(rule, display.EditReachesFurther) || tellsAnEdit.MatchString(rule)) {
				t.Errorf("%s, at shared text: %q", c.name, hint)
			}

			read, _ := load.Read("f", []byte(stated+text))
			for _, advise := range []bool{true, false} {
				if _, key := fate.Hint(read.Tree, c.pointer, advise, read.Places.Plain); key != c.key {
					t.Errorf("%s: it stands for %q where an edit may be told: %t, want %q", c.name, key, advise, c.key)
				}
			}
			holder := c.pointer[:strings.LastIndexByte(c.pointer, '/')+1]
			if _, there := read.Places.At(holder + c.key); c.key != "" && there && regexp.MustCompile(`(rename|replace) `).MatchString(hint) {
				t.Errorf("%s: %q, and that key is there", c.name, hint)
			}
		}
		if d, ds := loadText(stated + complete(c.followed)); d == nil || len(ds) > 0 {
			t.Errorf("%s: once the hint is followed, %+v", c.name, ds)
		}
		if _, ds := loadText(complete(c.followed)); len(formerFindings(ds)) > 0 {
			t.Errorf("%s: once the hint is followed without the version, %+v", c.name, ds)
		}
	}
}

// TestLoadFormerKeysAreTried: every row that gives a hint has a case in former, and so
// has every key that one names. The keys of a later version have hints of their own in a
// file that states its version.
func TestLoadFormerKeysAreTried(t *testing.T) {
	for _, r := range fate.Rows() {
		if r.Place == "" || r.Absent || strings.HasPrefix(r.Code.String(), "fate.default") || r.Code.String() == "fate.changed" {
			continue
		}
		place := regexp.MustCompile("^" + strings.ReplaceAll(regexp.QuoteMeta(r.Place), `\*`, "[^/]+") + "$")
		if !slices.ContainsFunc(former, func(c struct{ name, pointer, text, says, followed, key string }) bool {
			return place.MatchString(c.pointer) && c.key == r.Becomes
		}) {
			t.Errorf("no case for the row %s", r.ID)
		}
	}
}

// TestLoadStreamBesideAnother: where a trigger has another key as well, that there are two
// is what is wrong, and the other one stays.
func TestLoadStreamBesideAnother(t *testing.T) {
	_, ds := loadText(stated + complete("entries: { api: { triggers: [ { http: {}, stream: {} } ] } }"))
	if len(ds) != 1 || ds[0].Code != "definition.reserved" || !strings.HasPrefix(ds[0].Hint, `remove it: "http" is there`) {
		t.Errorf("%+v", ds)
	}
}

// follow does what a hint says of the "kind" that a target states for a resource, and
// returns the definition with its version, in JSON.
func follow(t *testing.T, text, resource, hint string) string {
	t.Helper()
	read, _ := load.Read("f", []byte(text))
	at := "/targets/dev/composition/" + resource
	var edits []edit.Edit
	switch {
	case strings.HasPrefix(hint, "remove what this target states for the resource"):
		edits = []edit.Edit{{Action: edit.Remove, Pointer: at}}
	case strings.HasPrefix(hint, `remove "kind"`):
		edits = []edit.Edit{{Action: edit.Remove, Pointer: at + "/kind"}}
	case hint == `rename "kind" to "variant"`:
		kind := read.Tree.(map[string]any)["targets"].(map[string]any)["dev"].(map[string]any)["composition"].(map[string]any)[resource].(map[string]any)["kind"]
		edits = []edit.Edit{{Action: edit.Remove, Pointer: at + "/kind"}, {Action: edit.Set, Pointer: at + "/variant", Value: kind}}
	default:
		t.Fatalf("a hint that nothing here can follow: %q", hint)
	}
	tree, fault := edit.Apply(read.Tree, append(edits, edit.Edit{Action: edit.Set, Pointer: "/caravan", Value: "0.1"})...)
	if fault != nil {
		t.Fatal(fault)
	}
	data, err := json.Marshal(tree)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// TestLoadKindOnTarget: the "kind" that a target states for a queue or a bucket goes where
// the resource is managed there, by whichever of the three places decides it, and is
// renamed where it is local. What comes out is a definition that no rule on variants
// objects to.
func TestLoadKindOnTarget(t *testing.T) {
	const managed, local = "cloud-managed", "oss-local"
	services := &resolve.ComposeFile{Name: "compose.yaml", Data: []byte("services: { api: { image: api } }\n")}
	for resource, engine := range map[string]string{"queue": "rabbitmq", "bucket": "minio"} {
		for _, c := range []struct {
			name                 string
			mode, own, byDefault string // what each place states, if anything
			hint                 string
			left                 string // what the target then states for the resource
		}{
			{"managed by the target's mode", managed, local, local, "remove", `{"mode":"cloud-managed"}`},
			{"managed by the mode alone", managed, "", "", "remove", `{"mode":"cloud-managed"}`},
			{"managed by the resource", "", managed, local, "remove", `null`},
			{"managed by the target's default", "", "", managed, "remove", `null`},
			{"local by the target's mode", local, managed, managed, "rename", `{"mode":"oss-local","variant":"` + engine + `"}`},
			{"local by the resource", "", local, managed, "rename", `{"variant":"` + engine + `"}`},
			{"local by the target's default", "", "", local, "rename", `{"variant":"` + engine + `"}`},
			{"local since nothing is stated", "", "", "", "rename", `{"variant":"` + engine + `"}`},
		} {
			member := func(key, value string) string {
				if value == "" {
					return ""
				}
				return key + ": " + value + ", "
			}
			passes := "" // a target may pass credentials only where something is managed
			if c.hint == "remove" {
				passes = "true"
			}
			text := fmt.Sprintf("name: shop\nentries: { api: { uses: [ it ] } }\nresources: { it: { %stype: %s } }\n"+
				"targets: { dev: { runtime: docker-compose, region: r, backend: { bucket: b, lock_table: l }, %s%scomposition: { it: { %skind: %s } } } }\n",
				member("composition", c.own), resource, member("creds_passthrough", passes), member("default_composition", c.byDefault), member("mode", c.mode), engine)
			_, without := loadText(text)
			_, with := loadText(stated + text)
			without = formerFindings(without)
			if len(without) != 1 || len(with) != 1 || without[0].Hint != with[0].Hint || !strings.HasPrefix(with[0].Hint, c.hint) {
				t.Errorf("%s, %s: without the version\n%+v\nand with it\n%+v", resource, c.name, without, with)
				continue
			}
			rules := func(text string) caravan.Diagnostics {
				d, ds := loadText(text)
				if d == nil {
					return ds
				}
				return resolve.Check(d, resolve.Inputs{Compose: services}, resolve.EveryTarget()).Diagnostics
			}
			followed := follow(t, text, "it", with[0].Hint)
			if ds := rules(followed); len(ds) > 0 {
				t.Errorf("%s, %s: once the hint is followed, %+v in\n%s", resource, c.name, ds, followed)
			}
			var got struct {
				Targets map[string]struct {
					Composition map[string]json.RawMessage
				}
			}
			if err := json.Unmarshal([]byte(followed), &got); err != nil {
				t.Fatal(err)
			}
			left, there := got.Targets["dev"].Composition["it"]
			if !there {
				left = json.RawMessage("null")
			}
			if string(left) != c.left {
				t.Errorf("%s, %s: the target states %s, want %s", resource, c.name, left, c.left)
			}
			// The control: a managed one that keeps its engine under the new name is refused.
			if c.hint == "remove" {
				if ds := rules(follow(t, text, "it", `rename "kind" to "variant"`)); len(ds) != 1 || ds[0].Code != "definition.variant-not-legal" {
					t.Errorf("%s, %s: with the kind renamed, %+v", resource, c.name, ds)
				}
			}
		}
	}
}

// bare is a text in lowercase letters and digits alone, so that a word is found in it
// however it is written.
func bare(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, strings.ToLower(s))
}

// TestLoadShowsNothing holds what no diagnostic says, of a file that states its version
// and of one that does not: a text below a secret, a value of a key that the format does
// not have, a value of the older format, a text that is written elsewhere, and a scalar
// that cannot be read.
func TestLoadShowsNothing(t *testing.T) {
	type found struct{ code, pointer string }
	type answer map[bool][]found // by whether the version is stated
	cases := map[string]answer{
		"secrets: { stripe: { from: env, path: Hunter-Two } }":                   {true: {{"definition.unknown-key", "/secrets/stripe"}}, false: {{"fate.renamed", "/secrets/stripe/path"}}},
		"secrets: { stripe: { from: store, path: Hunter-Two } }":                 {true: {{"definition.unknown-key", "/secrets/stripe"}}, false: {{"fate.renamed", "/secrets/stripe/path"}}},
		"secrets: { stripe: { from: Hunter-Two } }":                              {true: {{"definition.invalid-value", "/secrets/stripe/from"}}, false: {{"fate.not-carried", "/secrets/stripe/from"}}},
		"resources: { jobs: { type: queue, kind: Hunter-Two } }":                 {true: {{"definition.unknown-key", "/resources/jobs/kind"}}, false: {{"fate.renamed", "/resources/jobs/kind"}}},
		"resources: { db: { type: db.sql, dbname: Hunter-Two } }":                {true: {{"definition.unknown-key", "/resources/db/dbname"}}, false: {{"fate.renamed", "/resources/db/dbname"}}},
		"resources: { db: { type: db.sql, database: x, password: Hunter-Two } }": {true: {{"definition.unknown-key", "/resources/db/password"}}, false: {{"fate.dropped", "/resources/db/password"}}},
		"entries: { api: { extra: Hunter-Two } }":                                {true: {{"definition.unknown-key", "/entries/api/extra"}}, false: {{"fate.unknown-key", "/entries/api/extra"}}},
		"password: Hunter-Two":                                                   {true: {{"definition.unknown-key", "/password"}}, false: {{"fate.unknown-key", "/password"}}},
		"seams: { Render: { path: Hunter-Two } }":                                {true: {{"definition.unknown-key", "/seams/Render/path"}}, false: {{"fate.dropped", "/seams/Render/path"}}},
		"secrets: { stripe: { from: env, hunter-two: 1 } }":                      {true: {{"definition.unknown-key", "/secrets/stripe"}}, false: {{"fate.unknown-key", "/secrets/stripe"}}},
		"secrets: { stripe: { hunter-two: 1, hunter-two-b: 1 } }": {
			true:  {{"definition.unknown-key", "/secrets/stripe"}, {"definition.unknown-key", "/secrets/stripe"}},
			false: {{"fate.unknown-key", "/secrets/stripe"}, {"fate.unknown-key", "/secrets/stripe"}}},
		"password: &p Hunter-Two\ndefault_target: *p": {
			true:  {{"definition.unknown-key", "/password"}, {"definition.invalid-name", "/default_target"}},
			false: {{"fate.unknown-key", "/password"}}},
		"entries: { api: { path: &k hunter-two, *k : 1 } }": {true: {{"definition.unknown-key", "/entries/api"}}, false: {{"fate.unknown-key", "/entries/api"}}},

		// The rows of the older format do not judge a key that the format still has.
		"secrets: { stripe: Hunter-Two }":                {true: {{"definition.wrong-type", "/secrets/stripe"}}, false: nil},
		"secrets: { stripe: { name: Hunter-Two } }":      {true: {{"definition.invalid-name", "/secrets/stripe/name"}}, false: nil},
		"secrets: { stripe: { id: 9071 } }":              {true: {{"definition.wrong-type", "/secrets/stripe/id"}}, false: nil},
		"secrets: { stripe: { id: { hunter-two: 1 } } }": {true: {{"definition.wrong-type", "/secrets/stripe/id"}}, false: nil},
	}
	// Six ways to write a number, or a date, that the reader refuses.
	for _, scalar := range []string{"-.inf", "09071", "9071e9071", "9071e-9071", "9071" + strings.Repeat("1", 1000), "9071-01-02"} {
		for place, pointer := range map[string]string{"password: VALUE": "/password", "secrets: { stripe: { path: VALUE } }": "/secrets/stripe"} {
			refused := []found{{"definition.unsupported-value", pointer}}
			cases[strings.Replace(place, "VALUE", scalar, 1)] = answer{true: refused, false: refused}
		}
	}
	for text, want := range cases {
		for _, version := range []bool{true, false} {
			whole := complete(text)
			if version {
				whole = stated + whole
			}
			d, ds := loadText(whole)
			var got []found
			for _, f := range formerFindings(ds) {
				got = append(got, found{f.Code, f.Pointer})
			}
			for _, f := range ds {
				said := bare(f.Message + " " + f.Hint + " " + f.Pointer)
				if strings.Contains(said, "huntertwo") || strings.Contains(said, "9071") || strings.Contains(f.Message+f.Hint, ".inf") {
					t.Errorf("%.80s, a version: %t: a written text is shown in %+v", text, version, f)
				}
				if f.Hint == "" || f.Line == 0 || f.Column == 0 {
					t.Errorf("%.80s, a version: %t: no hint or no position in %+v", text, version, f)
				}
			}
			if d != nil || !slices.Equal(got, want[version]) {
				t.Errorf("%.80s, a version: %t: got %+v, want %+v", text, version, got, want[version])
			}
		}
	}

	// The controls: what is written at an ordinary place is shown, and so is the id of a
	// secret, by which the rest of the definition names it.
	for text, shown := range map[string]string{
		"resources: { jobs: { type: queue, retention: 4 days } }": `"4 days"`,
		"secrets: { Hunter: { from: env } }":                      `"Hunter"`,
	} {
		if _, ds := loadText(stated + complete(text)); len(ds) != 1 || !strings.Contains(ds[0].Message, shown) {
			t.Errorf("%s: %+v", text, ds)
		}
	}
	if len(slices.Collect(maps.Keys(cases))) != 29 {
		t.Errorf("%d cases", len(cases))
	}
}

// TestLoadPathOfAnotherSource: what the old "path" of a secret is now rests on where the
// secret comes from. Where "from" says neither, no file is told to rename it.
func TestLoadPathOfAnotherSource(t *testing.T) {
	for _, path := range []string{"API_KEY", "''"} {
		text := complete("secrets: { key: { from: vault, path: " + path + " } }")
		_, without := loadText(text)
		_, with := loadText(stated + text)
		without = formerFindings(without)
		if len(without) != 2 || len(with) != 2 || without[1].Hint != with[1].Hint || !strings.HasPrefix(with[1].Hint, `settle "from" of the secret first`) {
			t.Errorf("%s: without the version\n%+v\nand with it\n%+v", path, without, with)
		}
	}
}

// TestLoadHintsHoldTogether: a hint that would not hold beside another one of the file is
// not given, whether or not the file states its version.
func TestLoadHintsHoldTogether(t *testing.T) {
	names := strings.NewReplacer(`the entry "api"`, "an entry", `the secret "one"`, "a secret", `the secret "two"`, "a secret")
	text := complete("entries: { api: { uses: [ one, two ] } }\nsecrets: { one: { from: env, path: API_KEY }, two: { from: env, path: API_KEY } }")
	_, without := loadText(text)
	_, with := loadText(stated + text)
	without = formerFindings(without)
	if len(without) != 2 || len(with) != 2 {
		t.Fatalf("without the version\n%+v\nand with it\n%+v", without, with)
	}
	for i, d := range with {
		if strings.Contains(d.Hint, `rename "path" to "name"`) || !strings.Contains(d.Hint, "one setting name") {
			t.Errorf("%s: %q", d.Pointer, d.Hint)
		}
		if got := names.Replace(without[i].Hint); d.Hint != got {
			t.Errorf("%s: without the version\n%s\nand with it\n%s", d.Pointer, got, d.Hint)
		}
	}
}
