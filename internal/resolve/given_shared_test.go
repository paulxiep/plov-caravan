package resolve

import (
	"cmp"
	"slices"
	"strings"
	"testing"
)

// What the tests of results share. Each writes what it expects as text, and nothing here
// asks the product what that should be.

const (
	// givenLocal is a compose file of one's own, with whatever stands between it and the
	// closing brackets.
	givenLocal = "targets: {local: {runtime: docker-compose}}\n"
	// givenCloud has all that a target at the cloud provider needs. More members can follow.
	givenCloud = "runtime: aws, region: eu-west-1, default_composition: cloud-managed, backend: {bucket: state, lock_table: locks}"

	givenCollision     = "settings.collision"
	givenUnknownDetail = "settings.unknown-detail"
	givenNameCollision = "definition.name-collision"
)

var givenIdentities = map[deliveredKind]string{
	ofDetail: "detail", ofSecret: "secret", ofSelector: "selector", ofPeers: "peers",
	ofTargetRegion: "target's region", ofCallerRegion: "caller's region", ofEngineRegion: "engine's region",
}

// givenSetting writes a setting as "NAME source | identity", with "*" after the name of a
// secret one: "QUEUE_URL* output jobs.url | detail jobs.url". It writes every source that is
// set, so one that has two is told from one that has one.
func givenSetting(s Setting) string {
	var b strings.Builder
	b.WriteString(s.Name)
	if s.Secret {
		b.WriteString("*")
	}
	if s.From.Output != "" {
		b.WriteString(" output " + s.From.Output)
	}
	if s.From.Literal != nil {
		b.WriteString(" literal " + *s.From.Literal)
	}
	if s.From.Secret != "" {
		b.WriteString(" secret " + s.From.Secret)
	}
	if s.From.Caller {
		b.WriteString(" caller")
	}
	if s.From.Peers != nil {
		b.WriteString(" peers")
		for _, wagon := range sortedKeys(s.From.Peers) {
			p := s.From.Peers[wagon]
			b.WriteString(" " + wagon + ":" + p.Mode)
			if p.Address != "" {
				b.WriteString("@" + p.Address)
			}
		}
	}
	b.WriteString(" | " + givenIdentities[s.of.kind])
	if s.of.id != "" {
		b.WriteString(" " + s.of.id)
	}
	switch {
	case s.of.detail != "" && s.of.id != "":
		b.WriteString("." + s.of.detail)
	case s.of.detail != "":
		b.WriteString(" " + s.of.detail)
	}
	return b.String()
}

// givenBuilt returns what was worked out for a target, whether or not it can be used.
func givenBuilt(t *testing.T, r Result, target string) *Resolved {
	t.Helper()
	got := r.built[target]
	if got == nil {
		t.Fatalf("nothing was built for the target %s, which lacks %v; the findings are\n%s", target, r.lacks[target], r.Diagnostics.Text())
	}
	if got.Target != target {
		t.Errorf("the result of %s says that it is of %s", target, got.Target)
	}
	return got
}

// givenUnit returns the one unit of a name.
func givenUnit(t *testing.T, r *Resolved, name string) Unit {
	t.Helper()
	var found []Unit
	for _, u := range r.Units {
		if u.Name == name {
			found = append(found, u)
		}
	}
	if len(found) != 1 {
		t.Fatalf("%d units have the name %s, and not one: %q", len(found), name, givenUnits(r))
	}
	return found[0]
}

// givenUnits writes the units as "name kind placement".
func givenUnits(r *Resolved) []string {
	out := []string{}
	for _, u := range r.Units {
		out = append(out, u.Name+" "+string(u.Kind)+" "+u.Placement)
	}
	return out
}

// givenSettings compares all settings of a unit. They stand in the order of their names.
func givenSettings(t *testing.T, u Unit, want ...string) {
	t.Helper()
	got := []string{}
	for _, s := range u.Settings {
		got = append(got, givenSetting(s))
	}
	same(t, got, want)
	if !slices.IsSortedFunc(u.Settings, func(a, b Setting) int { return cmp.Compare(a.Name, b.Name) }) {
		t.Errorf("the settings of %s are not in the order of their names: %q", u.Name, got)
	}
}

// givenNamed returns the settings of a unit that have a name.
func givenNamed(u Unit, name string) []string {
	out := []string{}
	for _, s := range u.Settings {
		if s.Name == name {
			out = append(out, givenSetting(s))
		}
	}
	return out
}

// givenGrants writes the access of a unit as "resource access".
func givenGrants(u Unit) []string {
	out := []string{}
	for _, g := range u.Grants {
		out = append(out, g.Resource+" "+string(g.Access))
	}
	return out
}

// givenFinding is a finding that is expected once.
type givenFinding struct {
	code, target string
	// orNone accepts the finding also as one of the definition, with no target.
	orNone bool
	// about are the things it may be about, by kind and id.
	about []Subject
	// at are the places it may stand at.
	at []string
}

func (w givenFinding) is(f Finding) bool {
	return f.Code.String() == w.code &&
		(f.Target == w.target || w.orNone && f.Target == "") &&
		slices.ContainsFunc(w.about, func(s Subject) bool { return s.Kind == f.Subject.Kind && s.ID == f.Subject.ID }) &&
		slices.Contains(w.at, f.Pointer)
}

// givenRefused returns the findings of a call. Those that say that a target cannot
// deliver something yet are left out: they tell nothing of what a unit is given.
func givenRefused(r Result) []Finding {
	return slices.DeleteFunc(slices.Clone(r.Findings), func(f Finding) bool { return strings.HasPrefix(f.Code.String(), "target.") })
}

// givenFindings compares the findings of a call: each that is expected is there once, and
// there is no other.
func givenFindings(t *testing.T, r Result, want ...givenFinding) {
	t.Helper()
	rest := givenRefused(r)
	for _, w := range want {
		i := slices.IndexFunc(rest, w.is)
		if i < 0 {
			t.Errorf("no finding %s @%s about %v at one of %q", w.code, w.target, w.about, w.at)
			continue
		}
		rest = slices.Delete(rest, i, i+1)
	}
	for _, f := range rest {
		t.Errorf("not expected, or once too often: %s @%s about %v at %s: %s", f.Code, f.Target, f.Subject, f.Pointer, f.Diagnostic.Text())
	}
}

// givenUsable says whether a target's result can be used.
func givenUsable(t *testing.T, r Result, target string, want bool) {
	t.Helper()
	if _, ok := r.Resolved(target); ok != want {
		t.Errorf("the result of %s can be used: %v, and not %v; the findings are\n%s", target, ok, want, r.Diagnostics.Text())
	}
}

// givenOf reads a definition and checks all its targets, with a compose file that has a
// service for each entry.
func givenOf(t *testing.T, text string) Result {
	t.Helper()
	return every(t, loaded(t, head+text))
}

// givenAboutWeb is what a finding about the settings of the entry "web" is about.
var givenAboutWeb = []Subject{{Kind: OfEntry, ID: "web"}}

// givenAt are the places where a finding about two names may stand: one of the names, or what
// it is made for, so that the author is sent to where one can be changed and not to the entry.
func givenAt(places ...string) []string { return places }

// What the other tests compare is the whole of a setting: its secrecy, each source that is
// set, and what it delivers.
func TestGivenSettingIsWrittenWhole(t *testing.T) {
	for want, s := range map[string]Setting{
		"A* output r.url | detail r.url":               {Name: "A", Secret: true, From: Source{Output: "r.url"}, of: delivered{kind: ofDetail, id: "r", detail: "url"}},
		"A output r.url caller | detail r.url":         {Name: "A", From: Source{Output: "r.url", Caller: true}, of: delivered{kind: ofDetail, id: "r", detail: "url"}},
		"A literal sqs | selector queue":               {Name: "A", From: Source{Literal: new("sqs")}, of: delivered{kind: ofSelector, detail: "queue"}},
		"A* secret s | secret s":                       {Name: "A", Secret: true, From: Source{Secret: "s"}, of: delivered{kind: ofSecret, id: "s"}},
		"A caller | caller's region":                   {Name: "A", From: Source{Caller: true}, of: delivered{kind: ofCallerRegion}},
		"A peers V:inproc W:http@w | peers":            {Name: "A", From: Source{Peers: map[string]Peer{"W": {"http", "w"}, "V": {Mode: "inproc"}}}, of: delivered{kind: ofPeers}},
		"A literal us-east-1 | engine's region":        {Name: "A", From: Source{Literal: new("us-east-1")}, of: delivered{kind: ofEngineRegion}},
		"A literal us-east-1 caller | target's region": {Name: "A", From: Source{Literal: new("us-east-1"), Caller: true}, of: delivered{kind: ofTargetRegion}},
	} {
		if got := givenSetting(s); got != want {
			t.Errorf("got  %s\nwant %s", got, want)
		}
	}
}
