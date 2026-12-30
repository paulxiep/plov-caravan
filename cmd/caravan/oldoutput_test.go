package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/compiler"
)

// These tests are a witness of what the compiler wrote for a definition without a
// version. Each case is a definition and the same definition with one edit made. Both
// are compiled in fresh trees, and all that was written is compared. Equal bytes say
// that the edit changed nothing `compile` wrote for that target, and no more: `up` is
// not run, and nothing here says what a deployment did.

// earlierTarget holds the target the child process compiles.
const earlierTarget = "CARAVAN_TEST_EARLIER_TARGET"

// TestEarlierCompile is the child process of the tests below. compileAndEmit reads the
// working directory and the home directory and writes under the first, so it runs in a
// process that has its own. In an ordinary run of the tests it does nothing.
func TestEarlierCompile(t *testing.T) {
	target := os.Getenv(earlierTarget)
	if target == "" {
		return
	}
	if _, _, _, code := compileAndEmit("caravan.yaml", target); code != 0 {
		os.Exit(code)
	}
}

// earlierDefinition is what every case edits. dev is local, hybrid is local containers
// over managed resources, cloud is Fargate, and plain is local with a backend.
const earlierDefinition = `name: shop
entries:
  worker:
    path: services/worker
    dockerfile: services/worker/Dockerfile
    triggers:
      - queue: {from: jobs}
    uses: [jobs, files, api_key]
seams:
  Ocr:
    path: services/worker
    dockerfile: services/worker/Dockerfile
    uses: [api_key]
    impl: worker.ocr:Engine
resources:
  jobs: {type: queue}
  files: {type: bucket}
secrets:
  api_key: {from: env, path: API_KEY}
targets:
  dev:
    runtime: docker-compose
    default_composition: oss-local
    entries: {worker: container}
    seams: {Ocr: container}
  hybrid:
    runtime: docker-compose
    default_composition: cloud-managed
    creds_passthrough: true
    region: eu-west-1
    backend: {bucket: state, lock_table: locks}
    entries: {worker: container}
    seams: {Ocr: container}
  cloud:
    runtime: fargate
    default_composition: cloud-managed
    region: eu-west-1
    backend: {bucket: state, lock_table: locks}
    entries: {worker: container}
    seams: {Ocr: container}
  plain:
    runtime: docker-compose
    default_composition: oss-local
    region: eu-central-1
    backend: {bucket: plain-state, lock_table: plain-locks}
    entries: {worker: container}
    seams: {Ocr: container}
`

const earlierCompose = `services:
  worker:
    build: {context: ., dockerfile: services/worker/Dockerfile}
    environment:
      LOG_LEVEL: info
      MODEL: ${MODEL}
`

// earlierFiles are the files that must be there after a compilation of a target, under
// its generated directory.
var earlierFiles = map[string][]string{
	"dev":    {composeOverride, workerManifest},
	"hybrid": {".env.template", "README.md", "backend.tf", workerManifest, composeOverride, "iam.tf", "main.tf", "versions.tf"},
	"cloud":  {"README.md", "backend.tf", workerManifest, "caravan.tfwiring.json", "iam.tf", "main.tf", "versions.tf"},
	"plain":  {"backend.tf", workerManifest, composeOverride, "main.tf", "versions.tf"},
}

const (
	composeOverride = "docker-compose.override.generated.yaml"
	workerManifest  = "build-context/services/worker/requirements.txt"
)

// edit replaces every occurrence of a text, of which there must be one.
type edit struct{ from, to string }

func edited(text string, edits []edit) (string, error) {
	for _, e := range edits {
		if !strings.Contains(text, e.from) {
			return "", fmt.Errorf("nothing to edit: %q is not in the text", e.from)
		}
		text = strings.ReplaceAll(text, e.from, e.to)
	}
	return text, nil
}

// side is one of the two inputs: the edits that make it from the texts above.
type side struct {
	definition, compose []edit
	// wants is what must be written where it is not the target's earlierFiles.
	wants []string
}

func (s side) files() (map[string]string, error) {
	definition, err := edited(earlierDefinition, s.definition)
	if err != nil {
		return nil, err
	}
	compose, err := edited(earlierCompose, s.compose)
	if err != nil {
		return nil, err
	}
	return map[string]string{
		"caravan.yaml":                     definition,
		"docker-compose.yaml":              compose,
		"services/worker/Dockerfile":       "FROM scratch\n",
		"services/worker/requirements.txt": "requests==2.32.3\n",
	}, nil
}

type verdict string

const (
	equal   verdict = "equal"
	layout  verdict = "differs in layout only" // equal once empty lines are removed
	differs verdict = "differs"
)

// outcome is what a comparison gave. files names every path that is not the same,
// first the first difference: its path, its line, and the line on either side.
type outcome struct {
	verdict verdict
	files   string
	first   string
}

func (o outcome) String() string {
	if o.verdict == equal {
		return string(o.verdict)
	}
	return fmt.Sprintf("%s; in %s; first %s", o.verdict, o.files, o.first)
}

// compileIn runs the compiler over a definition's files in a new directory, and
// returns what it wrote, by path. The directory must not exist.
func compileIn(dir, home string, files map[string]string, target string) (map[string]string, error) {
	for name, text := range files {
		file := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			return nil, err
		}
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestEarlierCompile$", "-test.count=1")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), earlierTarget+"="+target, "HOME="+home, "USERPROFILE="+home, "GORACE=atexit_sleep_ms=0")
	var out, errs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errs
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("the definition does not compile: %w: %s%s", err, errs.String(), out.String())
	}
	// A warning would mean that a key of the fixture was not read.
	if errs.Len() > 0 {
		return nil, fmt.Errorf("the compiler says: %s", errs.String())
	}
	wrote := map[string]string{}
	err := filepath.WalkDir(dir, func(file string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		body, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, file)
		if err != nil {
			return err
		}
		wrote[filepath.ToSlash(rel)] = string(body)
		return nil
	})
	if err != nil {
		return nil, err
	}
	for name, text := range files {
		if got, ok := wrote[name]; !ok || got != text {
			return nil, fmt.Errorf("the compiler changed its input %s", name)
		}
		delete(wrote, name)
	}
	left, err := os.ReadDir(home)
	if err != nil {
		return nil, err
	}
	if len(left) > 0 {
		return nil, fmt.Errorf("the compiler wrote %s in the home directory", left[0].Name())
	}
	return wrote, nil
}

// written fails unless every file a target must have is there and holds something.
func written(wrote map[string]string, target string, wants []string) error {
	if len(wants) == 0 {
		wants = earlierFiles[target]
	}
	if len(wants) == 0 {
		return errors.New("no file is expected, so nothing would be compared")
	}
	for _, name := range wants {
		if wrote[path.Join("caravan-out", target, "generated", name)] == "" {
			return fmt.Errorf("%s was not written", name)
		}
	}
	return nil
}

// comparePair compiles two inputs in fresh trees and compares all that was written. It
// gives an error, and never an outcome, where there is nothing to compare.
func comparePair(root, target string, first, second side) (outcome, error) {
	sides, err := compilePair(root, target, first, second)
	if err != nil {
		return outcome{}, err
	}
	return compare(sides[0], sides[1], generated(target)), nil
}

// generated is what the path of every file written for a target begins with.
func generated(target string) string { return path.Join("caravan-out", target, "generated") + "/" }

// compilePair returns what was written for each of two inputs, by path. Every file that
// the target must have is in both.
func compilePair(root, target string, first, second side) (sides [2]map[string]string, err error) {
	home := filepath.Join(root, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		return sides, err
	}
	for i, s := range []side{first, second} {
		files, err := s.files()
		if err != nil {
			return sides, err
		}
		// The two trees share the name of their last directory, which the compiler reads.
		wrote, err := compileIn(filepath.Join(root, fmt.Sprint(i+1), "shop"), home, files, target)
		if err != nil {
			return sides, fmt.Errorf("side %d: %w", i+1, err)
		}
		if err := written(wrote, target, s.wants); err != nil {
			return sides, fmt.Errorf("side %d: %w", i+1, err)
		}
		sides[i] = wrote
	}
	return sides, nil
}

// compare names paths without the prefix they share.
func compare(first, second map[string]string, prefix string) outcome {
	names := map[string]bool{}
	for name := range first {
		names[name] = true
	}
	for name := range second {
		names[name] = true
	}
	var sorted, unlike []string
	for name := range names {
		sorted = append(sorted, name)
	}
	slices.Sort(sorted)
	o := outcome{verdict: equal}
	for _, name := range sorted {
		a, inFirst := first[name]
		b, inSecond := second[name]
		if inFirst && inSecond && a == b {
			continue
		}
		short := strings.TrimPrefix(name, prefix)
		unlike = append(unlike, short)
		if o.first == "" {
			switch {
			case !inSecond:
				o.first = short + ": only in the first"
			case !inFirst:
				o.first = short + ": only in the second"
			default:
				o.first = short + firstLine(a, b)
			}
		}
		if inFirst && inSecond && withoutEmptyLines(a) == withoutEmptyLines(b) {
			if o.verdict == equal {
				o.verdict = layout
			}
			continue
		}
		o.verdict = differs
	}
	o.files = strings.Join(unlike, ", ")
	return o
}

func withoutEmptyLines(text string) string {
	return strings.Join(slices.DeleteFunc(strings.Split(text, "\n"), func(line string) bool { return line == "" }), "\n")
}

// oneEmptyLineMore says whether a text is another one with one empty line put into it, and
// is the same otherwise.
func oneEmptyLineMore(more, text string) bool {
	lines := strings.Split(more, "\n")
	for i, line := range lines {
		if line == "" && strings.Join(slices.Delete(slices.Clone(lines), i, i+1), "\n") == text {
			return true
		}
	}
	return false
}

func firstLine(a, b string) string {
	x, y := strings.Split(a, "\n"), strings.Split(b, "\n")
	for i := 0; ; i++ {
		if i >= len(x) || i >= len(y) || x[i] != y[i] {
			at := func(lines []string) string {
				if i >= len(lines) {
					return "(end)"
				}
				return strings.TrimSpace(lines[i])
			}
			return fmt.Sprintf(":%d: [%s] [%s]", i+1, at(x), at(y))
		}
	}
}

// resolvedPlan is what the compiler makes of an input before it writes, as `spec`
// prints it.
func resolvedPlan(t *testing.T, target string, s side) (*compiler.ResolvedPlan, string) {
	t.Helper()
	files, err := s.files()
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "caravan.yaml")
	if err := os.WriteFile(file, []byte(files["caravan.yaml"]), 0o644); err != nil {
		t.Fatal(err)
	}
	plan, found, err := compiler.CompileFileForTarget(file, target)
	if err != nil || found.HasErrors() || plan == nil {
		t.Fatalf("the definition does not compile: %v", err)
	}
	text, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	return plan, string(text)
}

// The edits the cases are made of.

const (
	workerUses     = "    uses: [jobs, files, api_key]\n"
	workerTriggers = "      - queue: {from: jobs}\n"
	lastResource   = "  files: {type: bucket}\n"
	lastSecret     = "  api_key: {from: env, path: API_KEY}\n"
	placements     = "    seams: {Ocr: container}\n"
	defaultBackend = "    backend: {bucket: plain-state, lock_table: plain-locks}\n"
)

func after(text, more string) edit { return edit{text, text + more} }

// used and unused declare a resource named extra, which the worker uses or not.
func used(body string) side {
	return side{definition: []edit{after(lastResource, "  extra: "+body+"\n"), {workerUses, "    uses: [jobs, files, api_key, extra]\n"}}}
}

func unused(body string) side {
	return side{definition: []edit{after(lastResource, "  extra: "+body+"\n")}}
}

// with declares what is given on the definition as it is.
func with(edits ...edit) side { return side{definition: edits} }

func triggers(more string) side { return with(after(workerTriggers, more)) }

// override states the composition of a resource on every target.
func override(resource string) side {
	return with(after(placements, "    composition: {"+resource+"}\n"))
}

type earlierCase struct {
	name string
	// edit says in words what makes the second input from the first.
	edit          string
	first, second side
	// want is the outcome on each target the case is run on.
	want map[string]outcome
}

func everywhere(o outcome) map[string]outcome {
	return map[string]outcome{"dev": o, "hybrid": o, "cloud": o}
}

// withPlain is everywhere, and the local target with a backend too.
func withPlain(o outcome) map[string]outcome {
	return map[string]outcome{"dev": o, "hybrid": o, "cloud": o, "plain": o}
}

var same = outcome{verdict: equal}

// inEmptyLines is what is left of a managed resource of a type nothing is created for:
// on every target that writes HCL, main.tf differs in empty lines alone.
var inEmptyLines = map[string]outcome{
	"dev":    same,
	"hybrid": {layout, "main.tf", `main.tf:8: [] [resource "aws_s3_bucket" "files" {]`},
	"cloud":  {layout, "main.tf", `main.tf:160: [] [resource "aws_s3_bucket" "files" {]`},
	"plain":  {layout, "main.tf", `main.tf:9: [] [(end)]`},
}

var filesManaged = edit{lastResource, "  files: {type: bucket, composition: cloud-managed}\n"}

var asWritten = side{}

var earlierCases = []earlierCase{
	// The control: a pair that is known to differ, on every target.
	{"control, another database name", "`dbname` is changed on a database in use",
		used("{type: db.sql, dbname: one}"), used("{type: db.sql, dbname: two}"), map[string]outcome{
			"dev":    {differs, composeOverride, composeOverride + `:15: [DATABASE_URL: postgresql://caravan:caravan@postgres:5432/one] [DATABASE_URL: postgresql://caravan:caravan@postgres:5432/two]`},
			"hybrid": {differs, "main.tf", `main.tf:36: [db_name                = "one"] [db_name                = "two"]`},
			"cloud":  {differs, "main.tf", `main.tf:198: [db_name                = "one"] [db_name                = "two"]`},
			"plain":  {differs, composeOverride, composeOverride + `:15: [DATABASE_URL: postgresql://caravan:caravan@postgres:5432/one] [DATABASE_URL: postgresql://caravan:caravan@postgres:5432/two]`},
		}},

	// Triggers. No emitter reads one but for the grant of a queue or a stream.
	{"cron trigger", "the trigger is removed", triggers("      - cron: {schedule: \"0 3 * * *\", timezone: Europe/Paris}\n"), asWritten, everywhere(same)},
	{"cron trigger, the only one", "the trigger is removed and `triggers` with it",
		with(edit{workerTriggers, "      - cron: {schedule: \"0 3 * * *\"}\n"}), with(edit{"    triggers:\n" + workerTriggers, ""}), everywhere(same)},
	{"http trigger", "the trigger is removed", triggers("      - http: {port: 8000, path: /jobs, public: true}\n"), asWritten, everywhere(same)},
	{"repeated queue trigger", "the repeat is removed", triggers(workerTriggers), asWritten, everywhere(same)},
	{"repeated http trigger", "the repeat is removed",
		triggers("      - http: {port: 8000}\n      - http: {port: 8000}\n"), triggers("      - http: {port: 8000}\n"), everywhere(same)},
	{"repeated cron trigger", "the repeat is removed",
		triggers("      - cron: {schedule: \"0 3 * * *\"}\n      - cron: {schedule: \"0 3 * * *\"}\n"), triggers("      - cron: {schedule: \"0 3 * * *\"}\n"), everywhere(same)},
	{"two http triggers with different ports", "the second is removed",
		triggers("      - http: {port: 8000}\n      - http: {port: 9000}\n"), triggers("      - http: {port: 8000}\n"), everywhere(same)},

	// A secret from a store.
	{"store secret, unused", "the secret is removed", with(after(lastSecret, "  token: {from: store, path: prod/token}\n")), asWritten, everywhere(same)},
	{"store secret, used", "the secret is removed with its reference in the entry and in the wagon",
		with(after(lastSecret, "  token: {from: store, path: prod/token}\n"), edit{workerUses, "    uses: [jobs, files, api_key, token]\n"},
			edit{"    uses: [api_key]\n", "    uses: [api_key, token]\n"}), asWritten, everywhere(same)},

	// Types of resource nothing is created for.
	{"local kv, unused", "the resource is removed", unused("{type: kv, composition: oss-local}"), asWritten, everywhere(same)},
	{"local kv, used", "the resource is removed with its `uses` item", used("{type: kv, composition: oss-local}"), asWritten, everywhere(same)},
	{"managed kv, unused", "the resource is removed", unused("{type: kv, composition: cloud-managed}"), asWritten, inEmptyLines},
	{"managed kv, used", "the resource is removed with its `uses` item", used("{type: kv, composition: cloud-managed}"), asWritten, inEmptyLines},
	{"local llm, unused", "the resource is removed", unused("{type: llm, composition: oss-local}"), asWritten, everywhere(same)},
	{"local llm, used", "the resource is removed with its `uses` item", used("{type: llm, composition: oss-local}"), asWritten, everywhere(same)},
	{"managed llm, unused", "the resource is removed", unused("{type: llm, composition: cloud-managed}"), asWritten, inEmptyLines},
	{"managed llm, used", "the resource is removed with its `uses` item", used("{type: llm, composition: cloud-managed}"), asWritten, inEmptyLines},
	{"local stream, unused", "the resource is removed", unused("{type: stream, composition: oss-local}"), asWritten, everywhere(same)},
	{"local stream, used", "the resource is removed with its `uses` item", used("{type: stream, composition: oss-local}"), asWritten, everywhere(same)},
	{"managed stream, unused", "the resource is removed", unused("{type: stream, composition: cloud-managed}"), asWritten, inEmptyLines},
	{"managed stream, used", "the resource is removed with its `uses` item", used("{type: stream, composition: cloud-managed}"), asWritten, map[string]outcome{
		"dev":    same,
		"hybrid": {differs, "iam.tf, main.tf", `iam.tf:16: [Action = ["kinesis:PutRecord","kinesis:PutRecords"]] [Action = ["s3:DeleteObject","s3:GetObject","s3:ListBucket","s3:PutObject"]]`},
		"cloud":  {differs, "iam.tf, main.tf", `iam.tf:25: [Action = ["kinesis:PutRecord","kinesis:PutRecords"]] [Action = ["s3:DeleteObject","s3:GetObject","s3:ListBucket","s3:PutObject"]]`},
		"plain":  {differs, "iam.tf, main.tf", `iam.tf: only in the first`},
	}},
	{"managed stream, read by a trigger", "the resource is removed with its trigger",
		with(after(lastResource, "  extra: {type: stream, composition: cloud-managed}\n"), after(workerTriggers, "      - stream: {from: extra}\n")), asWritten, map[string]outcome{
			"dev":    same,
			"hybrid": {differs, "iam.tf, main.tf", `iam.tf:16: [Action = ["kinesis:DescribeStream","kinesis:GetRecords","kinesis:GetShardIterator","kinesis:ListShards"]] [Action = ["s3:DeleteObject","s3:GetObject","s3:ListBucket","s3:PutObject"]]`},
			"cloud":  {differs, "iam.tf, main.tf", `iam.tf:25: [Action = ["kinesis:DescribeStream","kinesis:GetRecords","kinesis:GetShardIterator","kinesis:ListShards"]] [Action = ["s3:DeleteObject","s3:GetObject","s3:ListBucket","s3:PutObject"]]`},
			"plain":  {differs, "iam.tf, main.tf", `iam.tf: only in the first`},
		}},

	// `by-id`. Removing the word makes the target's default apply.
	{"by-id, unused, the resource removed", "the resource is removed", unused("{type: db.sql, composition: by-id}"), asWritten, everywhere(same)},
	{"by-id, used, the resource removed", "the resource is removed with its `uses` item", used("{type: db.sql, composition: by-id}"), asWritten, everywhere(same)},
	{"by-id, unused, the word removed", "`composition` is removed", unused("{type: db.sql, composition: by-id}"), unused("{type: db.sql}"), map[string]outcome{
		"dev":    {differs, composeOverride, composeOverride + `:43: [minio:] [postgres:]`},
		"hybrid": {differs, "main.tf", `main.tf:8: [resource "aws_s3_bucket" "files" {] [data "http" "myip" {]`},
		"cloud":  {differs, "main.tf", `main.tf:160: [resource "aws_s3_bucket" "files" {] [resource "aws_security_group" "caravan_resources" {]`},
	}},
	{"by-id, used, the word removed", "`composition` is removed", used("{type: db.sql, composition: by-id}"), used("{type: db.sql}"), map[string]outcome{
		"dev":    {differs, composeOverride, composeOverride + `:15: [QUEUE_URL: redis://redis:6379] [DATABASE_URL: postgresql://caravan:caravan@postgres:5432/caravan]`},
		"hybrid": {differs, ".env.template, " + composeOverride + ", main.tf", `.env.template:9: [QUEUE_URL=] [DATABASE_URL=]`},
		"cloud":  {differs, "main.tf", `main.tf:160: [resource "aws_s3_bucket" "files" {] [resource "aws_security_group" "caravan_resources" {]`},
	}},
	{"by-id in an override", "the override is removed", override("files: by-id"), asWritten, map[string]outcome{
		"dev":    {differs, composeOverride, composeOverride + `:11: [QUEUE_URL: redis://redis:6379] [AWS_ACCESS_KEY_ID: minioadmin]`},
		"hybrid": {differs, ".env.template, " + composeOverride + ", iam.tf, main.tf", `.env.template:10: [] [S3_BUCKET=]`},
		"cloud":  {differs, "iam.tf, main.tf", `iam.tf:25: [Action = ["sqs:ChangeMessageVisibility","sqs:DeleteMessage","sqs:GetQueueAttributes","sqs:GetQueueUrl","sqs:ReceiveMessage","sqs:SendMessage"]] [Action = ["s3:DeleteObject","s3:GetObject","s3:ListBucket","s3:PutObject"]]`},
	}},
	{"by-id as the default", "`default_composition` is removed",
		with(filesManaged, edit{"    default_composition: oss-local\n", "    default_composition: by-id\n"}, edit{"    default_composition: cloud-managed\n", "    default_composition: by-id\n"}),
		with(filesManaged, edit{"    default_composition: oss-local\n", ""}, edit{"    default_composition: cloud-managed\n", ""}), map[string]outcome{
			"dev":    {differs, composeOverride, composeOverride + `:12: [S3_BUCKET: ${S3_BUCKET}] [QUEUE_URL: redis://redis:6379]`},
			"hybrid": {differs, composeOverride, composeOverride + `:12: [S3_BUCKET: ${S3_BUCKET}] [QUEUE_URL: redis://redis:6379]`},
			"cloud":  {differs, "main.tf", `main.tf:224: [{ name = "S3_BUCKET", value = aws_s3_bucket.files.bucket }] [{ name = "QUEUE_URL", value = "redis://redis:6379" },]`},
		}},

	// `kind` in a target's override.
	{"kind of a queue, managed by the override", "`kind` is removed",
		override("jobs: {mode: cloud-managed, kind: rabbitmq}"), override("jobs: {mode: cloud-managed}"), everywhere(same)},
	{"kind of a bucket, managed by the override", "`kind` is removed",
		override("files: {mode: cloud-managed, kind: minio}"), override("files: {mode: cloud-managed}"), everywhere(same)},
	{"kind of a queue, managed by the resource", "the override is removed",
		side{definition: []edit{{"  jobs: {type: queue}\n", "  jobs: {type: queue, composition: cloud-managed}\n"}, after(placements, "    composition: {jobs: {kind: rabbitmq}}\n")}},
		with(edit{"  jobs: {type: queue}\n", "  jobs: {type: queue, composition: cloud-managed}\n"}), everywhere(same)},
	{"kind of a queue, as the target's default has it", "the override is removed", override("jobs: {kind: rabbitmq}"), asWritten, map[string]outcome{
		"dev":    {differs, composeOverride, composeOverride + `:15: [QUEUE_URL: amqp://guest:guest@rabbitmq:5672] [QUEUE_URL: redis://redis:6379]`},
		"hybrid": same,
		"cloud":  same,
	}},
	{"kind of a bucket, as the target's default has it", "the override is removed", override("files: {kind: minio}"), asWritten, everywhere(same)},

	// A backend on a Compose target without `creds_passthrough`.
	{"backend without region and key", "the target's region and `<name>/<target>.tfstate` are written",
		asWritten, with(edit{defaultBackend, "    backend: {bucket: plain-state, lock_table: plain-locks, region: eu-central-1, key: shop/plain.tfstate}\n"}), map[string]outcome{
			"plain": {differs, "backend.tf", `backend.tf:6: [key            = ""] [key            = "shop/plain.tfstate"]`},
		}},
	{"backend with no member", "the four members are written",
		with(edit{defaultBackend, "    backend: {}\n"}), with(edit{defaultBackend, "    backend: {bucket: plain-state, lock_table: plain-locks, region: eu-central-1, key: shop/plain.tfstate}\n"}), map[string]outcome{
			"plain": {differs, "backend.tf", `backend.tf:5: [bucket         = ""] [bucket         = "plain-state"]`},
		}},
	{"backend beside no region", "the target's region is written", with(edit{"    region: eu-central-1\n", ""}), asWritten, map[string]outcome{
		"plain": {differs, "main.tf", `main.tf:5: [region = ""] [region = "eu-central-1"]`},
	}},
	{"backend removed", "`backend` is removed", asWritten,
		side{definition: []edit{{defaultBackend, ""}}, wants: []string{composeOverride, workerManifest}}, map[string]outcome{
			"plain": {differs, "backend.tf, main.tf, versions.tf", `backend.tf: only in the first`},
		}},

	// Names outside the pattern for ids. The earlier parser accepts each.
	{"name of the definition", "`My Shop` becomes `my-shop`", with(edit{"name: shop\n", "name: My Shop\n"}), with(edit{"name: shop\n", "name: my-shop\n"}), map[string]outcome{
		"dev":    same,
		"hybrid": {differs, "README.md, backend.tf, main.tf", `README.md:1: [# Caravan hybrid-dev target — My Shop / hybrid] [# Caravan hybrid-dev target — my-shop / hybrid]`},
		"cloud":  {differs, "README.md, backend.tf, main.tf", `README.md:1: [# Caravan Fargate target — My Shop / cloud] [# Caravan Fargate target — my-shop / cloud]`},
	}},
	{"name of an entry", "`Worker` becomes `worker`, in the compose file too",
		side{definition: []edit{{"  worker:\n", "  Worker:\n"}, {"{worker: container}", "{Worker: container}"}}, compose: []edit{{"  worker:\n", "  Worker:\n"}}}, asWritten, map[string]outcome{
			"dev":    {differs, composeOverride, composeOverride + `:9: [Worker:] [worker:]`},
			"hybrid": {differs, composeOverride, composeOverride + `:9: [Worker:] [worker:]`},
			"cloud":  same,
		}},
	{"name of a wagon", "`ocr_engine` becomes `OcrEngine`",
		with(edit{"  Ocr:\n", "  ocr_engine:\n"}, edit{"{Ocr: container}", "{ocr_engine: container}"}),
		with(edit{"  Ocr:\n", "  OcrEngine:\n"}, edit{"{Ocr: container}", "{OcrEngine: container}"}), map[string]outcome{
			"dev":    {differs, composeOverride, composeOverride + `:17: [CARAVAN_RPC_PEERS: '{"ocr_engine":{"mode":"http","url":"http://ocr-engine:8080"}}'] [CARAVAN_RPC_PEERS: '{"OcrEngine":{"mode":"http","url":"http://ocr-engine:8080"}}']`},
			"hybrid": {differs, composeOverride, composeOverride + `:16: [CARAVAN_RPC_PEERS: '{"ocr_engine":{"mode":"http","url":"http://ocr-engine:8080"}}'] [CARAVAN_RPC_PEERS: '{"OcrEngine":{"mode":"http","url":"http://ocr-engine:8080"}}']`},
			"cloud":  {differs, "main.tf", `main.tf:227: [{ name = "CARAVAN_RPC_PEERS", value = "{\"ocr_engine\":{\"mode\":\"http\",\"url\":\"http://ocr-engine.shop.local:8080\"}}" },] [{ name = "CARAVAN_RPC_PEERS", value = "{\"OcrEngine\":{\"mode\":\"http\",\"url\":\"http://ocr-engine.shop.local:8080\"}}" },]`},
		}},
	{"name of a resource, a capital", "`Files` becomes `files`",
		with(edit{lastResource, "  Files: {type: bucket}\n"}, edit{workerUses, "    uses: [jobs, Files, api_key]\n"}), asWritten, everywhere(same)},
	{"name of a resource, a digit and a dot", "`2nd.files` becomes `files`",
		with(edit{lastResource, "  2nd.files: {type: bucket}\n"}, edit{workerUses, "    uses: [jobs, 2nd.files, api_key]\n"}), asWritten, map[string]outcome{
			"dev":    same,
			"hybrid": {differs, "iam.tf, main.tf", `iam.tf:17: [Resource = [aws_s3_bucket.r_2nd_files.arn, "${aws_s3_bucket.r_2nd_files.arn}/*"]] [Resource = [aws_s3_bucket.files.arn, "${aws_s3_bucket.files.arn}/*"]]`},
			"cloud":  {differs, "iam.tf, main.tf", `iam.tf:26: [Resource = [aws_s3_bucket.r_2nd_files.arn, "${aws_s3_bucket.r_2nd_files.arn}/*"]] [Resource = [aws_s3_bucket.files.arn, "${aws_s3_bucket.files.arn}/*"]]`},
		}},
	{"name of a secret with a path", "`Api.Key` becomes `api_key`",
		with(edit{lastSecret, "  Api.Key: {from: env, path: API_KEY}\n"}, edit{"api_key]", "Api.Key]"}), asWritten, everywhere(same)},
	{"name of a secret without a path", "`API_KEY` becomes `api_key`",
		with(edit{lastSecret, "  API_KEY: {from: env}\n"}, edit{"api_key]", "API_KEY]"}), with(edit{lastSecret, "  api_key: {from: env}\n"}), map[string]outcome{
			"dev":    same,
			"hybrid": same,
			"cloud":  {differs, "caravan.tfwiring.json, main.tf", `caravan.tfwiring.json:5: ["env_name": "API_KEY",] ["env_name": "api_key",]`},
		}},
}

// witnessed is what the cases above have shown, in one table: for each case the outcome on
// every target it is run on, and the file under testdata/fate that asks for the same edit,
// with the finding there. TestWitnessedTable holds it to the cases and to the files.
//
// A case without a file has an edit that no finding asks for as such, and says why it is
// here. Its outcome is evidence for no row.
var witnessed = map[string]struct {
	file, finding string
	why           string
	on            map[string]verdict
}{
	"control, another database name": {why: "the control", on: on(differs, differs, differs, differs)},

	"cron trigger":                           {why: "a cron trigger stays and is given a path; that the old one had no effect is shown", on: on(equal, equal, equal)},
	"cron trigger, the only one":             {why: "as the one above", on: on(equal, equal, equal)},
	"http trigger":                           {why: "an http trigger stays, without its path and public; that all of it had no effect is shown", on: on(equal, equal, equal)},
	"repeated queue trigger":                 {file: "triggers/two-queue-on-one-queue", finding: "fate.changed /entries/api/triggers/1/queue", on: on(equal, equal, equal)},
	"repeated http trigger":                  {file: "triggers/two-http-equal", finding: "fate.changed /entries/api/triggers/1/http", on: on(equal, equal, equal)},
	"repeated cron trigger":                  {why: "a repeated cron trigger is not refused", on: on(equal, equal, equal)},
	"two http triggers with different ports": {file: "triggers/two-http-other-ports", finding: "fate.changed /entries/api/triggers/1/http", on: on(equal, equal, equal)},

	"store secret, unused": {why: "a store secret stays, with its path as its id; that it had no effect is shown", on: on(equal, equal, equal)},
	"store secret, used":   {why: "as the one above", on: on(equal, equal, equal)},

	"local kv, unused":                  {why: "the type kv stays; that it had no effect is shown", on: on(equal, equal, equal)},
	"local kv, used":                    {why: "as the one above", on: on(equal, equal, equal)},
	"managed kv, unused":                {why: "as the one above", on: on(equal, layout, layout, layout)},
	"managed kv, used":                  {why: "as the one above", on: on(equal, layout, layout, layout)},
	"local llm, unused":                 {file: "values/type-llm", finding: "fate.not-carried /resources/feed/type", on: on(equal, equal, equal)},
	"local llm, used":                   {file: "values/type-llm", finding: "fate.not-carried /resources/feed/type", on: on(equal, equal, equal)},
	"managed llm, unused":               {file: "values/type-llm", finding: "fate.not-carried /resources/feed/type", on: on(equal, layout, layout, layout)},
	"managed llm, used":                 {file: "values/type-llm", finding: "fate.not-carried /resources/feed/type", on: on(equal, layout, layout, layout)},
	"local stream, unused":              {file: "values/type-stream", finding: "fate.not-carried /resources/feed/type", on: on(equal, equal, equal)},
	"local stream, used":                {file: "values/type-stream", finding: "fate.not-carried /resources/feed/type", on: on(equal, equal, equal)},
	"managed stream, unused":            {file: "values/type-stream", finding: "fate.not-carried /resources/feed/type", on: on(equal, layout, layout, layout)},
	"managed stream, used":              {file: "values/type-stream", finding: "fate.not-carried /resources/feed/type", on: on(equal, differs, differs, differs)},
	"managed stream, read by a trigger": {file: "triggers/stream-on-a-stream", finding: "fate.not-carried /entries/worker/triggers/0/stream", on: on(equal, differs, differs, differs)},

	"by-id, unused, the resource removed": {why: "the finding asks to remove the word, not the resource", on: on(equal, equal, equal)},
	"by-id, used, the resource removed":   {why: "as the one above", on: on(equal, equal, equal)},
	"by-id, unused, the word removed":     {file: "values/by-id-resource", finding: "fate.not-carried /resources/jobs/composition", on: on(differs, differs, differs)},
	"by-id, used, the word removed":       {file: "values/by-id-resource", finding: "fate.not-carried /resources/jobs/composition", on: on(differs, differs, differs)},
	"by-id in an override":                {file: "values/by-id-override-scalar", finding: "fate.not-carried /targets/local/composition/jobs", on: on(differs, differs, differs)},
	"by-id as the default":                {file: "values/by-id-default", finding: "fate.not-carried /targets/local/default_composition", on: on(differs, differs, differs)},

	"kind of a queue, managed by the override":  {file: "overrides/queue-managed-by-mode", finding: "fate.dropped /targets/local/composition/r/kind", on: on(equal, equal, equal)},
	"kind of a bucket, managed by the override": {file: "overrides/bucket-managed-by-mode", finding: "fate.dropped /targets/local/composition/r/kind", on: on(equal, equal, equal)},
	"kind of a queue, managed by the resource":  {file: "overrides/queue-managed-by-resource", finding: "fate.dropped /targets/local/composition/r/kind", on: on(equal, equal, equal)},
	// On dev the default is local. The finding there is overrides/queue-local-by-default, which
	// renames the key and keeps it, so the difference on dev is what a removal would lose.
	"kind of a queue, as the target's default has it": {file: "overrides/queue-managed-by-default", finding: "fate.dropped /targets/local/composition/r/kind", on: on(differs, equal, equal)},
	// On dev the finding is overrides/bucket-local-by-default, which renames the key as well.
	"kind of a bucket, as the target's default has it": {file: "overrides/bucket-managed-by-default", finding: "fate.dropped /targets/local/composition/r/kind", on: on(equal, equal, equal)},

	"backend without region and key": {file: "backend/no-region-no-key", finding: "fate.default-changed /targets/local/backend", on: on("", "", "", differs)},
	"backend with no member":         {file: "backend/empty", finding: "fate.changed /targets/local/backend", on: on("", "", "", differs)},
	"backend beside no region":       {file: "backend/no-target-region", finding: "fate.changed /targets/local", on: on("", "", "", differs)},
	"backend removed":                {why: "no finding asks to remove a backend", on: on("", "", "", differs)},

	"name of the definition":                {why: "the schema judges a name, once the version is stated", on: on(equal, differs, differs)},
	"name of an entry":                      {why: "as the one above", on: on(differs, differs, equal)},
	"name of a wagon":                       {why: "as the one above", on: on(differs, differs, differs)},
	"name of a resource, a capital":         {why: "as the one above", on: on(equal, equal, equal)},
	"name of a resource, a digit and a dot": {why: "as the one above", on: on(equal, differs, differs)},
	"name of a secret with a path":          {why: "as the one above", on: on(equal, equal, equal)},
	"name of a secret without a path":       {why: "as the one above", on: on(equal, equal, differs)},
}

// on has the outcomes on dev, hybrid, cloud and plain, in this order. "" is a target that the
// case is not run on, and so is one that is not given.
func on(outcomes ...verdict) map[string]verdict {
	out := map[string]verdict{}
	for i, o := range outcomes {
		if o != "" {
			out[[]string{"dev", "hybrid", "cloud", "plain"}[i]] = o
		}
	}
	return out
}

func TestWitnessedTable(t *testing.T) {
	seen := map[string]bool{}
	for _, c := range earlierCases {
		row, ok := witnessed[c.name]
		if !ok || seen[c.name] {
			t.Errorf("%s: it is in the table: %t, and it is a case already: %t", c.name, ok, seen[c.name])
			continue
		}
		seen[c.name] = true
		outcomes := map[string]verdict{}
		for target, o := range c.want {
			outcomes[target] = o.verdict
		}
		if !maps.Equal(outcomes, row.on) {
			t.Errorf("%s: the table has %v, and the case %v", c.name, row.on, outcomes)
		}
		if (row.file == "") == (row.why == "") || (row.file == "") != (row.finding == "") {
			t.Errorf("%s: it needs a file with its finding, or why it has none", c.name)
		}
		if row.file == "" {
			continue
		}
		name := filepath.Join("..", "..", "testdata", "fate", filepath.FromSlash(row.file))
		if _, err := os.Stat(name + ".yaml"); err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
		list, err := os.ReadFile(name + ".expect")
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if !slices.Contains(strings.Split(string(list), "\n"), strings.Replace(row.finding, " ", "\t", 1)) {
			t.Errorf("%s: %s does not list %s", c.name, row.file, row.finding)
		}
	}
	for name := range witnessed {
		if !seen[name] {
			t.Errorf("%s: no case has this name", name)
		}
	}
}

func TestOneEmptyLineMore(t *testing.T) {
	for _, c := range []struct {
		more, text string
		want       bool
	}{
		{"a\n\nb\n", "a\nb\n", true},
		{"a\n\n", "a\n", true},
		{"a\n\n\nb\n", "a\nb\n", false},
		{"\na\n\nb\n", "a\nb\n", false},
		{"a\nb\n", "a\nb\n", false},
		{"a\nb\n", "a\n\nb\n", false},
		{"a\n\nc\n", "a\nb\n", false},
		{"a\n \nb\n", "a\nb\n", false},
	} {
		if got := oneEmptyLineMore(c.more, c.text); got != c.want {
			t.Errorf("%q and %q: %t", c.more, c.text, got)
		}
	}
}

func TestWhatTheEarlierCompilerWrote(t *testing.T) {
	for _, c := range earlierCases {
		if len(c.want) == 0 {
			t.Errorf("%s: no target is compared", c.name)
		}
		for target := range c.want {
			if earlierFiles[target] == nil {
				t.Errorf("%s: no target is named %s", c.name, target)
			}
		}
		for _, target := range []string{"dev", "hybrid", "cloud", "plain"} {
			want, ok := c.want[target]
			if !ok {
				continue
			}
			t.Run(c.name+"/"+target, func(t *testing.T) {
				sides, err := compilePair(t.TempDir(), target, c.first, c.second)
				if err != nil {
					t.Fatalf("%s: nothing was compared: %v", c.edit, err)
				}
				got := compare(sides[0], sides[1], generated(target))
				t.Logf("%s: %s", c.edit, got)
				if got != want {
					t.Errorf("%s:\n got %s\nwant %s", c.edit, got, want)
				}
				if main := generated(target) + "main.tf"; got.verdict == layout && !oneEmptyLineMore(sides[0][main], sides[1][main]) {
					t.Errorf("%s: the first main.tf is not the second with one empty line more", c.edit)
				}
				// The compiler read the edit, whatever it then wrote.
				_, one := resolvedPlan(t, target, c.first)
				_, two := resolvedPlan(t, target, c.second)
				if one == two {
					t.Errorf("%s: the compiler read the two inputs as one", c.edit)
				}
			})
		}
	}
}

// A comparison that has nothing to compare is an error and never an outcome.
func TestWitnessOfNothing(t *testing.T) {
	broken := with(edit{lastSecret, "  other: {from: env, path: API_KEY}\n"}) // api_key is still referred to
	for _, c := range []struct {
		name, target  string
		first, second side
		says          string
	}{
		{"the first does not compile", "dev", broken, asWritten, "side 1: the definition does not compile"},
		{"the second does not compile", "dev", asWritten, broken, "side 2: the definition does not compile"},
		{"neither compiles", "dev", broken, broken, "side 1: the definition does not compile"},
		{"a target that is not declared", "nowhere", asWritten, asWritten, "side 1: the definition does not compile"},
		{"nothing is run", "", asWritten, asWritten, "no file is expected"},
		{"a file is not written", "dev", asWritten, side{wants: []string{"main.tf"}}, "side 2: main.tf was not written"},
		{"a key that is not read", "dev", with(edit{"    dockerfile: services/worker/Dockerfile\n    triggers:", "    docker: x\n    triggers:"}), asWritten, "side 1: the compiler says: "},
		{"an edit of nothing", "dev", with(edit{"no such text", ""}), asWritten, "nothing to edit"},
	} {
		got, err := comparePair(t.TempDir(), c.target, c.first, c.second)
		if err == nil || !strings.Contains(err.Error(), c.says) || got != (outcome{}) {
			t.Errorf("%s: outcome %+v, error %v; want an error with %q", c.name, got, err, c.says)
		}
	}
	// Two trees in which the child wrote nothing are alike, and are refused.
	dir := t.TempDir()
	wrote, err := compileIn(filepath.Join(dir, "shop"), t.TempDir(), map[string]string{"caravan.yaml": earlierDefinition}, "")
	if err != nil || len(wrote) != 0 {
		t.Fatalf("a child without a target wrote %v, error %v", wrote, err)
	}
	for target := range earlierFiles {
		if err := written(wrote, target, nil); err == nil {
			t.Errorf("%s: an empty directory passes", target)
		}
	}
}

func TestWitnessCompares(t *testing.T) {
	text := "a\n\nb\n"
	for _, c := range []struct {
		name          string
		first, second map[string]string
		want          outcome
	}{
		{"the same", map[string]string{"p/x": text}, map[string]string{"p/x": text}, outcome{verdict: equal}},
		{"an empty line", map[string]string{"p/x": text}, map[string]string{"p/x": "a\nb\n"}, outcome{layout, "x", "x:2: [] [b]"}},
		{"a line of one space", map[string]string{"p/x": "a\n \nb\n"}, map[string]string{"p/x": "a\nb\n"}, outcome{differs, "x", "x:2: [] [b]"}},
		{"a line", map[string]string{"p/x": text}, map[string]string{"p/x": "a\n\nc\n"}, outcome{differs, "x", "x:3: [b] [c]"}},
		{"no last line break", map[string]string{"p/x": "a\n"}, map[string]string{"p/x": "a"}, outcome{layout, "x", "x:2: [] [(end)]"}},
		{"an empty file more", map[string]string{"p/x": text}, map[string]string{"p/x": text, "p/y": ""}, outcome{differs, "y", "y: only in the second"}},
		{"layout first and a line after", map[string]string{"p/x": text, "p/y": "a"}, map[string]string{"p/x": "a\nb\n", "p/y": "b"}, outcome{differs, "x, y", "x:2: [] [b]"}},
		{"a line first and layout after", map[string]string{"p/x": "a", "p/y": text}, map[string]string{"p/x": "b", "p/y": "a\nb\n"}, outcome{differs, "x, y", "x:1: [a] [b]"}},
	} {
		if got := compare(c.first, c.second, "p/"); got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.name, got, c.want)
		}
	}
}

// One input gives one output, whatever the directory above it.
func TestWitnessOfOneInput(t *testing.T) {
	for target := range earlierFiles {
		got, err := comparePair(t.TempDir(), target, asWritten, asWritten)
		if err != nil || got.verdict != equal {
			t.Errorf("%s: %s, error %v", target, got, err)
		}
	}
}

// The whole of the file whose two empty strings the later format does not write.
func TestEarlierBackendFile(t *testing.T) {
	files, err := asWritten.files()
	if err != nil {
		t.Fatal(err)
	}
	wrote, err := compileIn(filepath.Join(t.TempDir(), "shop"), t.TempDir(), files, "plain")
	if err != nil {
		t.Fatal(err)
	}
	const want = `# Generated by ` + "`caravan compile`" + `. Do not edit by hand — backend.tf.

 terraform {
  backend "s3" {
    bucket         = "plain-state"
    key            = ""
    region         = ""
    dynamodb_table = "plain-locks"
    encrypt        = true
  }
}
`
	if got := wrote["caravan-out/plain/generated/backend.tf"]; got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

// The files a managed queue gives are the same with `kind` and without it, and the
// variant that `spec` printed is not.
func TestEarlierVariantOfAManagedQueue(t *testing.T) {
	for _, target := range []string{"dev", "hybrid", "cloud"} {
		one, _ := resolvedPlan(t, target, override("jobs: {mode: cloud-managed, kind: rabbitmq}"))
		two, _ := resolvedPlan(t, target, override("jobs: {mode: cloud-managed}"))
		if a, b := one.ResolvedResources["jobs"].Variant, two.ResolvedResources["jobs"].Variant; a != "rabbitmq" || b != "redis-streams" {
			t.Errorf("%s: the variants are %q and %q", target, a, b)
		}
	}
}

// The names the cases above call outside the pattern are outside it, the names they
// become are not, and a target's name, which its output path holds, is accepted too.
func TestEarlierNames(t *testing.T) {
	text, err := os.ReadFile("../../schema/definition.json")
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Properties struct {
			Seams struct{ PatternProperties map[string]any }
		}
		Defs struct {
			ID struct{ Pattern string }
		} `json:"$defs"`
	}
	if err := json.Unmarshal(text, &schema); err != nil {
		t.Fatal(err)
	}
	wagon := ""
	for wagon = range schema.Properties.Seams.PatternProperties {
	}
	for _, c := range []struct {
		pattern       string
		outside, into []string
	}{
		{wagon, []string{"ocr_engine"}, []string{"Ocr", "OcrEngine"}},
		{schema.Defs.ID.Pattern, []string{"My Shop", "Worker", "Files", "2nd.files", "Api.Key", "API_KEY", "Dev.1 box"}, []string{"shop", "my-shop", "worker", "files", "api_key"}},
	} {
		if c.pattern == "" {
			t.Fatal("the schema states no pattern where one is read")
		}
		re := regexp.MustCompile(c.pattern)
		for _, name := range c.outside {
			if re.MatchString(name) {
				t.Errorf("%q matches %s", name, c.pattern)
			}
		}
		for _, name := range c.into {
			if !re.MatchString(name) {
				t.Errorf("%q does not match %s", name, c.pattern)
			}
		}
	}

	files, err := with(edit{"  dev:\n", "  Dev.1 box:\n"}).files()
	if err != nil {
		t.Fatal(err)
	}
	wrote, err := compileIn(filepath.Join(t.TempDir(), "shop"), t.TempDir(), files, "Dev.1 box")
	if err != nil {
		t.Fatal(err)
	}
	if err := written(wrote, "Dev.1 box", earlierFiles["dev"]); err != nil {
		t.Error(err)
	}
}
