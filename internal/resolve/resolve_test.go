package resolve

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
)

func resolvedOf(t *testing.T, r Result, target string) Resolved {
	t.Helper()
	got, ok := r.Resolved(target)
	if !ok {
		t.Fatalf("%s has no usable result: %v %s", target, r.lacks[target], r.Diagnostics.Text())
	}
	return got
}

// builtOf returns a result whether or not a rule speaks against its target.
func builtOf(t *testing.T, r Result, target string) *Resolved {
	t.Helper()
	if r.built[target] == nil {
		t.Fatalf("%s has no result: %v %s", target, r.lacks[target], r.Diagnostics.Text())
	}
	return r.built[target]
}

func TestWholeResult(t *testing.T) {
	d := loaded(t, head+"entries: {a: {path: ./code/, language: go, uses: [s], triggers: [{queue: {from: q, batch: 5}}]}, web: {}, out: {triggers: [{queue: {from: q}}]}}\n"+
		"resources: {q: {type: queue}, d: {type: db.sql, database: main}}\nsecrets: {s: {from: store, id: x}, t: {}}\nseams: {W: {provider: a, callers: [a, web], interface: i}, V: {provider: a, callers: []}}\n"+
		"targets: {t: {runtime: aws, backend: {bucket: b, lock_table: l}, region: r, default_composition: cloud-managed, entries: {a: container, out: external}, seams: {W: container, V: container}}}\n")
	// Much of it is not supported yet, and the result is built all the same.
	r := every(t, d)
	same(t, told(r.Findings), []string{
		"target.across-code-sets /targets/t/seams/W@t", "target.external /targets/t/entries/out@t", "target.provider-apart /targets/t/seams/V@t",
		"target.provider-apart /targets/t/seams/W@t", "target.queue-batch /entries/a/triggers/0/queue/batch@t", "target.secret-store /secrets/s/from@t",
	})
	got, err := json.Marshal(builtOf(t, r, "t"))
	if err != nil {
		t.Fatal(err)
	}
	const (
		settings = `"settings":[{"name":"CARAVAN_QUEUE_BACKEND","secret":false,"from":{"literal":"sqs"}},`
		more     = `{"name":"QUEUE_URL","secret":false,"from":{"output":"q.url"}}`
		secret   = `,{"name":"S","secret":true,"from":{"secret":"s"}}`
		peers    = `{"name":"CARAVAN_RPC_PEERS","secret":false,"from":{"peers":{"W":{"mode":"http","address":"a"}}}},`
		grants   = `],"grants":[{"resource":"q","access":"consumer"}]}`
	)
	want := `{"target":"t","kind":"aws","units":[` +
		`{"name":"a","kind":"entry","placement":"container","codeSet":"code","role":"",` + settings + peers + more + secret + grants + `,` +
		`{"name":"out","kind":"entry","placement":"external","codeSet":null,"role":"",` + settings + more + grants + `,` +
		`{"name":"v","kind":"serving-side","seam":"V","placement":"container","codeSet":"code","role":"serve:V",` + settings + peers + more + secret + grants + `],` +
		`"resources":[{"name":"d","type":"db.sql","variant":"postgres","composition":"cloud-managed","properties":{"database":"main"}},{"name":"q","type":"queue","variant":"sqs","composition":"cloud-managed","properties":{}}],` +
		`"seams":[{"interface":"V","provider":"a","placement":"container","callers":[]},{"interface":"W","provider":"a","placement":"container","callers":["a"]}],` +
		`"secrets":[{"name":"s","from":"store","id":"x","readers":["a","v"]},{"name":"t","from":"env","readers":[]}],` +
		`"deliveries":[{"queue":"q","unit":"a","batch":5,"by":"target"},{"queue":"q","unit":"out","batch":1,"by":"caller"}]}`
	if string(got) != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// An error of one target leaves the result of another as it is, and one of the definition
// leaves none.
func TestUsable(t *testing.T) {
	const targets = "targets: {good: {runtime: aws, backend: {bucket: b, lock_table: l}, region: r}, bad: {runtime: aws, backend: {bucket: b, lock_table: l}}}\n"
	for _, c := range []struct {
		name, text string
		good, bad  bool
	}{
		{"no fault", "entries: {a: {}}\ntargets: {good: {runtime: aws, backend: {bucket: b, lock_table: l}, region: r}, bad: {runtime: aws, backend: {bucket: b, lock_table: l}, region: r}}\n", true, true},
		{"a fault of a target", "entries: {a: {}}\n" + targets, true, false},
		{"a fault of the definition", "entries: {a: {}}\nresources: {a: {type: cache, composition: cloud-managed}}\n" + targets, false, false},
		{"a warning", "entries: {a: {language: kotlin}, b: {language: go}}\nseams: {W: {provider: a, callers: []}}\ntargets: {good: {runtime: aws, backend: {bucket: b, lock_table: l}, region: r, seams: {W: inproc}}, bad: {runtime: aws, backend: {bucket: b, lock_table: l}}}\n", true, false},
	} {
		r := every(t, loaded(t, head+c.text))
		_, good := r.Resolved("good")
		_, bad := r.Resolved("bad")
		if good != c.good || bad != c.bad {
			t.Errorf("%s: %t and %t: %s", c.name, good, bad, r.Diagnostics.Text())
		}
	}
	// What a caller takes out of the findings changes nothing.
	r := every(t, loaded(t, head+"entries: {a: {}}\n"+targets))
	r.Findings, r.Diagnostics = nil, nil
	if _, ok := r.Resolved("bad"); ok {
		t.Error("the target with a fault is usable")
	}
	if _, ok := (Result{}).Resolved("good"); ok {
		t.Error("nothing is usable")
	}
}

func TestLacks(t *testing.T) {
	for _, c := range []struct {
		text, want string
		refused    []string
	}{
		{"entries: {a: {}}\nresources: {b: {type: bucket}, k: {type: kv}, m: {type: db.sql, variant: mysql}}\ntargets: {t: {runtime: aws, backend: {bucket: b, lock_table: l}, region: r}}\n",
			"[{{resource b } 1} {{resource k } 2} {{resource m } 1} {{resource m } 3}]",
			[]string{"target.local-engine /resources/b@t", "target.kv /resources/k/type@t", "target.local-engine /resources/m@t", "target.resource-property /resources/m/variant@t"}},
		{"entries: {a: {uses: [q, r]}, b: {uses: [q]}}\nresources: {q: {type: queue}, r: {type: queue, composition: cloud-managed}}\n" + composeOnly, "[{{entry a queue} 4}]", []string{"target.selector-conflict /entries/a@t"}},
		{"entries: {a: {path: a, language: go}, b: {path: b, language: go}}\nseams: {W: {provider: a, callers: [b], interface: i}}\ntargets: {t: {runtime: aws, backend: {bucket: b, lock_table: l}, region: r, entries: {b: container}, seams: {W: container}}}\n",
			"[{{wagon W } 5}]", []string{"target.across-code-sets /targets/t/seams/W@t", "target.provider-apart /targets/t/seams/W@t"}},
	} {
		r := whatElse(t, every(t, loaded(t, head+c.text)), c.refused...)
		if got := fmt.Sprint(r.lacks["t"]); got != c.want || r.built["t"] != nil || len(r.Findings) != 0 {
			t.Errorf("lacks %s, want %s; built %t; %s", got, c.want, r.built["t"] != nil, r.Diagnostics.Text())
		}
	}
	// A fact that a rule leaves open is no lack: the rule has said it.
	for _, text := range []string{
		"entries: {a: {uses: [no]}}\n",
		"entries: {a: {triggers: [{queue: {from: no}}]}}\n",
		"entries: {a: {uses: [q]}}\nresources: {q: {type: queue, variant: minio}}\n",
		"entries: {a: {}, b: {}}\nseams: {W: {provider: no, callers: []}}\n",
		"entries: {a: {}, b: {}}\nseams: {W: {callers: []}}\n",
		"entries: {a: {}}\nseams: {W: {callers: [no]}}\n",
	} {
		r := every(t, loaded(t, head+text+composeOnly))
		if r.built["t"] != nil || r.lacks["t"] != nil || len(r.Findings) != 1 {
			t.Errorf("%s: built %t, lacks %v: %s", text, r.built["t"] != nil, r.lacks["t"], r.Diagnostics.Text())
		}
	}
}

// A result shares nothing with the definition, nor with another one of the same call.
func TestResultIsItsOwn(t *testing.T) {
	d := loaded(t, head+"entries: {a: {path: a, uses: [b, s]}}\nresources: {b: {type: bucket}, d: {type: db.sql}}\nsecrets: {s: {}}\nseams: {W: {}}\ntargets: {t: {"+onCloud+"}}\n")
	r := every(t, d)
	first, kept := resolvedOf(t, r, "t"), resolvedOf(t, r, "t")
	u := &first.Units[0]
	*u.CodeSet, u.Name, u.Grants = "x", "x", append(u.Grants, Grant{})
	for i := range u.Settings {
		s := &u.Settings[i]
		if s.From.Literal != nil {
			*s.From.Literal = "x"
		}
		if s.value != nil {
			*s.value = "x"
		}
		clear(s.From.Peers)
		s.Name = "x"
	}
	first.Resources[1].Properties["database"], first.Seams[0].Callers[0], first.Secrets[0].Readers[0] = "x", "x", "x"
	*d.Entries["a"].Path = "x"
	d.Name = "x"
	if again := resolvedOf(t, r, "t"); !reflect.DeepEqual(again, kept) || reflect.DeepEqual(again, first) {
		t.Error("a change of one result is seen in another")
	}
}

func TestBackend(t *testing.T) {
	const kept = "backend: {bucket: b, lock_table: l"
	d := loaded(t, head+"entries: {a: {}}\ntargets: {none: {runtime: docker-compose}, plain: {runtime: docker-compose, region: r, "+kept+"}}, "+
		"cloud: {runtime: aws, region: r, "+kept+", region: s, key: k}}, open: {runtime: docker-compose, "+kept+"}}}\n")
	f := every(t, d).Facts
	for target, want := range map[string]string{
		"none": "{   } false", "plain": "{b l r shop/plain.tfstate} true", "cloud": "{b l s k} true", "open": "{   } false",
	} {
		one, _ := f.Target(target)
		b, ok := one.Backend()
		if got := fmt.Sprint(b, ok); got != want {
			t.Errorf("%s keeps its state in %s, want %s", target, got, want)
		}
	}
}
