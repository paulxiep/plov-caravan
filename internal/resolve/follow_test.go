package resolve

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"sync"
	"testing"

	"github.com/paulxiep/caravan/internal/load"
)

// making writes definitions, compose files and source trees at random. The same seed
// makes the same ones.
type making struct{ *rand.Rand }

func (m making) one(of ...string) string { return of[m.IntN(len(of))] }

func (m making) sometimes(percent int, s string) string {
	if m.IntN(100) < percent {
		return s
	}
	return ""
}

func (m making) some(most int, of ...string) string {
	var items []string
	for range m.IntN(most + 1) {
		items = append(items, m.one(of...))
	}
	return "[" + strings.Join(items, ", ") + "]"
}

// members writes a map from pairs of a key and a value. A pair with no value is left out.
func members(pairs ...string) string {
	var out []string
	for i := 0; i < len(pairs); i += 2 {
		if pairs[i+1] != "" {
			out = append(out, pairs[i]+": "+pairs[i+1])
		}
	}
	return "{" + strings.Join(out, ", ") + "}"
}

func (m making) entry() string {
	return members(
		"path", m.one("", "", "api", "./api", "jobs", "../far", "."),
		"language", m.one("", "", "go", "go", "rust", "python", "java", "kotlin"),
		"singleton", m.one("", "", "true", "false"),
		"uses", m.sometimes(60, m.some(3, "queue", "cache", "disk", "secret", "queue_url", "files", "nothing", "{resource: queue, access: consumer}", "{resource: queue, access: read}", "{resource: disk, access: mount}", "{resource: secret, access: read}")),
		"triggers", m.sometimes(50, m.some(3, "{http: {}}", "{http: {port: 80}}", "{http: {port: 81}}", "{queue: {from: queue}}", "{queue: {from: queue, batch: 1}}", "{queue: {from: queue, batch: 5}}", "{queue: {from: cache}}", "{queue: {from: nothing}}",
			"{cron: {schedule: '0 9 * * 1', path: /x, timezone: utc}}", "{cron: {schedule: '61 9 * * 1', path: /y, timezone: Mars}}")),
	)
}

// setting is the name of a setting, of a few so that two things often have one.
func (m making) setting() string {
	return m.one("QUEUE_URL", "CACHE_URL", "REDIS_URL", "SECRET", "AWS_REGION", "S3_BUCKET", "PORT", "CARAVAN_QUEUE_BACKEND")
}

func (m making) settings(details ...string) string {
	if m.IntN(100) < 70 {
		return ""
	}
	var pairs []string
	for _, detail := range details {
		pairs = append(pairs, detail, m.sometimes(50, m.setting()))
	}
	return members(pairs...)
}

func (m making) secret() string {
	from, id := m.one("", "env", "store"), m.one("", "x")
	if from == "store" {
		id = "x"
	}
	return members("from", from, "id", id, "name", m.sometimes(40, m.setting()))
}

func (m making) wagon() string {
	return members(
		"provider", m.one("", "api", "api", "jobs", "nothing"),
		"callers", m.one("", "", "[]", "[api]", "[api, jobs]", "[jobs, jobs]", "[web]", "[api, nothing]"),
		"interface", m.one("", "wagon.json"),
		"service_name", m.one("", "", "api", "first", "redis", "minio"),
		"function_stage", m.sometimes(25, "stage"),
	)
}

func (m making) target() string {
	entry := func() string { return m.one("container", "container", "external") }
	wagon := func() string { return m.one("inproc", "container", "container", "external", "function") }
	return members(
		"runtime", m.one("docker-compose", "docker-compose", "aws"),
		"region", m.one("", "eu-west-1"),
		"creds_passthrough", m.one("", "", "true", "false"),
		"default_composition", m.one("", "", "cloud-managed", "oss-local"),
		"backend", m.sometimes(10, "{bucket: b, lock_table: l}"),
		"entries", m.sometimes(60, members("api", m.sometimes(60, entry()), "jobs", m.sometimes(60, entry()), "nothing", m.sometimes(15, entry()))),
		"seams", m.sometimes(80, members("First", m.sometimes(70, wagon()), "Second", m.sometimes(60, wagon()), "Redis", m.sometimes(50, wagon()), "Nothing", m.sometimes(15, wagon()))),
		"composition", m.sometimes(40, members(
			"queue", m.one("", "oss-local", "{variant: rabbitmq}", "{variant: minio}", "{mode: cloud-managed, variant: rabbitmq}"),
			"cache", m.one("", "cloud-managed", "{variant: redis}", "{mode: oss-local, variant: postgres}"),
			"nothing", m.sometimes(15, m.one("oss-local", "{variant: rabbitmq}")))),
	)
}

func (m making) definition() string {
	return head + m.sometimes(20, "default_target: "+m.one("one", "nothing")+"\n") +
		"entries: " + members("api", m.entry(), "jobs", m.sometimes(75, m.entry()), "web", m.sometimes(50, m.entry())) + "\n" +
		"resources: " + members(
		"queue", members("type", "queue", "variant", m.one("", "", "rabbitmq", "minio"), "composition", m.one("", "", "cloud-managed"), "settings", m.settings("url", "host")),
		"cache", members("type", "cache", "composition", m.one("", "cloud-managed"), "database", m.sometimes(10, "x"), "settings", m.settings("url")),
		"disk", "{type: volume, size_gib: 1}",
		"files", members("type", "bucket", "variant", m.one("", "minio", "redis"), "settings", m.settings("bucket", "region", "endpoint", "colour")),
		"fi_les", m.sometimes(20, "{type: bucket}"), "fi-les", m.sometimes(20, "{type: bucket}"),
		m.one("store", "web", "secret"), m.sometimes(40, members("type", "db.sql", "extensions", m.sometimes(50, m.some(3, "vector", "postgis"))))) + "\n" +
		"secrets: " + members("secret", m.secret(),
		"port", m.sometimes(20, "{}"), "queue_url", m.sometimes(20, "{}")) + "\n" +
		"seams: " + members("First", m.wagon(), "Second", m.sometimes(60, m.wagon()), "Redis", m.sometimes(40, m.wagon())) + "\n" +
		"targets: " + members("one", m.target(), "two", m.sometimes(60, m.target())) + "\n"
}

func (m making) compose() string {
	service := func() string {
		return members("image", "x", "extends", m.sometimes(10, "other"),
			"expose", m.one("", "[80]", "[80, 81]", "['80-82']", "['${P}']", "[80, '${P}']", "[80, 81, '${P}']"),
			"scale", m.one("", "", "0", "1", "2", "'${N}'"),
			"deploy", m.one("", "", "", "{mode: global}", "{mode: '${M}'}", "{mode: replicated, replicas: 1}", "{replicas: 1}"))
	}
	return m.sometimes(20, "include: [more.yaml]\n") + "services: " + members("other", "{image: x}", "api", m.sometimes(85, service()), "jobs", m.sometimes(85, service()),
		"web", m.sometimes(85, service()), "first", m.sometimes(20, service()), "redis", m.sometimes(20, service())) + "\n"
}

func (m making) files() []string {
	switch m.IntN(4) {
	case 0:
		return []string{"api/go.mod", "jobs/requirements.txt"}
	case 1:
		return []string{"api/x", "jobs/go.mod", "jobs/Cargo.toml"}
	case 2:
		return []string{"api/package.json", "go.mod"}
	}
	return nil
}

// TestFollowedFixesOfAnyDefinition makes definitions at random, and does what every hint
// about them says. Each fix mends what it is for, and leads to nothing that it does not
// announce.
func TestFollowedFixesOfAnyDefinition(t *testing.T) {
	const definitions, shards = 2000, 8
	made, selecting := 0, 0
	codes, failed := map[string]int{}, map[string]bool{}
	var leads leadsSeen
	var mu sync.Mutex
	var wait sync.WaitGroup
	one := func(seed uint64) {
		m := making{rand.New(rand.NewPCG(seed, 1))}
		c := inputCase{text: m.definition(), compose: m.sometimes(90, m.compose()), files: m.files()}
		got, found := load.Definition("caravan.yaml", []byte(c.text))
		if got.Definition == nil {
			t.Errorf("the schema refuses seed %d: %s\n%s", seed, found.Text(), c.text)
			return
		}
		done := func(f Finding, one Fix, err error) {
			mu.Lock()
			defer mu.Unlock()
			made++
			codes[f.Code.String()]++
			// One example of each kind of failure is enough to read.
			if err != nil && !failed[f.Code.String()+codeIn(err.Error())] {
				failed[f.Code.String()+codeIn(err.Error())] = true
				t.Errorf("seed %d: %s\nthe fix %+v: %v\n%s%s%q", seed, f.Diagnostic.Text(), one.Edits, err, c.text, c.compose, c.files)
			}
		}
		followAll(t, startOf(t, c.text, c.inputs()), anyFix, &leads, done)
		// What selects a target does so for a call that names none.
		followAll(t, startWith(t, c.text, c.inputs(), OneTarget("")), selects, &leads, func(f Finding, one Fix, err error) {
			mu.Lock()
			selecting++
			mu.Unlock()
			done(f, one, err)
		})
	}
	for shard := range uint64(shards) {
		wait.Go(func() {
			for seed := shard; seed < definitions; seed += shards {
				one(seed)
			}
		})
	}
	wait.Wait()
	t.Logf("%d fixes of %d definitions, %d of them of what a call selects, by code: %v", made, definitions, selecting, codes)
	seen, unseen := leads.report()
	t.Logf("%d leads came true:\n%s\nnot here:\n%s", len(seen), strings.Join(seen, "\n"), strings.Join(unseen, "\n"))
	if made < 5*definitions || selecting < 100 || len(codes) < 22 {
		t.Error("too few for a test")
	}
}

// codeIn returns the code at the end of a finding's text.
func codeIn(text string) string {
	if i := strings.LastIndexByte(text, '['); i >= 0 {
		text, _, _ = strings.Cut(text[i:], "]")
	}
	return fmt.Sprint(" ", text)
}
