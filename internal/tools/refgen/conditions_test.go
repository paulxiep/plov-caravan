package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/load"
	"github.com/paulxiep/caravan/internal/resolve"
)

// What conditions.go tells in words is asked here of the resolver, with a definition on each side
// of each condition. The definitions are written from the words.

const composeFile = "services:\n  api:\n    build: ./api\n    image: shop-api\n  worker:\n    build: ./api\n    image: shop-worker\n"

// checked resolves a definition of two entries that share their code. The rest of it, and the one
// target, are as given.
func checked(t *testing.T, api, rest, target string) resolve.Result {
	t.Helper()
	language, more := `"language": "rust"`, api
	if strings.HasPrefix(api, `"language"`) {
		language, more = strings.TrimSuffix(api, ","), ""
	}
	text := fmt.Sprintf(`{"caravan": "0.1", "name": "shop",
		"entries": {"api": {"path": "api", %s%s}, "worker": {"path": "api", %s}}%s,
		"targets": {"t": {%s}}}`, language, more, language, rest, target)
	// An author's file is loaded first, so a case that the schema rejects would show nothing.
	loaded, issues := load.Definition("caravan.yaml", []byte(text))
	if loaded.Definition == nil {
		t.Fatalf("not a definition: %s\n%s", issues.Text(), text)
	}
	return resolve.Check(loaded.Definition, resolve.Inputs{Compose: &resolve.ComposeFile{Name: "compose.yaml", Data: []byte(composeFile)}}, resolve.OneTarget("t"))
}

func has(r resolve.Result, code diag.Code) bool {
	return slices.ContainsFunc(r.Diagnostics, func(d diag.Diagnostic) bool { return d.Code == code.String() })
}

const (
	compose = `"runtime": "docker-compose"`
	aws     = `"runtime": "aws", "region": "eu-west-1", "backend": {"bucket": "state", "lock_table": "locks"}, "default_composition": "cloud-managed"`
	passing = compose + `, "creds_passthrough": true, "region": "eu-west-1", "default_composition": "cloud-managed"`
)

func resources(list string) string { return `, "resources": {` + list + `}` }
func wagon(more string) string {
	return `, "seams": {"Billing": {"provider": "worker", "callers": ["api"]` + more + `}}`
}

func TestEachRefusalIsGivenWhenItSays(t *testing.T) {
	type side struct{ api, rest, target string }
	apart := func(placed string) string { return `, "seams": {"Billing": "` + placed + `"}` }
	language := func(name string) string { return `"language": "` + name + `",` }
	cases := []struct {
		code           diag.Code
		refused, taken []side
	}{
		{diag.TargetExternal,
			[]side{{"", "", compose + `, "entries": {"api": "container", "worker": "external"}`}, {"", wagon(""), compose + apart("external")}},
			[]side{{"", "", compose + `, "entries": {"api": "container", "worker": "container"}`}, {"", wagon(""), compose + apart("container")}}},
		{diag.TargetSecretStore,
			[]side{{"", `, "secrets": {"key": {"from": "store", "id": "a"}}`, compose}, {"", `, "secrets": {"key": {"from": "store", "id": "a"}}`, aws}},
			[]side{{"", `, "secrets": {"key": {"from": "env"}}`, compose}}},
		{diag.TargetSecretNotDelivered,
			[]side{{`, "uses": ["key"]`, `, "secrets": {"key": {"from": "env"}}`, compose}},
			[]side{{"", `, "secrets": {"key": {"from": "env"}}`, compose}, {`, "uses": ["key"]`, `, "secrets": {"key": {"from": "env"}}`, aws}}},
		{diag.TargetAccessLevel,
			[]side{{`, "uses": [{"resource": "jobs", "access": "producer"}]`, resources(`"jobs": {"type": "queue"}`), compose}},
			[]side{{`, "uses": ["jobs"]`, resources(`"jobs": {"type": "queue"}`), compose}}},
		{diag.TargetHTTPTrigger,
			[]side{{`, "triggers": [{"http": {"port": 80}}]`, "", aws}},
			[]side{{`, "triggers": [{"http": {"port": 80}}]`, "", compose}, {"", "", aws}}},
		{diag.TargetSingleton,
			[]side{{`, "singleton": true`, "", aws}},
			[]side{{`, "singleton": false`, "", aws}, {`, "singleton": true`, "", compose}}},
		{diag.TargetVolume, []side{{"", resources(`"disk": {"type": "volume", "size_gib": 1}`), compose}}, []side{{"", "", compose}}},
		{diag.TargetCron,
			[]side{{`, "triggers": [{"cron": {"schedule": "0 1 * * *", "path": "/tick"}}]`, "", compose}},
			[]side{{`, "triggers": [{"cron": {"schedule": "0 1 * * *", "path": "/tick"}}]`, "", compose + `, "entries": {"worker": "container"}`}}},
		{diag.TargetKV, []side{{"", resources(`"table": {"type": "kv"}`), compose}}, []side{{"", resources(`"table": {"type": "cache"}`), compose}}},
		{diag.TargetQueueBatch,
			[]side{{`, "triggers": [{"queue": {"from": "jobs", "batch": 2}}]`, resources(`"jobs": {"type": "queue"}`), compose}},
			[]side{{`, "triggers": [{"queue": {"from": "jobs", "batch": 1}}]`, resources(`"jobs": {"type": "queue"}`), compose}, {`, "triggers": [{"queue": {"from": "jobs"}}]`, resources(`"jobs": {"type": "queue"}`), compose}}},
		{diag.TargetPythonProviderApart,
			[]side{{language("python"), wagon(""), compose + apart("container")}},
			[]side{{language("python"), wagon(""), compose + apart("inproc")}, {language("go"), wagon(""), compose + apart("container")}}},
		{diag.TargetProviderApart,
			[]side{{language("go"), wagon(""), compose + apart("container")}, {language("scala"), wagon(""), compose + apart("container")}},
			[]side{{language("go"), wagon(""), compose + apart("inproc")}, {language("rust"), wagon(""), compose + apart("container")}}},
		{diag.TargetFunctionProvider,
			[]side{{language("typescript"), wagon(""), aws + apart("function")}},
			[]side{{language("python"), wagon(""), aws + apart("function")}, {language("typescript"), wagon(""), aws + apart("inproc")}}},
		{diag.TargetAcrossCodeSets,
			[]side{{"", `, "seams": {"Billing": {"provider": "worker", "interface": "b.json"}}`, compose + apart("container")}},
			[]side{{"", wagon(""), compose + apart("container")}}},
		{diag.TargetProviderNoSDK,
			[]side{{language("ruby"), wagon(`, "interface": "b.json"`), compose + apart("container")}},
			[]side{{language("go"), wagon(""), compose + apart("container")}}},
		{diag.TargetFunctionCaller,
			[]side{{language("java"), wagon(""), aws + apart("function")}},
			[]side{{language("java"), wagon(""), aws + apart("function") + `, "entries": {"worker": "container"}`}, {language("rust"), wagon(""), aws + apart("function")}}},
		{diag.TargetCallerNoSDK,
			[]side{{language("ruby"), wagon(`, "interface": "b.json"`), compose + apart("container")}},
			[]side{{language("go"), wagon(""), compose + apart("container")}}},
		{diag.TargetLocalEngine,
			[]side{{"", resources(`"db": {"type": "db.sql", "composition": "oss-local"}`), aws}, {"", resources(`"db": {"type": "db.sql"}`), strings.Replace(aws, `, "default_composition": "cloud-managed"`, "", 1)}},
			[]side{{"", resources(`"db": {"type": "db.sql"}`), aws}, {"", resources(`"db": {"type": "db.sql"}`), compose}}},
		{diag.TargetNoEntry, []side{{"", "", aws + `, "entries": {}`}}, []side{{"", "", aws}}},
		{diag.TargetSelectorConflict,
			[]side{
				{`, "uses": ["a", "b"]`, resources(`"a": {"type": "queue"}, "b": {"type": "queue", "composition": "cloud-managed"}`), compose},
				{`, "uses": ["a", "b"]`, resources(`"a": {"type": "bucket"}, "b": {"type": "bucket", "composition": "cloud-managed"}`), compose},
			},
			[]side{{`, "uses": ["a", "b"]`, resources(`"a": {"type": "queue"}, "b": {"type": "queue"}`), compose}, {`, "uses": ["a", "b"]`, resources(`"a": {"type": "queue"}, "b": {"type": "bucket", "composition": "cloud-managed"}`), compose}}},
		{diag.TargetResourceProperty,
			[]side{
				{"", resources(`"db": {"type": "db.sql", "version": "16"}`), compose}, {"", resources(`"db": {"type": "db.sql", "extensions": ["vector"]}`), compose},
				{"", resources(`"jobs": {"type": "queue", "retention": "1h"}`), compose}, {"", resources(`"jobs": {"type": "queue", "max_message_bytes": 9}`), compose},
				{"", resources(`"files": {"type": "bucket", "public_read": true}`), compose}, {"", resources(`"db": {"type": "db.sql", "variant": "mysql"}`), compose},
				{"", resources(`"db": {"type": "db.sql"}`), compose + `, "composition": {"db": {"variant": "mysql"}}`},
			},
			[]side{
				{"", resources(`"db": {"type": "db.sql", "extensions": []}`), compose}, {"", resources(`"files": {"type": "bucket", "public_read": false}`), compose},
				{"", resources(`"db": {"type": "db.sql", "variant": "mysql"}`), compose + `, "composition": {"db": {"variant": "postgres"}}`},
			}},
		{diag.TargetStateBackend,
			[]side{{"", "", strings.Replace(aws, `"backend": {"bucket": "state", "lock_table": "locks"}, `, "", 1)}, {`, "uses": ["jobs"]`, resources(`"jobs": {"type": "queue"}`), passing}},
			[]side{{"", "", aws}, {"", "", compose}, {`, "uses": ["jobs"]`, resources(`"jobs": {"type": "queue"}`), passing + `, "backend": {"bucket": "state", "lock_table": "locks"}`}}},
	}
	told := refusedWhen()
	for _, c := range cases {
		if _, ok := told[c.code]; !ok {
			t.Errorf("%s is not told, or is here twice", c.code)
		}
		delete(told, c.code)
		for i, s := range c.refused {
			if r := checked(t, s.api, s.rest, s.target); !has(r, c.code) {
				t.Errorf("%s, refused %d: got %v", c.code, i, r.Diagnostics)
			}
		}
		for i, s := range c.taken {
			if r := checked(t, s.api, s.rest, s.target); has(r, c.code) {
				t.Errorf("%s, taken %d: got %v", c.code, i, r.Diagnostics)
			}
		}
	}
	for code := range told {
		t.Errorf("%s has no case", code)
	}
}

func TestWhatATargetHasToState(t *testing.T) {
	queue, uses := resources(`"jobs": {"type": "queue"}`), `, "uses": ["jobs"]`
	without := func(target, part string) string { return strings.Replace(target, part, "", 1) }
	const region, backend = `, "region": "eu-west-1"`, `, "backend": {"bucket": "state", "lock_table": "locks"}`
	for name, c := range map[string]struct {
		target          string
		region, backend bool // whether an error asks for it
	}{
		"aws":                               {without(without(aws, region), backend), true, true},
		"aws with both":                     {aws, false, false},
		"compose with passthrough":          {without(passing, region), true, true},
		"compose with passthrough and both": {passing + backend, false, false},
		"compose with a backend":            {compose + backend, true, false},
		"compose with neither":              {compose, false, false},
	} {
		r := checked(t, uses, queue, c.target)
		if got := has(r, diag.TargetStateBackend); got != c.backend {
			t.Errorf("%s: a backend is asked for: %t; %v", name, got, r.Diagnostics)
		}
		asks := slices.ContainsFunc(r.Diagnostics, func(d diag.Diagnostic) bool {
			return d.Severity == diag.SeverityError && strings.Contains(d.Code, "region")
		})
		if asks != c.region {
			t.Errorf("%s: a region is asked for: %t; %v", name, asks, r.Diagnostics)
		}
	}
}

// resolved returns the settings of the entry "api" and the resources by name.
func resolved(t *testing.T, name, api, rest, target string) (map[string]resolve.Source, map[string]resolve.UnitResource) {
	t.Helper()
	r := checked(t, api, rest, target)
	all, ok := r.Sole()
	if !ok {
		t.Fatalf("%s: no result: %v", name, r.Diagnostics)
	}
	settings, provided := map[string]resolve.Source{}, map[string]resolve.UnitResource{}
	for _, u := range all.Units {
		for _, s := range u.Settings {
			if u.Name == "api" {
				settings[s.Name] = s.From
			}
		}
	}
	for _, one := range all.Resources {
		provided[one.Name] = one
	}
	return settings, provided
}

func TestWhichPlaceStatesAResource(t *testing.T) {
	for _, c := range []struct{ resource, target, composition, variant string }{
		{``, ``, "oss-local", "redis-streams"},
		{``, `, "default_composition": "cloud-managed"`, "cloud-managed", ""},
		{`, "composition": "oss-local"`, `, "default_composition": "cloud-managed"`, "oss-local", "redis-streams"},
		{`, "composition": "oss-local"`, `, "composition": {"jobs": "cloud-managed"}`, "cloud-managed", ""},
		{`, "composition": "cloud-managed"`, `, "composition": {"jobs": {"mode": "oss-local"}}`, "oss-local", "redis-streams"},
		{`, "variant": "rabbitmq"`, ``, "oss-local", "rabbitmq"},
		{`, "variant": "rabbitmq"`, `, "composition": {"jobs": {"mode": "oss-local"}}`, "oss-local", "rabbitmq"},
		{`, "composition": "oss-local", "variant": "rabbitmq"`, `, "default_composition": "cloud-managed", "composition": {"jobs": {"variant": "redis-streams"}}`, "oss-local", "redis-streams"},
	} {
		name := c.resource + " on " + c.target
		_, provided := resolved(t, name, "", resources(`"jobs": {"type": "queue"`+c.resource+`}`), compose+c.target)
		got := provided["jobs"]
		if string(got.Composition) != c.composition || c.variant != "" && got.Variant != c.variant {
			t.Errorf("%s: got %s, %s", name, got.Composition, got.Variant)
		}
	}
}

func TestWhichRegionAProcessGets(t *testing.T) {
	const files, both = `"files": {"type": "bucket"}`, `"files": {"type": "bucket"}, "jobs": {"type": "queue", "composition": "cloud-managed"}`
	const usesFiles, usesBoth = `, "uses": ["files"]`, `, "uses": ["files", "jobs"]`
	for name, c := range map[string]struct{ api, list, target, region string }{
		"aws":                            {usesFiles, files, aws, "eu-west-1"},
		"passthrough":                    {usesFiles, files, passing + `, "backend": {"bucket": "state", "lock_table": "locks"}`, "eu-west-1"},
		"a managed bucket":               {usesFiles, files, compose + `, "default_composition": "cloud-managed"`, ""},
		"a local bucket":                 {usesFiles, files, compose, resolve.ReferenceEngineRegion},
		"a local bucket, and a region":   {usesBoth, both, compose + `, "region": "eu-west-1"`, "eu-west-1"},
		"a local bucket, with no region": {usesBoth, both, compose, "caller"},
		"nothing":                        {"", files, compose, ""},
	} {
		settings, _ := resolved(t, name, c.api, resources(c.list), c.target)
		from, ok := settings["AWS_REGION"]
		got := ""
		if from.Literal != nil {
			got = *from.Literal
		} else if from.Caller {
			got = "caller"
		}
		if got != c.region || ok != (c.region != "") {
			t.Errorf("%s: got %q, want %q", name, got, c.region)
		}
	}
}

func TestWhichWagonsAProcessIsTold(t *testing.T) {
	for name, c := range map[string]struct {
		rest, target string
		want         *resolve.Peer
	}{
		"in the process":  {wagon(""), compose, &resolve.Peer{Mode: "inproc"}},
		"in a container":  {wagon(""), compose + `, "seams": {"Billing": "container"}`, &resolve.Peer{Mode: "http", Address: "billing"}},
		"as a function":   {wagon(""), aws + `, "seams": {"Billing": "function"}`, &resolve.Peer{Mode: "function", Address: "billing"}},
		"called by all":   {`, "seams": {"Billing": {"provider": "worker"}}`, compose, &resolve.Peer{Mode: "inproc"}},
		"called by other": {`, "seams": {"Billing": {"provider": "worker", "callers": ["worker"]}}`, compose, nil},
	} {
		settings, _ := resolved(t, name, "", c.rest, c.target)
		from, ok := settings[resolve.ReferencePeersSetting]
		if c.want == nil {
			if ok {
				t.Errorf("%s: got %v", name, from)
			}
			continue
		}
		if got := from.Peers["Billing"]; got != *c.want {
			t.Errorf("%s: got %+v, want %+v", name, got, *c.want)
		}
	}
}
