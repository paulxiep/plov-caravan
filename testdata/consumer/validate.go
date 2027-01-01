package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"

	"github.com/paulxiep/caravan"
	"github.com/paulxiep/caravan/definition"
)

// written has four faults: a use that names nothing, two keys that the resource does not take,
// and a key of a secret that cannot act. The name of the resource has an anchor, so it may not be
// shown, and a pointer ends above it. What is below a secret is never shown.
const written = `caravan: "0.1"
name: shop
entries:
  api: { uses: [nothing] }
  web: {}
resources:
  &k db : { type: db.sql, retention: 4d, max_message_bytes: 3 }
secrets:
  stripe: { from: env, id: hunter2 }
targets:
  local: { runtime: docker-compose }
`

const services = "services: { api: { image: example }, web: { image: example } }\n"

// built returns the value of written, made in Go.
func built() *definition.Definition {
	return &definition.Definition{
		Caravan: definition.Version01,
		Name:    "shop",
		Entries: map[string]definition.Entry{"api": {Uses: []definition.Use{{ID: "nothing"}}}, "web": {}},
		Resources: map[string]definition.Resource{
			"db": {Type: definition.ResourceSQL, Retention: new("4d"), MaxMessageBytes: new(3)},
		},
		Secrets: map[string]definition.Secret{"stripe": {From: new(definition.SecretFromEnv), ID: new("hunter2")}},
		Targets: map[string]definition.Target{"local": {Runtime: definition.RuntimeDockerCompose}},
	}
}

const (
	reference = "definition.unknown-reference"
	notForIt  = "definition.key-not-for-type"
	noEffect  = "definition.key-without-effect"
)

var failed bool

// expect requires that two values are equal.
func expect(what string, got, want any) {
	if !reflect.DeepEqual(got, want) {
		failed = true
		fmt.Fprintf(os.Stderr, "%s: got\n  %+v\nwant\n  %+v\n", what, got, want)
	}
}

// judge validates a definition, requires that there is no error beside it, and that the two
// forms of the diagnostics say what their fields say.
func judge(what string, d *definition.Definition) caravan.Diagnostics {
	found, err := caravan.Validate(context.Background(), caravan.Inputs{
		Definition: d, Compose: &caravan.Document{Name: "compose.yaml", Bytes: []byte(services)},
	})
	expect(what+": the error", err, nil)
	sameForms(what, found)
	return found
}

// sameForms compares the text and the JSON of diagnostics with their fields.
func sameForms(what string, found caravan.Diagnostics) {
	var text strings.Builder
	want := []map[string]any{}
	for _, d := range found {
		member := map[string]any{"code": d.Code, "message": d.Message, "severity": d.Severity.String()}
		for key, value := range map[string]string{"pointer": d.Pointer, "file": d.File, "hint": d.Hint} {
			if value != "" {
				member[key] = value
			}
		}
		if d.File != "" {
			member["line"], member["column"] = float64(d.Line), float64(d.Column)
			fmt.Fprintf(&text, "%s:%d:%d: ", d.File, d.Line, d.Column)
		}
		want = append(want, member)
		fmt.Fprintf(&text, "%s: %s [%s]\n  hint: %s\n", d.Severity, d.Message, d.Code, d.Hint)
	}
	expect(what+": the text", found.Text(), text.String())
	data, err := found.AppendJSON(nil)
	expect(what+": the error of the JSON", err, nil)
	got := []map[string]any{}
	expect(what+": the error of reading the JSON", json.Unmarshal(data, &got), nil)
	expect(what+": the JSON", got, want)
}

// of returns one thing of each diagnostic that has a code, in a fixed order.
func of(found caravan.Diagnostics, code string, what func(caravan.Diagnostic) string) []string {
	out := []string{}
	for _, d := range found {
		if d.Code == code {
			out = append(out, what(d))
		}
	}
	slices.Sort(out)
	return out
}

func pointer(d caravan.Diagnostic) string { return d.Pointer }
func message(d caravan.Diagnostic) string { return d.Message }
func place(d caravan.Diagnostic) string   { return fmt.Sprintf("%s:%d:%d", d.File, d.Line, d.Column) }

// judged is what does not depend on what may be shown: how often each code is there, and whether
// the definition can be used.
type judged struct {
	codes  map[string]int
	errors bool
}

func verdict(found caravan.Diagnostics) judged {
	j := judged{map[string]int{}, found.HasErrors()}
	for _, d := range found {
		j.codes[d.Code]++
	}
	return j
}

// shows says whether any of the texts, in quotes or as a part of a pointer, is in what is said.
func shows(found caravan.Diagnostics, texts ...string) bool {
	data, _ := found.AppendJSON(nil)
	said := strings.ReplaceAll(string(data), `\"`, `"`) + found.Text()
	return slices.ContainsFunc(texts, func(text string) bool {
		return strings.Contains(said, `"`+text+`"`) || strings.Contains(said, "/"+text)
	})
}

func validate() {
	loaded, found := caravan.LoadDefinition(caravan.Document{Name: "caravan.yaml", Bytes: []byte(written)})
	if loaded == nil || len(found) > 0 {
		fmt.Fprint(os.Stderr, "the definition does not load:\n", found.Text())
		os.Exit(1)
	}
	made := built()
	first, err := json.Marshal(loaded)
	expect("writing the loaded value", err, nil)
	second, err := json.Marshal(made)
	expect("writing the built value", err, nil)
	expect("the two values", string(second), string(first))

	fromText, fromGo := judge("loaded", loaded), judge("built", made)
	expect("loaded", verdict(fromText), judged{map[string]int{reference: 1, notForIt: 2, noEffect: 1}, true})
	expect("built", verdict(fromGo), verdict(fromText))

	// The pointers, where the same may be shown of both, and where the anchor keeps the name back.
	for code, want := range map[string]string{reference: "/entries/api/uses/0", noEffect: "/secrets/stripe/id"} {
		expect("loaded, the pointer", of(fromText, code, pointer), []string{want})
		expect("built, the pointer", of(fromGo, code, pointer), []string{want})
		expect("built, the message", of(fromGo, code, message), of(fromText, code, message))
	}
	expect("loaded, two findings below a shared key", of(fromText, notForIt, pointer), []string{"/resources", "/resources"})
	expect("built, the same two", of(fromGo, notForIt, pointer), []string{"/resources/db/max_message_bytes", "/resources/db/retention"})
	expect("loaded, the shared key is shown", shows(fromText, "db"), false)
	expect("built, the same key is shown", shows(fromGo, "db"), true)
	expect("a text below a secret is shown", strings.Contains(fromText.Text()+fromGo.Text(), "hunter2") || shows(fromText, "hunter2") || shows(fromGo, "hunter2"), false)

	// The positions: those of the file, and none.
	expect("loaded, the use", of(fromText, reference, place), []string{"caravan.yaml:4:17"})
	expect("loaded, the two keys", of(fromText, notForIt, place), []string{"caravan.yaml:7:27", "caravan.yaml:7:42"})
	expect("loaded, the key of the secret", of(fromText, noEffect, place), []string{"caravan.yaml:9:24"})
	none := func(what string, found caravan.Diagnostics) {
		for _, d := range found {
			expect(what+": the place of "+d.Code, place(d), ":0:0")
		}
	}
	none("built", fromGo)

	// Changed since, the value is judged as it is, and nothing of the file is said of it.
	loaded.Name = "market"
	changed := judge("changed", loaded)
	expect("changed", verdict(changed), verdict(fromText))
	none("changed", changed)
	expect("changed, a written text is shown", shows(changed, "market", "nothing", "api", "db", "stripe", "hunter2"), false)
	expect("changed, the use", of(changed, reference, pointer), []string{"/entries"})
	expect("changed, the two keys", of(changed, notForIt, pointer), []string{"/resources", "/resources"})
	expect("changed, the key of the secret", of(changed, noEffect, pointer), []string{"/secrets"})
	loaded.Name = "shop"
	expect("changed back", judge("changed back", loaded), fromText)

	// Without its faults nothing is said of it, whichever way it was made.
	for what, d := range map[string]*definition.Definition{"loaded": loaded, "built": made} {
		entries, resources, secrets := d.Entries, d.Resources, d.Secrets
		d.Entries = map[string]definition.Entry{"api": {Uses: []definition.Use{{ID: "db"}}}, "web": {}}
		d.Resources = map[string]definition.Resource{"db": {Type: definition.ResourceSQL}}
		d.Secrets = nil
		expect(what+", corrected", len(judge(what+", corrected", d)), 0)

		// A wrong structure is refused alike.
		d.Targets["local"] = definition.Target{Runtime: "podman"}
		expect(what+", a wrong structure", verdict(judge(what+", a wrong structure", d)), judged{map[string]int{"definition.invalid-value": 1}, true})
		d.Targets["local"] = definition.Target{Runtime: definition.RuntimeDockerCompose}
		d.Entries, d.Resources, d.Secrets = entries, resources, secrets
	}
	expect("loaded, as it was", judge("loaded, as it was", loaded), fromText)
	expect("built, as it was", judge("built, as it was", made), fromGo)

	refusedKeys()
	noResult(made)
	if failed {
		os.Exit(1)
	}
	fmt.Println("a loaded definition and one built in Go are judged alike")
}

// refusedKeys loads texts with keys that the format does not have. Such a key is not shown below a
// secret, nor where it has an anchor, and two of them in one place stay two findings.
func refusedKeys() {
	const head = "caravan: \"0.1\"\nname: shop\nentries: { api: {} }\ntargets: { local: { runtime: docker-compose } }\n"
	for what, c := range map[string]struct {
		text             string
		pointers, places []string
	}{
		"two keys below a secret": {"secrets: { stripe: { hunter2: 1, hunter3: 2 } }\n",
			[]string{"/secrets/stripe", "/secrets/stripe"}, []string{"caravan.yaml:5:22", "caravan.yaml:5:34"}},
		"a key with an anchor": {"resources: { db: { type: kv, &k hunter2 : 1 } }\n",
			[]string{"/resources/db"}, []string{"caravan.yaml:5:30"}},
	} {
		d, found := caravan.LoadDefinition(caravan.Document{Name: "caravan.yaml", Bytes: []byte(head + c.text)})
		expect(what+": a definition", d != nil, false)
		sameForms(what, found)
		expect(what, verdict(found), judged{map[string]int{"definition.unknown-key": len(c.pointers)}, true})
		expect(what+": the pointers", of(found, "definition.unknown-key", pointer), c.pointers)
		expect(what+": the places", of(found, "definition.unknown-key", place), c.places)
		expect(what+": a key is shown", strings.Contains(fmt.Sprintf("%+v", found), "hunter"), false)
	}
}

// noResult has the two cases in which there is an error, and no diagnostics beside it.
func noResult(d *definition.Definition) {
	found, err := caravan.Validate(context.Background(), caravan.Inputs{})
	var refused *caravan.Error
	if !errors.As(err, &refused) {
		expect("no definition: the error", err, &caravan.Error{})
		return
	}
	expect("no definition: the diagnostics", found == nil, true)
	expect("no definition: the kind", refused.Kind, caravan.ErrInvalid)
	expect("no definition: the operation", refused.Op, "validate")
	expect("no definition: the reason", verdict(refused.Diagnostics), judged{map[string]int{"definition.input-invalid": 1}, true})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	found, err = caravan.Validate(ctx, caravan.Inputs{Definition: d})
	expect("an ended context: the diagnostics", found == nil, true)
	expect("an ended context: the error", errors.Is(err, context.Canceled), true)
}
