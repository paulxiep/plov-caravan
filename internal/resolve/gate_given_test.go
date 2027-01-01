package resolve

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
)

// The kinds of targets that the tests of results use, as the inside of a map.
const (
	onPlain   = "runtime: docker-compose"
	onStated  = onPlain + ", region: eu-west-1"
	onHybrid  = onStated + ", creds_passthrough: true, backend: {bucket: state, lock_table: locks}"
	onAWS     = "runtime: aws, region: eu-west-1, backend: {bucket: state, lock_table: locks}"
	onManaged = ", default_composition: cloud-managed"
)

// onOne writes the one target t.
func onOne(target string) string { return "targets: {t: {" + target + "}}\n" }

// givenBy checks every target of a definition, with a compose file that has a service
// for each entry.
func givenBy(t *testing.T, text string) Result {
	t.Helper()
	return every(t, loaded(t, head+text))
}

// gateBuilt returns the result that was built for a target, whether or not it can be used.
func gateBuilt(t *testing.T, r Result, target string) Resolved {
	t.Helper()
	built := r.built[target]
	if built == nil {
		t.Fatalf("no result is built for %s: it lacks %q, and the findings are %q", target, givenLacks(r, target), told(r.Findings))
	}
	return *built
}

// gateUnit returns the unit of a name, which must be there once.
func gateUnit(t *testing.T, r Resolved, name string) Unit {
	t.Helper()
	var found []Unit
	for _, u := range r.Units {
		if u.Name == name {
			found = append(found, u)
		}
	}
	if len(found) != 1 {
		t.Fatalf("%d units are named %s", len(found), name)
	}
	return found[0]
}

var lackNames = map[lackKind]string{
	lacksLocalEngine: "no local engine",
	lacksType:        "no such type",
	lacksEngine:      "no such engine",
	lacksOneSelector: "two selector values",
	lacksServingUnit: "no unit serves it",
}

// givenLacks writes what a target lacks, as "kind id: what".
func givenLacks(r Result, target string) []string {
	var out []string
	for _, l := range r.lacks[target] {
		out = append(out, fmt.Sprintf("%s %s: %s", l.about.Kind, l.about.ID, lackNames[l.what]))
	}
	slices.Sort(out)
	return out
}

// givenSource writes a source, and more than one word where more than one member is set.
func givenSource(s Source) string {
	var out []string
	if s.Output != "" {
		out = append(out, "output "+s.Output)
	}
	if s.Literal != nil {
		out = append(out, "literal "+*s.Literal)
	}
	if s.Peers != nil {
		peers := "peers"
		for _, wagon := range slices.Sorted(maps.Keys(s.Peers)) {
			p := s.Peers[wagon]
			peers += " " + wagon + ":" + p.Mode
			if p.Address != "" {
				peers += "@" + p.Address
			}
		}
		out = append(out, peers)
	}
	if s.Secret != "" {
		out = append(out, "secret "+s.Secret)
	}
	if s.Caller {
		out = append(out, "caller")
	}
	return strings.Join(out, " and ")
}

// gateSetting writes a setting as "NAME = source: value", with "secret" behind the name
// of a secret one. The value is left out where there is none, for a peer table, and where
// it only repeats a literal.
func gateSetting(s Setting) string {
	out := s.Name
	if s.Secret {
		out += " secret"
	}
	out += " = " + givenSource(s.From)
	if s.value != nil && s.From.Peers == nil && (s.From.Literal == nil || *s.From.Literal != *s.value) {
		out += ": " + *s.value
	}
	return out
}

func gateSettings(u Unit) []string {
	var out []string
	for _, s := range u.Settings {
		out = append(out, gateSetting(s))
	}
	return out
}

// givenAbout writes what a unit is, without what it gets.
func givenAbout(u Unit) string {
	code := "its own code"
	if u.CodeSet != nil {
		code = "code " + *u.CodeSet
	}
	return fmt.Sprintf("%s: %s, seam %q, %s, %s, role %q", u.Name, u.Kind, u.Seam, u.Placement, code, u.Role)
}

func gateGrants(u Unit) []string {
	var out []string
	for _, g := range u.Grants {
		out = append(out, fmt.Sprintf("%s %s", g.Resource, g.Access))
	}
	return out
}

func givenBytes(t *testing.T, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// givenWhole writes a result with what is not published of it.
func givenWhole(t *testing.T, r Resolved) string {
	t.Helper()
	out := givenBytes(t, r) + "\n"
	for _, u := range r.Units {
		for _, s := range u.Settings {
			out += fmt.Sprintf("%s: %s, constant %v, %+v\n", u.Name, gateSetting(s), s.constant, s.of)
		}
	}
	return out
}

// givenEach writes every result of a call, and what the other targets lack.
func givenEach(t *testing.T, r Result) string {
	t.Helper()
	out := ""
	for _, target := range slices.Sorted(maps.Keys(r.built)) {
		if r.built[target] != nil {
			out += target + ": " + givenWhole(t, *r.built[target])
		}
	}
	for _, target := range slices.Sorted(maps.Keys(r.lacks)) {
		if len(r.lacks[target]) > 0 {
			out += fmt.Sprintf("%s lacks %q\n", target, givenLacks(r, target))
		}
	}
	return out
}

// givenCodes counts the findings of each code on each target, as "code@target".
func givenCodes(r Result) map[string]int {
	out := map[string]int{}
	for _, f := range r.Findings {
		out[f.Code.String()+"@"+f.Target]++
	}
	return out
}
