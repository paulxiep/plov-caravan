package main

import (
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// What the compiler wrote, for a definition without a version, where two resources of
// one type meet one setting name. Each row holds the exact text that came out and,
// beside it, the name of the resource that text addresses, so that another account of
// the same definition can be set against the row.
//
// These tests read what `compile` wrote. Nothing is deployed and no program is run, so
// an address that is the same as before does not show that the value behind it is.

// pairSide is a definition of its own in the place of the shared one.
func pairSide(definition string, wants ...string) side {
	return side{definition: []edit{{earlierDefinition, definition}}, wants: wants}
}

func pairCompile(t *testing.T, target, definition string) map[string]string {
	t.Helper()
	files, err := pairSide(definition).files()
	if err != nil {
		t.Fatal(err)
	}
	wrote, err := compileIn(filepath.Join(t.TempDir(), "shop"), t.TempDir(), files, target)
	if err != nil {
		t.Fatal(err)
	}
	return wrote
}

// pairFile is a file that must have been written for a target.
func pairFile(t *testing.T, wrote map[string]string, target, name string) string {
	t.Helper()
	text := wrote[generated(target)+name]
	if text == "" {
		t.Fatalf("%s was not written", name)
	}
	return text
}

// pairEntry is an entry of the definitions below, with what it uses.
func pairEntry(name string, uses ...string) string {
	return "  " + name + ": {path: services/worker, dockerfile: services/worker/Dockerfile, uses: [" +
		strings.Join(uses, ", ") + "]}\n"
}

// pairEntries names the four entries of a pair. They differ in what they use alone.
var pairEntries = [4]string{"onlyfirst", "onlylast", "both", "bothreversed"}

// pairDefinition has the two resources declared in the order given. first and second
// are the names of the resources that the entries use, whatever that order.
func pairDefinition(declared [2]string, first, second, targets string) string {
	return "name: shop\nentries:\n" +
		pairEntry(pairEntries[0], first) +
		pairEntry(pairEntries[1], second) +
		pairEntry(pairEntries[2], first, second) +
		pairEntry(pairEntries[3], second, first) +
		"resources:\n" + declared[0] + declared[1] +
		"targets:\n" + targets +
		"    entries: {onlyfirst: container, onlylast: container, both: container, bothreversed: container}\n"
}

const (
	pairLocalTarget = `  dev:
    runtime: docker-compose
    default_composition: oss-local
`
	pairFargateTarget = `  cloud:
    runtime: fargate
    default_composition: cloud-managed
    region: eu-west-1
    backend: {bucket: state, lock_table: locks}
`
	databaseOne = "  alpha: {type: db.sql, dbname: one}\n"
	databaseTwo = "  zulu: {type: db.sql, dbname: two}\n"
)

// gets is what an entry is given under one setting name, and the resource it addresses.
type gets struct{ value, resource string }

var (
	urlOne = gets{"postgresql://caravan:caravan@postgres:5432/one", "alpha"}
	urlTwo = gets{"postgresql://caravan:caravan@postgres:5432/two", "zulu"}
)

// localPair is a pair of local databases. given is, for each of pairEntries, the URL in
// the override and the database it names. creates is the dbname of the one container.
type localPair struct {
	name          string
	declared      [2]string
	first, second string
	given         [4]gets
	creates       string
}

// renamed calls the first resource zz, which sorts after zulu. Its dbname goes with it.
var earlierLocalPairs = []localPair{
	{"as declared", [2]string{databaseOne, databaseTwo}, "alpha", "zulu",
		[4]gets{urlOne, urlTwo, urlTwo, urlOne}, "two"},
	{"declaration reversed", [2]string{databaseTwo, databaseOne}, "alpha", "zulu",
		[4]gets{urlOne, urlTwo, urlTwo, urlOne}, "two"},
	{"the first name sorts last", [2]string{"  zz: {type: db.sql, dbname: one}\n", databaseTwo}, "zz", "zulu",
		[4]gets{{urlOne.value, "zz"}, urlTwo, urlTwo, {urlOne.value, "zz"}}, "one"},
}

// Two local databases in one entry give distinct values, and the one that `uses` names
// last is written. Neither the order of declaration nor the sort order of the names has
// a part in it. The one database container creates one database, the one of the name
// that sorts last, whichever an entry is given.
func TestEarlierLocalPair(t *testing.T) {
	for _, c := range earlierLocalPairs {
		t.Run(c.name, func(t *testing.T) {
			wrote := pairCompile(t, "dev", pairDefinition(c.declared, c.first, c.second, pairLocalTarget))
			override := pairFile(t, wrote, "dev", composeOverride)
			for i, entry := range pairEntries {
				want := "\n  " + entry + ":\n    environment:\n      DATABASE_URL: " + c.given[i].value + "\n"
				if !strings.Contains(override, want) {
					t.Errorf("%s, given %s: the override does not hold %q:\n%s", entry, c.given[i].resource, want, override)
				}
			}
			if n := strings.Count(override, "POSTGRES_DB: "); n != 1 || !strings.Contains(override, "POSTGRES_DB: "+c.creates+"\n") {
				t.Errorf("want one database container that creates %s:\n%s", c.creates, override)
			}
		})
	}
}

// queueEngines is one entry that uses two local queues of different engines.
type queueEngines struct {
	name     string
	declared [2]string
	uses     []string
	want     gets
}

func (c queueEngines) definition() string {
	return "name: shop\nentries:\n" + pairEntry("worker", c.uses...) +
		"resources:\n" + c.declared[0] + c.declared[1] +
		"targets:\n" + pairLocalTarget + "    entries: {worker: container}\n"
}

const (
	streamsQueue = "  jobs: {type: queue, kind: redis-streams}\n"
	rabbitQueue  = "  events: {type: queue, kind: rabbitmq}\n"
)

var (
	fromStreams = gets{"redis://redis:6379", "jobs"}
	fromRabbit  = gets{"amqp://guest:guest@rabbitmq:5672", "events"}

	earlierQueueEngines = []queueEngines{
		{"rabbitmq last", [2]string{streamsQueue, rabbitQueue}, []string{"jobs", "events"}, fromRabbit},
		{"redis-streams last", [2]string{streamsQueue, rabbitQueue}, []string{"events", "jobs"}, fromStreams},
		{"rabbitmq last, declaration reversed", [2]string{rabbitQueue, streamsQueue}, []string{"jobs", "events"}, fromRabbit},
		{"redis-streams last, declaration reversed", [2]string{rabbitQueue, streamsQueue}, []string{"events", "jobs"}, fromStreams},
	}
)

// Two local queues of different engines in one entry give one QUEUE_URL, that of the
// queue `uses` names last.
func TestEarlierLocalQueueEngines(t *testing.T) {
	for _, c := range earlierQueueEngines {
		t.Run(c.name, func(t *testing.T) {
			override := pairFile(t, pairCompile(t, "dev", c.definition()), "dev", composeOverride)
			want := "\n  worker:\n    environment:\n      QUEUE_URL: " + c.want.value + "\n"
			if !strings.Contains(override, want) {
				t.Errorf("given %s: the override does not hold %q:\n%s", c.want.resource, want, override)
			}
		})
	}
}

// hclBlock is the block that begins with a header, up to the brace that closes it.
func hclBlock(t *testing.T, text, header string) string {
	t.Helper()
	start := strings.Index(text, "\n"+header+" {\n")
	if start < 0 || strings.Count(text, "\n"+header+" {\n") != 1 {
		t.Fatalf("not one %s", header)
	}
	rest := text[start+1:]
	end := strings.Index(rest, "\n}\n")
	if end < 0 {
		t.Fatalf("%s is not closed", header)
	}
	return rest[:end+3]
}

var taskEnvironment = regexp.MustCompile(`(?s)\n    environment = \[\n(.*?)\n    \]\n`)

func queueBlock(local string) string {
	return `resource "aws_sqs_queue" "` + local + `" {
  name                       = "shop-` + local + `-cloud"
  visibility_timeout_seconds = 60
  message_retention_seconds  = 345600
}
`
}

func databaseBlock(local, dbname string) string {
	return `resource "aws_db_instance" "` + local + `" {
  identifier             = "shop-` + local + `-cloud"
  engine                 = "postgres"
  engine_version         = "16"
  instance_class         = "db.t3.micro"
  allocated_storage      = 20
  storage_type           = "gp2"
  db_name                = "` + dbname + `"
  username               = "caravan"
  password               = "caravan"
  publicly_accessible    = false
  skip_final_snapshot    = true
  apply_immediately      = true
  vpc_security_group_ids = [aws_security_group.caravan_resources.id]
  db_subnet_group_name   = aws_db_subnet_group.caravan_resources.name
}
`
}

// managedPair is a pair of one type on Fargate. Every task definition and the output
// block hold one expression, so one resource is addressed by all four entries.
type managedPair struct {
	name          string
	declared      [2]string
	first, second string
	setting       string
	// blocks are the HCL of the two resources, by the header of each.
	blocks map[string]string
	// given is, for each of pairEntries, the expression its task definition consumes
	// and the resource it addresses.
	given [4]gets
}

func all(g gets) [4]gets { return [4]gets{g, g, g, g} }

// The expression follows the name that sorts last: not the order of declaration, and
// not what the entry uses. An entry that uses only the other resource is given the
// address of one it does not use.
var earlierManagedPairs = func() []managedPair {
	queues := map[string]string{
		`resource "aws_sqs_queue" "alpha"`: queueBlock("alpha"),
		`resource "aws_sqs_queue" "zulu"`:  queueBlock("zulu"),
	}
	renamedQueues := map[string]string{
		`resource "aws_sqs_queue" "zz"`:   queueBlock("zz"),
		`resource "aws_sqs_queue" "zulu"`: queueBlock("zulu"),
	}
	databases := map[string]string{
		`resource "aws_db_instance" "alpha"`: databaseBlock("alpha", "one"),
		`resource "aws_db_instance" "zulu"`:  databaseBlock("zulu", "two"),
	}
	renamedDatabases := map[string]string{
		`resource "aws_db_instance" "zz"`:   databaseBlock("zz", "one"),
		`resource "aws_db_instance" "zulu"`: databaseBlock("zulu", "two"),
	}
	const (
		queueA = "  alpha: {type: queue}\n"
		queueZ = "  zulu: {type: queue}\n"
	)
	zuluQueue := all(gets{"aws_sqs_queue.zulu.url", "zulu"})
	zzQueue := all(gets{"aws_sqs_queue.zz.url", "zz"})
	zuluDatabase := all(gets{`"postgresql://caravan:caravan@${aws_db_instance.zulu.endpoint}/two"`, "zulu"})
	zzDatabase := all(gets{`"postgresql://caravan:caravan@${aws_db_instance.zz.endpoint}/one"`, "zz"})
	return []managedPair{
		{"queues", [2]string{queueA, queueZ}, "alpha", "zulu", "QUEUE_URL", queues, zuluQueue},
		{"queues, declaration reversed", [2]string{queueZ, queueA}, "alpha", "zulu", "QUEUE_URL", queues, zuluQueue},
		{"queues, the first name sorts last", [2]string{"  zz: {type: queue}\n", queueZ}, "zz", "zulu", "QUEUE_URL", renamedQueues, zzQueue},
		{"databases", [2]string{databaseOne, databaseTwo}, "alpha", "zulu", "DATABASE_URL", databases, zuluDatabase},
		{"databases, declaration reversed", [2]string{databaseTwo, databaseOne}, "alpha", "zulu", "DATABASE_URL", databases, zuluDatabase},
		{"databases, the first name sorts last", [2]string{"  zz: {type: db.sql, dbname: one}\n", databaseTwo}, "zz", "zulu", "DATABASE_URL", renamedDatabases, zzDatabase},
	}
}()

func TestEarlierManagedPair(t *testing.T) {
	for _, c := range earlierManagedPairs {
		t.Run(c.name, func(t *testing.T) {
			wrote := pairCompile(t, "cloud", pairDefinition(c.declared, c.first, c.second, pairFargateTarget))
			main := pairFile(t, wrote, "cloud", "main.tf")
			for header, want := range c.blocks {
				if got := hclBlock(t, main, header); got != want {
					t.Errorf("got\n%s\nwant\n%s", got, want)
				}
			}
			for i, entry := range pairEntries {
				task := hclBlock(t, main, `resource "aws_ecs_task_definition" "`+entry+`"`)
				found := taskEnvironment.FindStringSubmatch(task)
				want := "      { name = \"CARAVAN_RPC_PEERS\", value = \"{}\" },\n" +
					"      { name = \"" + c.setting + "\", value = " + c.given[i].value + " }"
				if found == nil || found[1] != want {
					t.Errorf("%s, given %s: want the environment\n%s\nin\n%s", entry, c.given[i].resource, want, task)
				}
			}
			output := "output \"" + c.setting + "\" {\n  value = " + c.given[0].value + "\n}\n"
			if got := hclBlock(t, main, `output "`+c.setting+`"`); got != output {
				t.Errorf("got\n%s\nwant\n%s", got, output)
			}
		})
	}
}

// The order of declaration changes no byte of anything written.
func TestEarlierPairDeclarationOrder(t *testing.T) {
	for _, c := range []struct{ target, wants, targets, one, two string }{
		{"dev", composeOverride, pairLocalTarget, databaseOne, databaseTwo},
		{"cloud", "main.tf", pairFargateTarget, databaseOne, databaseTwo},
		{"cloud", "main.tf", pairFargateTarget, "  alpha: {type: queue}\n", "  zulu: {type: queue}\n"},
	} {
		got, err := comparePair(t.TempDir(), c.target,
			pairSide(pairDefinition([2]string{c.one, c.two}, "alpha", "zulu", c.targets), c.wants),
			pairSide(pairDefinition([2]string{c.two, c.one}, "alpha", "zulu", c.targets), c.wants))
		if err != nil || got.verdict != equal {
			t.Errorf("%s, %s: %s, error %v", c.target, c.one, got, err)
		}
	}
}

// composeDefinition is managed resources under Compose, without `creds_passthrough` and
// without a backend. composeBackend put after it states one.
const (
	composeDefinition = `name: shop
entries:
  worker: {path: services/worker, dockerfile: services/worker/Dockerfile, uses: [alpha, store, files]}
resources:
  alpha: {type: queue}
  zulu: {type: queue}
  store: {type: db.sql, dbname: one}
  files: {type: bucket}
targets:
  dev:
    runtime: docker-compose
    default_composition: cloud-managed
    region: eu-west-1
    entries: {worker: container}
`
	composeBackend = "    backend: {bucket: state, lock_table: locks}\n"
)

// earlierPlaceholders are the settings of the entry in the override, in the order they
// are written, with and without a backend. resource is the one in the definition that
// the setting is written for; the text itself names none.
var earlierPlaceholders = []struct {
	setting string
	gets
}{
	{"CARAVAN_BLOB_BACKEND", gets{"s3", "files"}},
	{"DATABASE_URL", gets{"${DATABASE_URL}", "store"}},
	{"QUEUE_URL", gets{"${QUEUE_URL}", "alpha"}},
	{"S3_BUCKET", gets{"${S3_BUCKET}", "files"}},
}

// earlierBackendOutputs are the HCL outputs where the backend is stated, by setting,
// each with the resource whose address it holds.
var earlierBackendOutputs = map[string]gets{
	"DATABASE_URL": {`"postgresql://caravan:caravan@${aws_db_instance.store.endpoint}/one"`, "store"},
	"QUEUE_URL":    {"aws_sqs_queue.zulu.url", "zulu"},
	"S3_BUCKET":    {"aws_s3_bucket.files.bucket", "files"},
}

// On Compose without `creds_passthrough`, a managed resource gives the program a
// placeholder, which names no resource: whoever runs Compose supplies the value, and
// what was supplied is not known from anything written here. Where a `backend` is
// stated, HCL is written as well. Its output is a second thing, read apart: it has the
// address of the queue that sorts last, which here the entry does not use, and nothing
// written joins it to the placeholder.
func TestEarlierComposeWithoutPassthrough(t *testing.T) {
	services := "services:\n  worker:\n    environment:\n"
	for _, p := range earlierPlaceholders {
		services += "      " + p.setting + ": " + p.value + "\n"
	}
	for _, c := range []struct {
		name, definition string
		// outputs is nil where no HCL is written at all.
		outputs map[string]gets
	}{
		{"without a backend", composeDefinition, nil},
		{"with a backend", composeDefinition + composeBackend, earlierBackendOutputs},
	} {
		t.Run(c.name, func(t *testing.T) {
			wrote := pairCompile(t, "dev", c.definition)
			override := pairFile(t, wrote, "dev", composeOverride)
			if at := strings.Index(override, "services:\n"); at < 0 || override[at:] != services {
				t.Errorf("got\n%s\nwant it to end in\n%s", override, services)
			}
			for name := range wrote {
				if base := path.Base(name); base == ".env.template" || base == "README.md" || c.outputs == nil && path.Ext(name) == ".tf" {
					t.Errorf("%s was written", name)
				}
			}
			if c.outputs == nil {
				return
			}
			main := pairFile(t, wrote, "dev", "main.tf")
			if n := strings.Count(main, "\noutput \""); n != len(c.outputs) {
				t.Errorf("%d outputs, want %d:\n%s", n, len(c.outputs), main)
			}
			for setting, out := range c.outputs {
				want := "output \"" + setting + "\" {\n  value = " + out.value + "\n}\n"
				if got := hclBlock(t, main, `output "`+setting+`"`); got != want {
					t.Errorf("%s, of %s: got\n%s\nwant\n%s", setting, out.resource, got, want)
				}
			}
		})
	}
}
