package main

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/resolve"
)

const reversibleProject = "../../internal/resolve/testdata/results/reversible"

// specIn runs spec, which must succeed and say nothing besides the result.
func specIn(t *testing.T, config string, args ...string) string {
	t.Helper()
	got := called(runSpec, append([]string{"--config", config}, args...)...)
	if got.code != 0 || got.stderr != "" || got.stdout == "" {
		t.Fatalf("%s: got %+v", config, got)
	}
	return got.stdout
}

// secretFaults says of each setting in a result that is marked as a secret whether a value or
// a literal stands beside it, and counts the settings of both kinds.
func secretFaults(t *testing.T, text string) (faults []string, secret, open int) {
	t.Helper()
	var out struct {
		Units []struct {
			Name     string
			Settings []map[string]any
		}
	}
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatal(err)
	}
	for _, u := range out.Units {
		for _, s := range u.Settings {
			from, _ := s["from"].(map[string]any)
			hidden, marked := s["secret"].(bool)
			_, value := s["value"]
			_, literal := from["literal"]
			if !marked || len(from) != 1 || hidden && (value || literal) {
				faults = append(faults, u.Name+" "+s["name"].(string))
			}
			if hidden {
				secret++
			} else {
				open++
			}
		}
	}
	return faults, secret, open
}

// TestSpecOfARealDefinition compares the output with one that was written by hand: the
// settings from schema/settings.json, and the rest from the definition.
func TestSpecOfARealDefinition(t *testing.T) {
	got := specIn(t, filepath.Join(migratedProject, "invoice-parse-bootstrap.yaml"), "--target", "dev-inproc")
	if want := pinned(t, "spec", "invoice-parse.dev-inproc.json"); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	faults, secret, open := secretFaults(t, got)
	if len(faults) > 0 || secret != 4 || open != 11 {
		t.Errorf("%d secret and %d other settings, and wrong are %q", secret, open, faults)
	}

	// The check of each setting finds a value and a literal beside a secret.
	var tree map[string]any
	if err := json.Unmarshal([]byte(got), &tree); err != nil {
		t.Fatal(err)
	}
	settings := tree["units"].([]any)[0].(map[string]any)["settings"].([]any)
	settings[2].(map[string]any)["value"] = "minioadmin"
	settings[8].(map[string]any)["from"] = map[string]any{"literal": "caravan"}
	changed, err := json.Marshal(tree)
	if err != nil {
		t.Fatal(err)
	}
	if faults, _, _ := secretFaults(t, string(changed)); !slices.Equal(faults, []string{"processing AWS_SECRET_ACCESS_KEY", "processing DATABASE_PASSWORD"}) {
		t.Errorf("the changed settings are found as %q", faults)
	}
}

// TestSpecOfEveryKindOfSecret: on each kind of target, with every type of resource that has a
// secret detail, no secret setting has more than its source.
func TestSpecOfEveryKindOfSecret(t *testing.T) {
	config := projectIn(t, `caravan: "0.1"
name: shop
entries:
  web: {path: ., language: go, uses: [jobs, files, orders, sessions]}
resources:
  jobs: {type: queue}
  files: {type: bucket}
  orders: {type: db.sql}
  sessions: {type: cache}
targets:
  plain: {runtime: docker-compose}
  supplied: {runtime: docker-compose, default_composition: cloud-managed}
  hybrid: {runtime: docker-compose, region: eu-west-1, creds_passthrough: true, default_composition: cloud-managed, backend: {bucket: state, lock_table: locks}}
`, composeOfShop)
	for target, want := range map[string]int{
		"plain":    5, // the access key, two of the database, the queue and the cache
		"supplied": 3, // there the queue has no password in its address, and the caller has the key
		"hybrid":   3,
	} {
		text := specIn(t, config, "--target", target)
		if faults, secret, _ := secretFaults(t, text); len(faults) > 0 || secret != want {
			t.Errorf("%s: %d secret settings, want %d, and wrong are %q\n%s", target, secret, want, faults, text)
		}
		for _, constant := range []string{"postgresql://", "redis://", ":caravan@", "guest"} {
			if strings.Contains(text, constant) {
				t.Errorf("%s: %q is printed", target, constant)
			}
		}
	}
}

// TestSpecOfADeliveredSecret: a secret is shown by its id and its source, and by who reads it.
func TestSpecOfADeliveredSecret(t *testing.T) {
	text := specIn(t, projectIn(t, `caravan: "0.1"
name: shop
entries:
  web: {path: ., language: go, uses: [partner]}
secrets:
  partner: {from: env, name: PARTNER_TOKEN}
targets:
  cloud: {runtime: aws, region: eu-west-1, default_composition: cloud-managed, backend: {bucket: state, lock_table: locks}}
`, composeOfShop))
	for _, want := range []string{`
          "name": "PARTNER_TOKEN",
          "secret": true,
          "from": {
            "secret": "partner"
          }
        }
`, `
      "name": "partner",
      "from": "env",
      "readers": [
        "web"
      ]
`} {
		if strings.Count(text, want) != 1 {
			t.Errorf("there is not one\n%s\nin\n%s", want, text)
		}
	}
}

// reversible writes one step of the example as a project, from a file or a text.
func reversible(t *testing.T, definition string) (config string) {
	t.Helper()
	config = projectIn(t, definition, string(contentOf(t, reversibleProject, "compose.yaml")))
	write(t, filepath.Dir(config), "app/Cargo.toml", "[package]\n")
	return config
}

const reversibleAsJSON = `{"caravan": "0.1", "name": "shop", "entries": {"web": {"path": "app", "uses": ["jobs"]}},
 "seams": {"Billing": {"provider": "web"}}, "resources": {"jobs": {"type": "queue", "variant": "ENGINE"}},
 "targets": {"local": {"runtime": "docker-compose", "seams": {"Billing": "PLACEMENT"}}}}`

// TestReversibleAtTheCommand: a wagon placed apart, and another engine for a queue, each change
// what follows from them and nothing else. The way back gives the same bytes, and so does the
// same definition in JSON.
func TestReversibleAtTheCommand(t *testing.T) {
	step := func(name, placement, engine string) string {
		t.Helper()
		got := specIn(t, reversible(t, string(contentOf(t, reversibleProject, name+".yaml"))))
		asJSON := strings.NewReplacer("PLACEMENT", placement, "ENGINE", engine).Replace(reversibleAsJSON)
		if other := specIn(t, reversible(t, asJSON)); other != got {
			t.Errorf("%s: in JSON it gives\n%s\nand in YAML\n%s", name, other, got)
		}
		return got
	}
	once := func(text, from, to string) string {
		t.Helper()
		if strings.Count(text, from) != 1 {
			t.Fatalf("%q stands %d times in\n%s", from, strings.Count(text, from), text)
		}
		return strings.Replace(text, from, to, 1)
	}
	inproc := step("inproc", "inproc", "redis-streams")
	container := step("container", "container", "redis-streams")
	back := step("inproc", "inproc", "redis-streams")
	rabbit := step("rabbitmq", "inproc", "rabbitmq")
	if back != inproc {
		t.Errorf("on the way back it gives\n%s\nand before\n%s", back, inproc)
	}

	want := once(inproc, `"literal": "redis-streams"`, `"literal": "rabbitmq"`)
	want = once(want, `"variant": "redis-streams"`, `"variant": "rabbitmq"`)
	if rabbit != want {
		t.Errorf("with the other engine it gives\n%s\nwant\n%s", rabbit, want)
	}
	// The address changes too. It is secret, and what is shown is its source, which stays.
	const address = `          "name": "QUEUE_URL",
          "secret": true,
          "from": {
            "output": "jobs.url"
          }
        }
`
	if !strings.Contains(inproc, address) || !strings.Contains(rabbit, address) || strings.Contains(inproc+rabbit, "://") {
		t.Errorf("the address is not shown by its source alone:\n%s", rabbit)
	}

	// Placed apart, the caller reaches the wagon by http, and a unit serves it with the
	// settings of its provider.
	const here, apart = `              "Billing": {
                "mode": "inproc"
              }
`, `              "Billing": {
                "mode": "http",
                "address": "billing"
              }
`
	web := once(inproc, here, apart)
	web = once(web, `"placement": "inproc"`, `"placement": "container"`)
	const opened, closed = "  \"units\": [\n", "\n  ],\n  \"resources\""
	start, end := strings.Index(web, opened)+len(opened), strings.Index(web, closed)
	serving := once(web[start:end], `      "name": "web",
      "kind": "entry",
`, `      "name": "billing",
      "kind": "serving-side",
      "seam": "Billing",
`)
	serving = once(serving, `"role": ""`, `"role": "serve:Billing"`)
	if want := web[:end] + ",\n" + serving + web[end:]; container != want {
		t.Errorf("placed apart it gives\n%s\nwant\n%s", container, want)
	}
}

// TestSpecWithFindings: with an error nothing is printed but the findings. With a warning the
// result is printed as well.
func TestSpecWithFindings(t *testing.T) {
	clean := strings.Replace(warnedShop, "kotlin", "go", 1)
	quiet := specIn(t, projectIn(t, clean, composeOfShop))
	warned := projectIn(t, warnedShop, composeOfShop)
	found := judgedBy(t, warned)
	if len(found) != 1 {
		t.Fatalf("got %+v\nwant one warning", found)
	}
	// The language is no part of a result.
	if got := called(runSpec, "--config", warned); got != (result{stdout: quiet, stderr: found[0].text()}) {
		t.Errorf("with a warning: got %+v\nwant %s and the warning", got, quiet)
	}
	failed := projectIn(t, failedShop, composeOfShop)
	found = judgedBy(t, failed)
	if got := called(runSpec, "--config", failed); len(found) != 1 || got != (result{stderr: found[0].text(), code: 1}) {
		t.Errorf("with an error: got %+v\nwant only %+v", got, found)
	}
}

// TestSpecSelectsOneTarget: the one named, or else the only one, or else the default one. What
// is wrong on another target is not asked.
func TestSpecSelectsOneTarget(t *testing.T) {
	const two = `caravan: "0.1"
name: shop
entries:
  web: {path: ., language: go}
  ghost: {path: ., language: go}
targets:
  broken: {runtime: docker-compose}
  local: {runtime: docker-compose, entries: {web: container}}
`
	targetOf := func(text string) string {
		t.Helper()
		var out struct{ Target struct{ Name string } }
		if err := json.Unmarshal([]byte(text), &out); err != nil {
			t.Fatal(err)
		}
		return out.Target.Name
	}
	several, chosen := projectIn(t, two, composeOfShop), projectIn(t, two+"default_target: local\n", composeOfShop)
	for _, text := range []string{
		specIn(t, projectIn(t, shop, composeOfShop)), specIn(t, several, "--target", "local"), specIn(t, chosen),
	} {
		if got := targetOf(text); got != "local" {
			t.Errorf("the target is %q", got)
		}
	}
	for _, c := range []struct {
		config, target, code string
	}{
		{several, "", "definition.target-required"},
		{several, "cloud", "definition.unknown-target"},
		{chosen, "broken", "compose.service-missing"},
	} {
		args := []string{"--config", c.config}
		if c.target != "" {
			args = append(args, "--target", c.target)
		}
		got := called(runSpec, args...)
		if got.code != 1 || got.stdout != "" || strings.Count(got.stderr, "error: ") != 1 || !strings.Contains(got.stderr, "["+c.code+"]\n") {
			t.Errorf("target %q: got %+v\nwant %s alone", c.target, got, c.code)
		}
	}
}

// ofPackage lists the types that a type is made of and that a package, or one below the path
// given, declares.
func ofPackage(typ reflect.Type, path string, seen map[reflect.Type]bool) []string {
	if seen[typ] {
		return nil
	}
	seen[typ] = true
	var out []string
	if strings.Contains(typ.PkgPath()+"/", path+"/") {
		out = append(out, typ.String())
	}
	switch typ.Kind() {
	case reflect.Struct:
		for i := range typ.NumField() {
			out = append(out, ofPackage(typ.Field(i).Type, path, seen)...)
		}
	case reflect.Map:
		out = append(append(out, ofPackage(typ.Key(), path, seen)...), ofPackage(typ.Elem(), path, seen)...)
	case reflect.Slice, reflect.Array, reflect.Pointer:
		out = append(out, ofPackage(typ.Elem(), path, seen)...)
	case reflect.Interface, reflect.Func, reflect.Chan:
		out = append(out, "what "+typ.String()+" can hold")
	}
	return out
}

// TestSpecPrintsItsOwnTypes: no type of the internal result is among those that the encoder
// meets, nor one that could hold any, so a member that the result gains is not printed until
// it is named.
func TestSpecPrintsItsOwnTypes(t *testing.T) {
	const internal = "caravan/internal"
	if held := ofPackage(reflect.TypeFor[spec](), internal, map[reflect.Type]bool{}); len(held) > 0 {
		t.Errorf("what is printed holds %q", held)
	}
	// The look at the types finds one that is held deep inside.
	type holder struct{ Units []map[string]*resolve.Setting }
	if held := ofPackage(reflect.TypeFor[holder](), internal, map[reflect.Type]bool{}); !slices.Contains(held, "resolve.Setting") {
		t.Errorf("the control finds %q", held)
	}
}

// TestSecretStopsBeforeTheEncoder: a secret setting gives up no value, and even one that had a
// literal source is printed without it.
func TestSecretStopsBeforeTheEncoder(t *testing.T) {
	seen, err := examine(context.Background(), filepath.Join(migratedProject, "invoice-parse-bootstrap.yaml"), resolve.OneTarget("dev-inproc"))
	if err != nil {
		t.Fatal(err)
	}
	target, ok := seen.result.Sole()
	if !ok {
		t.Fatalf("no result: %s", seen.found.Text())
	}
	secret, shown := 0, 0
	for _, u := range target.Units {
		for _, s := range u.Settings {
			value, ok := s.Shown()
			out := settingOf(s)
			switch {
			case !s.Secret && ok:
				shown++
			case s.Secret:
				secret++
				if ok || value != "" || out.Value != nil || out.From.Literal != nil {
					t.Errorf("%s: shown %q, %t; printed %+v", s.Name, value, ok, out)
				}
			}
		}
	}
	if secret != 4 || shown != 10 {
		t.Errorf("%d secret settings, and %d whose value is shown", secret, shown)
	}

	text := marker
	odd := resolve.Setting{Name: "TOKEN", Secret: true, From: resolve.Source{Literal: &text}}
	if value, ok := odd.Shown(); ok || value != "" {
		t.Errorf("shown %q", value)
	}
	printedOdd, err := json.Marshal(specOf("shop", resolve.Resolved{Units: []resolve.Unit{{Name: "web", Settings: []resolve.Setting{odd}}}}))
	if err != nil || bytes.Contains(printedOdd, []byte(marker)) || !bytes.Contains(printedOdd, []byte("TOKEN")) {
		t.Errorf("printed %s, %v", printedOdd, err)
	}
}
