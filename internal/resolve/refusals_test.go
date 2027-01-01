package resolve

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
)

// onKinds writes one target of each kind, each with something more: c and p run Compose, and p
// passes credentials on; a is an "aws" target. Nothing that they all have is refused. The
// resource m, which is managed, is there for the credentials.
func onKinds(c, p, a string) string {
	const kept = "region: r, backend: {bucket: b, lock_table: l}"
	return fmt.Sprintf("targets:\n  c: {runtime: docker-compose%s}\n  p: {runtime: docker-compose, creds_passthrough: true, %s%s}\n  a: {runtime: aws, default_composition: cloud-managed, %s%s}\n", c, kept, p, kept, a)
}

const managedOne = "m: {type: cache, composition: cloud-managed}"

// refusalCase is a definition in which one row speaks, on the targets that want names, with
// "code pointer" for each finding there.
type refusalCase struct {
	name  string
	row   refusal
	text  string
	want  []string
	fixes int // of the first finding of the row
}

// everywhere gives a finding on each of some targets, with the name of the target for "#".
func everywhere(finding string, targets ...string) []string {
	var out []string
	for _, t := range targets {
		out = append(out, strings.ReplaceAll(finding, "#", t)+"@"+t)
	}
	return out
}

func placedOn(placement string) string { return ", seams: {W: " + placement + "}" }

func refusalCases() []refusalCase {
	resources := func(more string) string { return "resources: {" + managedOne + more + "}\n" }
	wagon := func(entries, wagon, c, p, a string) string {
		return "entries: {" + entries + "}\nseams: {W: {" + wagon + "}}\n" + resources("") + onKinds(c, p, a)
	}
	everyWagon := func(entries, stated, placement string) string {
		on := placedOn(placement)
		return wagon(entries, stated, on, on, on)
	}
	none := func(entries, more string) string {
		return "entries: {" + entries + "}\n" + resources(more) + onKinds("", "", "")
	}
	const rust = "a: {path: ., language: rust}"
	return []refusalCase{
		{"an entry of someone else", externalEntry, "entries: {a: {}}\n" + resources("") + onKinds(", entries: {a: external}", ", entries: {a: external}", ", entries: {a: external}"),
			everywhere("target.external /targets/#/entries/a", "c", "p", "a"), 1},
		{"a wagon of someone else", externalWagon, everyWagon(rust, "", "external"), everywhere("target.external /targets/#/seams/W", "c", "p", "a"), 2},
		{"a wagon of someone else, with a provider that needs its callers", externalWagon, everyWagon("a: {language: go}", "", "external"), everywhere("target.external /targets/#/seams/W", "c", "p", "a"), 1},
		{"a secret of a store", secretOfStore, "entries: {a: {}}\nsecrets: {s: {from: store, id: /x/y}}\n" + resources("") + onKinds("", "", ""), everywhere("target.secret-store /secrets/s/from", "c", "p", "a"), 1},
		{"a secret of the environment", secretNotDelivered, "entries: {a: {uses: [s]}}\nsecrets: {s: {}}\n" + resources("") + onKinds("", "", ""), everywhere("target.secret-not-delivered /entries/a/uses/0", "c", "p"), 1},
		{"an access to write", accessLevel, none("a: {uses: [{resource: b, access: read-write}]}", ", b: {type: bucket}"), everywhere("target.access-level /entries/a/uses/0/access", "c", "p", "a"), 1},
		{"an access to read", accessLevel, none("a: {uses: [{resource: b, access: read}]}", ", b: {type: bucket, composition: cloud-managed}"), everywhere("target.access-level /entries/a/uses/0/access", "c", "p", "a"), 1},
		{"an access to read an index", accessLevel, none("a: {uses: [{resource: b, access: read}]}", ", b: {type: search, composition: cloud-managed}"), everywhere("target.access-level /entries/a/uses/0/access", "c", "p", "a"), 1},
		{"an access to receive, with no trigger", accessLevel, none("a: {uses: [q, {resource: q, access: consumer}]}", ", q: {type: queue}"), everywhere("target.access-level /entries/a/uses/1/access", "c", "p", "a"), 0},
		{"an access to receive, with a trigger", accessLevel, none("a: {uses: [q, {resource: q, access: consumer}], triggers: [{queue: {from: q}}]}", ", q: {type: queue}"), everywhere("target.access-level /entries/a/uses/1/access", "c", "p", "a"), 1},
		{"an access to send, beside the same alone", accessLevel, none("a: {uses: [q, {resource: q, access: producer}]}", ", q: {type: queue}"), everywhere("target.access-level /entries/a/uses/1/access", "c", "p", "a"), 1},
		{"an access that the type does not have", accessLevel, none("a: {uses: [{resource: q, access: read}]}", ", q: {type: queue}"),
			append(everywhere("target.access-level /entries/a/uses/0/access", "c", "p", "a"), "access-not-allowed /entries/a/uses/0/access"), 1},
		{"an http trigger", httpTrigger, none("a: {triggers: [{http: {}}]}", ""), everywhere("target.http-trigger /entries/a/triggers/0/http", "a"), 0},
		{"a singleton", singletonEntry, none("a: {singleton: true}", ""), everywhere("target.singleton /entries/a/singleton", "a"), 0},
		{"a volume", volumeResource, none("a: {}", ", v: {type: volume, size_gib: 1}"), everywhere("target.volume /resources/v/type", "c", "p", "a"), 0},
		{"a schedule", cronTrigger, none("a: {triggers: [{cron: {schedule: '0 9 * * 1', path: /x}}]}", ""), everywhere("target.cron /entries/a/triggers/0/cron", "c", "p", "a"), 0},
		{"a table of keys", kvResource, none("a: {}", ", k: {type: kv}"), everywhere("target.kv /resources/k/type", "c", "p", "a"), 0},
		{"several messages at a time", queueBatch, none("a: {triggers: [{queue: {from: q, batch: 10}}]}", ", q: {type: queue}"), everywhere("target.queue-batch /entries/a/triggers/0/queue/batch", "c", "p", "a"), 1},
		{"a provider in Python", pythonApart, everyWagon("a: {path: ., language: python}", "", "container"), everywhere("target.python-provider-apart /targets/#/seams/W", "c", "p", "a"), 1},
		{"a provider in Python, as a function", pythonApart, wagon("a: {path: ., language: python}", "function_stage: f", "", "", placedOn("function")), everywhere("target.python-provider-apart /targets/#/seams/W", "a"), 1},
		{"a provider in Go", providerApart, everyWagon("a: {path: ., language: go}", "", "container"), everywhere("target.provider-apart /targets/#/seams/W", "c", "p", "a"), 1},
		{"a provider in Go, as a function", functionProvider, wagon("a: {path: ., language: go}", "callers: [], function_stage: f", "", "", placedOn("function")), everywhere("target.function-provider /targets/#/seams/W", "a"), 1},
		{"a caller with other code", outsideCaller, everyWagon(rust+", b: {path: b, language: rust}", "provider: a, interface: i", "container"), everywhere("target.across-code-sets /targets/#/seams/W", "c", "p", "a"), 1},
		{"an interface that nobody needs", unreadInterface, everyWagon(rust, "interface: i", "container"), everywhere("target.across-code-sets /seams/W/interface", "c", "p", "a"), 1},
		{"a provider with no SDK", providerWithoutSDK, everyWagon("a: {path: ., language: kotlin}", "callers: []", "container"),
			append(everywhere("target.provider-no-sdk /targets/#/seams/W", "c", "p", "a"), "language-no-sdk /entries/a/language"), 1},
		{"a function that Go calls", functionCaller, wagon(rust+", b: {path: ., language: go}", "provider: a, function_stage: f", "", "", placedOn("function")), everywhere("target.function-caller /targets/#/seams/W", "a"), 2},
		{"a caller with no SDK", callerWithoutSDK, everyWagon(rust+", b: {path: ., language: kotlin}", "provider: a, interface: i", "container"),
			append(everywhere("target.caller-no-sdk /targets/#/seams/W", "c", "p", "a"), "language-no-sdk /entries/b/language"), 1},
		{"a local engine by default", localEngine, "entries: {a: {}}\nresources: {q: {type: queue, variant: rabbitmq}}\ntargets: {a: {runtime: aws, region: r, backend: {bucket: b, lock_table: l}}}\n", everywhere("target.local-engine /resources/q", "a"), 1},
		{"a local engine by its own key", localEngine, none("a: {}", ", q: {type: queue, composition: oss-local}"), everywhere("target.local-engine /resources/q/composition", "a"), 1},
		{"a local engine by the target", localEngine, "entries: {a: {}}\n" + resources(", q: {type: queue}") + onKinds("", "", ", composition: {q: {mode: oss-local, variant: rabbitmq}}"), everywhere("target.local-engine /targets/a/composition/q/mode", "a"), 1},
		{"no entry", noEntry, "entries: {a: {}}\n" + resources("") + onKinds(", entries: {}", ", entries: {}", ", entries: {}"), everywhere("target.no-entry /targets/a/entries", "a"), 2},
		{"queues of two engines", severalEngines, "entries: {a: {uses: [q, r]}}\n" + resources(", q: {type: queue}, r: {type: queue, variant: rabbitmq}") + onKinds("", "", ""), everywhere("target.selector-conflict /entries/a", "c", "p"), 2},
		{"a local and a managed bucket", severalEngines, "entries: {a: {uses: [q, r]}}\n" + resources(", q: {type: bucket}, r: {type: bucket, composition: cloud-managed}") + onKinds("", "", ""), everywhere("target.selector-conflict /entries/a", "c", "p"), 2},
		{"a version", resourceProperty, none("a: {}", ", d: {type: db.sql, version: '16'}"), everywhere("target.resource-property /resources/d/version", "c", "p", "a"), 1},
		{"extensions", resourceProperty, none("a: {}", ", d: {type: db.sql, extensions: [x]}"), everywhere("target.resource-property /resources/d/extensions", "c", "p", "a"), 1},
		{"a retention of what is supplied", resourceProperty, none("a: {}", ", q: {type: queue, composition: cloud-managed, retention: 4d}"), everywhere("target.resource-property /resources/q/retention", "c", "p", "a"), 1},
		{"a limit", resourceProperty, none("a: {}", ", q: {type: queue, max_message_bytes: 1000}"), everywhere("target.resource-property /resources/q/max_message_bytes", "c", "p", "a"), 1},
		{"a public bucket", resourceProperty, none("a: {}", ", b: {type: bucket, public_read: true}"), everywhere("target.resource-property /resources/b/public_read", "c", "p", "a"), 1},
		{"another engine", resourceProperty, "entries: {a: {}}\n" + resources(", d: {type: db.sql, variant: mysql}") + onKinds("", ", composition: {d: {variant: mysql}}", ", composition: {d: {variant: postgres}}"),
			append(everywhere("target.resource-property /resources/d/variant", "c"), everywhere("target.resource-property /targets/#/composition/d/variant", "p")...), 1},
		{"no backend", localState, "entries: {a: {}}\n" + resources("") + "targets: {c: {runtime: docker-compose}, p: {runtime: docker-compose, creds_passthrough: true, region: r}, a: {runtime: aws, default_composition: cloud-managed, region: r}}\n",
			everywhere("target.state-backend-required /targets/#", "p", "a"), 1},
	}
}

// Each row speaks on each kind of target that it is for, at its place, and about nothing
// else. What it offers mends it, and changes no more than it says.
func TestRefusals(t *testing.T) {
	seen := map[refusal]bool{}
	for _, c := range refusalCases() {
		seen[c.row] = true
		t.Run(c.name, func(t *testing.T) {
			d := loaded(t, head+c.text)
			from := startOf(t, head+c.text, Inputs{Compose: composeFor(d)})
			same(t, told(from.found), c.want)
			code := rows[slices.IndexFunc(rows, func(r row) bool { return r.refusal == c.row })].code
			first := slices.IndexFunc(from.found, func(f Finding) bool { return f.Code == code })
			if first < 0 {
				t.Fatal("the row does not speak")
			}
			if n := len(from.found[first].Fixes); n != c.fixes {
				t.Errorf("%d fixes, want %d", n, c.fixes)
			}
			for _, f := range from.found {
				if strings.Contains(f.Diagnostic.Text(), "%!") || f.Diagnostic.Hint == "" || f.Diagnostic.Line == 0 {
					t.Errorf("not whole: %s", f.Diagnostic.Text())
				}
				t.Log(f.Diagnostic.Text())
			}
			followAll(t, from, anyFix, nil, func(f Finding, one Fix, err error) {
				if err != nil {
					t.Errorf("%s\nthe fix %+v: %v", f.Diagnostic.Text(), one.Edits, err)
				}
			})
			for target := range from.facts.targets {
				if _, usable := from.result.Resolved(target); usable != !slices.ContainsFunc(from.found, func(f Finding) bool {
					return f.Code.Severity() == diag.SeverityError && (f.Target == target || f.Target == "")
				}) {
					t.Errorf("%s can be used: %t", target, usable)
				}
			}
		})
	}
	for _, r := range rows {
		if !seen[r.refusal] {
			t.Errorf("no case has the row %d", r.refusal)
		}
		if tellOf[r.refusal] == nil {
			t.Errorf("nothing is told of the row %d", r.refusal)
		}
	}
}
