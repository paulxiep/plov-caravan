package resolve

import (
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
)

// wordsCase is a definition with what a finding of it says, whole.
type wordsCase struct {
	name, text string
	// compose is the compose file. When empty there is one with a service for each entry.
	compose string
	// of is the first finding of this code that is looked at.
	of            diag.Code
	message, hint string
}

// What a refusal says is what its way out does: what it costs, on which targets, and what is
// to be done beside it.
func TestWordsOfTheRefusals(t *testing.T) {
	for _, c := range wordsCases {
		t.Run(c.name, func(t *testing.T) {
			d := loaded(t, head+c.text)
			in := Inputs{Compose: composeFor(d)}
			if c.compose != "" {
				in.Compose.Data = []byte(c.compose)
			}
			from := startOf(t, head+c.text, in)
			i := slices.IndexFunc(from.found, func(f Finding) bool { return f.Code == c.of })
			if i < 0 {
				t.Fatalf("there is no %s: %q", c.of, told(from.found))
			}
			if got := from.found[i].Diagnostic; got.Message != c.message || got.Hint != c.hint {
				t.Errorf("got\n\t\t\t%q,\n\t\t\t%q},", got.Message, got.Hint)
			}
			followAll(t, from, anyFix, nil, func(f Finding, one Fix, err error) {
				if err != nil {
					t.Errorf("%s\nthe fix %+v: %v", f.Diagnostic.Text(), one.Edits, err)
				}
			})
		})
	}
}

// A call for one target names the others on which a way out gives more.
func TestWordsForOneTarget(t *testing.T) {
	const text = "entries: {a: {uses: [{resource: b, access: read}]}}\nresources: {b: {type: bucket, composition: cloud-managed}}\ntargets: {a: {" + onCloud + "}, z: {" + onCloud + "}}\n"
	d := loaded(t, head+text)
	r := Check(d, Inputs{Compose: composeFor(d)}, OneTarget("a"))
	if len(r.Findings) != 1 || !strings.HasSuffix(r.Findings[0].Diagnostic.Hint, `on the targets "a" and "z"`) {
		t.Errorf("got %s", r.Diagnostics.Text())
	}
}

const (
	onLocal  = "runtime: docker-compose"
	twoRust  = "entries: {a: {path: ., language: rust}, b: {path: b, language: rust}}\n"
	rustOne  = "entries: {a: {path: ., language: rust}}\n"
	oneLocal = "targets: {t: {" + onLocal + "}}\n"
)

func wagonOn(stated, placement string) string {
	return "seams: {W: {" + stated + "}}\ntargets: {t: {" + onLocal + ", seams: {W: " + placement + "}}}\n"
}

var wordsCases = []wordsCase{
	{"a secret that another target delivers", "entries: {a: {uses: [s]}}\nsecrets: {s: {}}\ntargets: {c: {" + onLocal + "}, w: {" + onCloud + "}}\n", "", diag.TargetSecretNotDelivered,
		`on the target "c", the entry "a" uses the secret "s", and a "docker-compose" target does not deliver secrets yet`,
		`remove item 1, and set the secret in the service of the compose file; it is then no longer delivered on the target "w" either`},
	{"a secret that no target delivers", "entries: {a: {uses: [s]}, b: {}}\nsecrets: {s: {}}\ntargets: {c: {" + onLocal + "}, w: {" + onCloud + ", entries: {b: container}}}\n", "", diag.TargetSecretNotDelivered,
		`on the target "c", the entry "a" uses the secret "s", and a "docker-compose" target does not deliver secrets yet`,
		`remove item 1, and set the secret in the service of the compose file`},
	{"a secret that is there twice", "entries: {a: {uses: [s, s]}}\nsecrets: {s: {}}\n" + oneLocal, "", diag.TargetSecretNotDelivered,
		`on the target "t", the entry "a" uses the secret "s", and a "docker-compose" target does not deliver secrets yet`,
		`remove item 1, since another item names the same`},
	{"a managed queue of another engine", "entries: {a: {uses: [q, r]}}\nresources: {q: {type: queue}, r: {type: queue, variant: rabbitmq, composition: cloud-managed}}\n" + oneLocal, "", diag.TargetSelectorConflict,
		`on the target "t", the entry "a" uses queues of different engines, and one process can have only one for all its queues`,
		`give "q" the composition "cloud-managed" in "composition" of the target, or give "r" the composition "oss-local" and the variant "redis-streams" in "composition" of the target; every entry of the target that uses what is changed then gets its other engine; or use them from different entries`},
	{"a managed queue whose engine the target states", "entries: {a: {uses: [q, r]}}\nresources: {q: {type: queue, variant: rabbitmq}, r: {type: queue, composition: cloud-managed}}\ntargets: {t: {" + onLocal + ", composition: {r: {variant: rabbitmq}}}}\n", "", diag.TargetSelectorConflict,
		`on the target "t", the entry "a" uses queues of different engines, and one process can have only one for all its queues`,
		`give "q" the composition "cloud-managed" in "composition" of the target, or give "r" the composition "oss-local" in "composition" of the target; every entry of the target that uses what is changed then gets its other engine; or use them from different entries`},
	{"an external wagon whose callers are not known", rustOne + wagonOn("provider: a, callers: [a, zz]", "external"), "", diag.TargetExternal,
		`on the target "t", the wagon "W" is placed "external", which is not supported yet`,
		`a wagon that someone else runs is not supported yet; in which other way it can run depends on its provider and its callers, and not all that matters of them is known`},
	{"an external wagon of Go whose callers are not known", "entries: {a: {path: ., language: go}}\n" + wagonOn("provider: a, callers: [a, zz]", "external"), "", diag.TargetExternal,
		`on the target "t", the wagon "W" is placed "external", which is not supported yet`,
		`a wagon that someone else runs is not supported yet, and this target does not support it in a "container" either; "inproc", which runs the wagon in the process of its callers, needs each of them to have the provider's code`},
	{"an external wagon with callers of other code", twoRust + wagonOn("provider: a, interface: i", "external"), "", diag.TargetExternal,
		`on the target "t", the wagon "W" is placed "external", which is not supported yet`,
		`a wagon that someone else runs is not supported yet, and neither other placement can be used: this target does not support it in a "container" either, and "inproc", which runs the wagon in the process of its callers, needs each of them to have the provider's code, and the wagon is also called by the entry "b"`},
	{"an external wagon with an interface", rustOne + wagonOn("interface: i", "external"), "", diag.TargetExternal,
		`on the target "t", the wagon "W" is placed "external", which is not supported yet`,
		`write "container" or "inproc"; Caravan then runs what someone else ran before`},
	{"an external wagon with no service", rustOne + wagonOn("", "external"), "services: {x: {image: y}}\n", diag.TargetExternal,
		`on the target "t", the wagon "W" is placed "external", which is not supported yet`,
		`write "container" or "inproc"; Caravan then runs what someone else ran before; a "container" is built from the service of its provider in the compose file, which is not there`},
	{"an external entry with no service", "entries: {a: {}}\ntargets: {t: {" + onLocal + ", entries: {a: external}}}\n", "services: {x: {image: y}}\n", diag.TargetExternal,
		`on the target "t", the entry "a" is placed "external", which is not supported yet`,
		`write "container": Caravan then runs what someone else ran before, from a service of its id in the compose file, which is not there`},
	{"an interface for a caller that goes", "entries: {a: {path: ., language: rust}, b: {path: ., language: kotlin}}\n" + wagonOn("provider: a, interface: i", "container"), "", diag.TargetCallerNoSDK,
		`on the target "t", the wagon "W" is placed "container" and is called by the entry "b", written in "kotlin", for which there is no SDK; that is not supported yet`,
		`list in "callers" only entries in a language that has an SDK, which takes the wagon from its other callers on every target that has them; then remove its "interface" as well`},
	{"an interface for a caller that stays", "entries: {a: {path: ., language: rust}, b: {path: ., language: kotlin}, c: {path: c, language: rust}}\n" + wagonOn("provider: a, interface: i", "container"), "", diag.TargetCallerNoSDK,
		`on the target "t", the wagon "W" is placed "container" and is called by the entry "b", written in "kotlin", for which there is no SDK; that is not supported yet`,
		`list in "callers" only entries in a language that has an SDK, which takes the wagon from its other callers on every target that has them`},
	{"an interface for callers of other code", twoRust + wagonOn("provider: a, interface: i", "container"), "", diag.TargetAcrossCodeSets,
		`on the target "t", the wagon "W" is placed "container" and is called from outside its provider's code, by the entry "b", which is not supported yet`,
		`list in "callers" only entries that share the provider's code, which takes the wagon from its other callers on every target that has them; where it is placed apart, a process made for it then serves it, and no longer the provider's own; then remove its "interface" as well; where the other callers are meant to call it, there is no way yet`},
	{"a wagon that loses every caller", twoRust + wagonOn("provider: a, interface: i, callers: [b]", "container"), "", diag.TargetAcrossCodeSets,
		`on the target "t", the wagon "W" is placed "container" and is called from outside its provider's code, by the entry "b", which is not supported yet`,
		`list in "callers" only entries that share the provider's code, which takes the wagon from its other callers on every target that has them and leaves it none; where it is placed apart, a process made for it then serves it, and no longer the provider's own; then remove its "interface" as well; where the other callers are meant to call it, there is no way yet`},
	{"a property that one target supplies", "entries: {a: {}}\nresources: {d: {type: db.sql, version: '16'}}\ntargets: {local: {" + onLocal + "}, supplied: {" + onLocal + ", default_composition: cloud-managed}}\n", "", diag.TargetResourceProperty,
		`on the target "local", the resource "d" states "version", which is not supported yet`,
		`remove "version": on every target where Caravan creates the resource, it then has the version that the engine has by default`},
	{"a number that is shared", "entries: {a: {triggers: [{http: {port: &n 42}}, {queue: {from: q, batch: *n}}]}}\nresources: {q: {type: queue}}\n" + oneLocal, "services: {a: {image: x, expose: [42]}}\n", diag.TargetQueueBatch,
		`on the target "t", trigger 2 of the entry "a" takes several messages at a time, and more than one is not supported yet`,
		`messages arrive one at a time; an anchor, an alias or a merge key is at, beside, around or inside this, so a change here may reach further than this place`},
	{"several messages", "entries: {a: {triggers: [{queue: {from: q, batch: 10}}]}}\nresources: {q: {type: queue}}\n" + oneLocal, "", diag.TargetQueueBatch,
		`on the target "t", trigger 1 of the entry "a" takes up to 10 messages at a time, and more than one is not supported yet`,
		`remove "batch": the trigger then takes one message at a time, on every target that has the entry`},
	{"receiving from the queue of another trigger", "entries: {a: {uses: [q, {resource: q, access: consumer}], triggers: [{queue: {from: r}}]}}\nresources: {q: {type: queue}, r: {type: queue}}\n" + oneLocal, "", diag.TargetAccessLevel,
		`on the target "t", the entry "a" uses the resource "q" with the access "consumer", and access levels are not supported yet`,
		`nothing gives the same yet: named alone, the queue lets the entry send and not receive, and an entry receives from the queue of a trigger`},
	{"reading on two targets of three", "entries: {a: {uses: [{resource: b, access: read}]}}\nresources: {b: {type: bucket}}\ntargets: {c: {" + onLocal + "}, w: {" + onCloud + "}, x: {" + onCloud + "}}\n", "", diag.TargetAccessLevel,
		`on the target "c", the entry "a" uses the resource "b" with the access "read", and access levels are not supported yet`,
		`name it alone, with no access, which also lets it write and delete on the targets "w" and "x"`},
	{"reading where no level is enforced", "entries: {a: {uses: [{resource: b, access: read}]}}\nresources: {b: {type: bucket}}\n" + oneLocal, "", diag.TargetAccessLevel,
		`on the target "t", the entry "a" uses the resource "b" with the access "read", and access levels are not supported yet`,
		`name it alone, with no access, which gives the same`},
	{"a local engine by default", "entries: {a: {}}\nresources: {q: {type: queue}}\ntargets: {t: {runtime: aws" + kept + "}}\n", "", diag.TargetLocalEngine,
		`on the target "t", the resource "q" has a local engine, since nothing says otherwise, and an "aws" target runs none`,
		`state "default_composition" as "cloud-managed", which has the target create a managed one`},
	{"a local engine by the default of the target", "entries: {a: {}}\nresources: {q: {type: queue}}\ntargets: {t: {runtime: aws, default_composition: oss-local" + kept + "}}\n", "", diag.TargetLocalEngine,
		`on the target "t", the resource "q" has a local engine, by its "default_composition", and an "aws" target runs none`,
		`write "cloud-managed", which has the target create a managed one`},
	{"a local engine by the resource", "entries: {a: {}}\nresources: {q: {type: queue, composition: oss-local}}\ntargets: {t: {" + onCloud + "}}\n", "", diag.TargetLocalEngine,
		`on the target "t", the resource "q" has a local engine, by the "composition" of the resource, and an "aws" target runs none`,
		`give "q" the composition "cloud-managed" in "composition" of the target, which has the target create a managed one`},
	{"a local engine by the target", "entries: {a: {}}\nresources: {q: {type: queue}}\ntargets: {t: {" + onCloud + ", composition: {q: oss-local}}}\n", "", diag.TargetLocalEngine,
		`on the target "t", the resource "q" has a local engine, by the "composition" of the target, and an "aws" target runs none`,
		`write "cloud-managed", which has the target create a managed one`},
	{"a function that Go calls", "entries: {a: {path: ., language: rust}, b: {path: ., language: go}}\nseams: {W: {provider: a}}\ntargets: {t: {" + onCloud + ", seams: {W: function}}}\n", "", diag.TargetFunctionCaller,
		`on the target "t", the wagon "W" is placed "function" and is called by the entry "b", written in "go", whose SDK cannot call a function`,
		`write "container", or list in "callers" only entries in a language whose SDK can call a function, which takes the wagon from its other callers on every target that has them`},
	{"no placement that can be used", "entries: {a: {path: ., language: python}, b: {path: b, language: python}}\nseams: {W: {provider: a, interface: i}}\ntargets: {t: {" + onLocal + ", seams: {W: function}}}\n", "", diag.DefinitionPlacementNotLegal,
		`the target "t" places the wagon "W" as "function", which a target of the kind "docker-compose" does not have`,
		`a "docker-compose" target places a wagon as "inproc", "container" or "external", and none of them can be used here yet: "inproc", which runs the wagon in the process of its callers, needs each of them to have the provider's code, and the wagon is also called by the entry "b"`},
}
