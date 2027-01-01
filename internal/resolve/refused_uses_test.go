package resolve

import "testing"

const onT1 = refusedOn("t")

// usesOne is an entry that uses one resource, with an access or alone.
func usesOne(kind, access string) string {
	use, size := "it", ""
	if access != "" {
		use = "{resource: it, access: " + access + "}"
	}
	if kind == "volume" {
		size = "1"
	}
	return "entries: {web: {uses: [" + use + "]}}\nresources: {it: " + members("type", kind, "size_gib", size) + "}\n"
}

// namedBeside is an entry that names a queue alone and once more to receive from it.
func namedBeside(trigger, target string) string {
	return "entries: {web: {uses: [jobs, {resource: jobs, access: consumer}]" + trigger + "}}\nresources: {jobs: {type: queue}}\n" + onOne(target)
}

const fromJobs = ", triggers: [{queue: {from: jobs}}]"

func TestRefusedAccess(t *testing.T) {
	const lacksType = "lacks resource it: no such type"
	read, consumer := onT1.access("web", 0, "it read"), onT1.access("web", 0, "it consumer")
	volume, mount := onT1.noType("volume", "it"), onT1.access("web", 0, "it mount")
	beside := onT1.access("web", 1, "jobs consumer")
	judgeRefused(t, []refusedCase{
		{name: "reading a bucket that the target creates", text: usesOne("bucket", "read") + onOne(onAWS+onManaged), want: []string{read}, states: onT("built")},
		{name: "the same with passed credentials", text: usesOne("bucket", "read") + onOne(onHybrid+onManaged), want: []string{read}, states: onT("built")},
		{name: "reading an index that the target creates", text: usesOne("search", "read") + onOne(onAWS+onManaged), want: []string{read}, states: onT("built")},
		{name: "reading a local bucket", text: usesOne("bucket", "read") + onOne(onPlain), want: []string{read}, states: onT("built")},
		{name: "reading a supplied bucket", text: usesOne("bucket", "read") + onOne(onPlain+onManaged), want: []string{read}, states: onT("built")},
		{name: "a local bucket alone", text: usesOne("bucket", "") + onOne(onPlain), states: onT("usable")},
		{name: "a created bucket alone", text: usesOne("bucket", "") + onOne(onAWS+onManaged), states: onT("usable")},
		{
			name: "one access on two targets",
			text: usesOne("bucket", "read") + "targets: {t: {" + onPlain + "}, cloud: {" + onAWS + onManaged + "}}\n",
			want: []string{read, refusedOn("cloud").access("web", 0, "it read")},
		},

		{name: "receiving with no trigger", text: usesOne("queue", "consumer") + onOne(onPlain), want: []string{consumer}, noEdit: []string{consumer}, states: onT("built")},
		{
			name:   "receiving with a trigger on the queue",
			text:   "entries: {web: {uses: [{resource: jobs, access: consumer}]" + fromJobs + "}}\nresources: {jobs: {type: queue}}\n" + onOne(onPlain),
			want:   []string{onT1.access("web", 0, "jobs consumer")},
			states: onT("built"),
		},
		{name: "the trigger alone", text: "entries: {web: {triggers: [{queue: {from: jobs}}]}}\nresources: {jobs: {type: queue}}\n" + onOne(onPlain), states: onT("usable")},
		// Named alone, a queue lets the entry send. Without the item it could not receive.
		{name: "receiving beside the id", text: namedBeside("", onAWS+onManaged), want: []string{beside}, noEdit: []string{beside}, states: onT("built")},
		{name: "the same with a trigger", text: namedBeside(fromJobs, onAWS+onManaged), want: []string{beside}, states: onT("built")},

		{name: "a volume with its access", text: usesOne("volume", "mount") + onOne(onPlain), want: []string{mount, volume}, noEdit: []string{volume}, states: onT(lacksType)},
		{name: "a volume alone", text: usesOne("volume", "") + onOne(onPlain), want: []string{volume}, noEdit: []string{volume}, states: onT(lacksType)},

		{
			name: "an access of a serving side alone",
			text: "entries: {web: {path: app, language: rust, uses: [{resource: it, access: read}]}, cli: {path: app, language: rust}}\nresources: {it: {type: bucket}}\n" +
				"seams: {Billing: {provider: web, callers: [cli]}}\n" + onOne(onApart+", entries: {cli: container}"),
			want: []string{read},
		},

		// What the type does not have breaks a rule, and is refused besides.
		{name: "reading a queue", text: usesOne("queue", "read") + onOne(onPlain), want: []string{notOfType("read"), read}},
		{
			name: "one item twice",
			text: "entries: {web: {uses: [{resource: it, access: read}, {resource: it, access: read}]}}\nresources: {it: {type: bucket}}\n" + onOne(onPlain),
			want: []string{wrote("definition.duplicate-item", "", OfEntry, "web", "uses it", "/entries/web/uses/1"), read, onT1.access("web", 1, "it read")},
		},
	})
}

func notOfType(access string) string {
	return wrote("definition.access-not-allowed", "", OfEntry, "web", "uses it", "/entries/web/uses/0/access")
}

// What a unit gets when it asks to read, beside what it gets from the name alone. A target
// that grants by identity gives more, and on any other nothing changes.
func TestReadingBesideTheNameAlone(t *testing.T) {
	for _, c := range []struct {
		name, kind, target string
		read, alone        []string
	}{
		{"a bucket on aws", "bucket", onAWS + onManaged, []string{"it read"}, []string{"it read-write"}},
		{"a bucket with passed credentials", "bucket", onHybrid + onManaged, []string{"it read"}, []string{"it read-write"}},
		{"an index on aws", "search", onAWS + onManaged, []string{"it read"}, []string{"it read-write"}},
		{"a supplied bucket", "bucket", onPlain + onManaged, nil, nil},
		{"a local bucket", "bucket", onPlain, nil, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			unit := func(access string) Unit {
				return gateUnit(t, gateBuilt(t, givenBy(t, usesOne(c.kind, access)+onOne(c.target)), "t"), "web")
			}
			same(t, gateGrants(unit("read")), c.read)
			same(t, gateGrants(unit("")), c.alone)
			same(t, gateSettings(unit("read")), gateSettings(unit("")))
		})
	}
}

// The same for the queue that is named twice: the item adds that the entry receives, which
// a trigger on the queue does as well.
func TestReceivingBesideTheNameAlone(t *testing.T) {
	for _, c := range []struct {
		name, trigger string
		with, without []string
	}{
		{"no trigger", "", []string{"jobs consumer", "jobs producer"}, []string{"jobs producer"}},
		{"a trigger", fromJobs, []string{"jobs consumer", "jobs producer"}, []string{"jobs consumer", "jobs producer"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			grants := func(text string) []string {
				return gateGrants(gateUnit(t, gateBuilt(t, givenBy(t, text), "t"), "web"))
			}
			same(t, grants(namedBeside(c.trigger, onAWS+onManaged)), c.with)
			same(t, grants("entries: {web: {uses: [jobs]"+c.trigger+"}}\nresources: {jobs: {type: queue}}\n"+onOne(onAWS+onManaged)), c.without)
		})
	}
}

const (
	inStore = "{from: store, id: shop/token}"
	inEnv   = "{from: env}"
)

func withSecret(uses, secret, target string) string {
	return "entries: {web: {uses: [" + uses + "]}}\nsecrets: {token: " + secret + "}\n" + onOne(target)
}

func TestRefusedSecrets(t *testing.T) {
	store, undelivered := onT1.store("token"), onT1.undelivered("web", 0, "token")
	// The entry web provides what cli calls, and the target has cli alone.
	provider := func(placement string) string {
		return "entries: {web: {path: app, language: rust, uses: [token]}, cli: {path: app, language: rust}}\nsecrets: {token: {}}\n" +
			"seams: {Billing: {provider: web, callers: [cli]}}\n" + onOne(onPlain+", entries: {cli: container}, seams: {Billing: "+placement+"}")
	}
	judgeRefused(t, []refusedCase{
		{name: "from the environment, used", text: withSecret("token", inEnv, onPlain), want: []string{undelivered}, states: onT("built")},
		{name: "from the environment, not used", text: withSecret("", inEnv, onPlain), states: onT("usable")},
		{name: "from the environment, used on aws", text: withSecret("token", inEnv, onAWS), states: onT("usable")},
		{name: "from the environment, not used on aws", text: withSecret("", inEnv, onAWS), states: onT("usable")},
		{name: "from a store, used", text: withSecret("token", inStore, onPlain), want: []string{store, undelivered}, states: onT("built")},
		{name: "from a store, not used", text: withSecret("", inStore, onPlain), want: []string{store}, states: onT("built")},
		{name: "from a store, used on aws", text: withSecret("token", inStore, onAWS), want: []string{store}, states: onT("built")},
		{name: "from a store, not used on aws", text: withSecret("", inStore, onAWS), want: []string{store}, states: onT("built")},
		{name: "used by a provider that only its serving side is there for", text: provider("container"), want: []string{undelivered}, states: onT("built")},
		{name: "the same with no serving side", text: provider("inproc"), states: onT("usable")},
		{
			name: "used by an entry and its serving side",
			text: "entries: {web: {path: app, language: rust, uses: [token]}}\nsecrets: {token: {}}\nseams: {Billing: {}}\n" + onOne(onApart),
			want: []string{undelivered},
		},
	})
}

// twoOf is an entry that uses a and b, in this order or the other.
func twoOf(order, kind, a, b, target string) string {
	return "entries: {web: {uses: [" + order + "]}}\nresources: {a: {type: " + kind + a + "}, b: {type: " + kind + b + "}}\n" + onOne(target)
}

func TestRefusedSelectors(t *testing.T) {
	const lacks, rabbit, local, managed = "lacks entry web: two selector values", ", variant: rabbitmq", ", composition: oss-local", ", composition: cloud-managed"
	queues, buckets := onT1.selectors("web", "queue"), onT1.selectors("web", "bucket")
	const four = "resources: {a: {type: queue}, b: {type: queue, variant: rabbitmq}, c: {type: bucket}, d: {type: bucket, composition: cloud-managed}}\n"
	judgeRefused(t, []refusedCase{
		{name: "two queues of one engine", text: twoOf("a, b", "queue", "", "", onPlain), states: onT("usable")},
		{name: "two queues of two engines", text: twoOf("a, b", "queue", "", rabbit, onPlain), want: []string{queues}, states: onT(lacks)},
		{name: "the same in the other order", text: twoOf("b, a", "queue", "", rabbit, onPlain), want: []string{queues}, states: onT(lacks)},
		{name: "a local and a managed queue", text: twoOf("a, b", "queue", local, managed, onHybrid), want: []string{queues}, states: onT(lacks)},
		{name: "a local and a managed bucket", text: twoOf("a, b", "bucket", local, managed, onPlain), want: []string{buckets}, states: onT(lacks)},
		{name: "two managed queues on aws", text: twoOf("a, b", "queue", managed, managed, onAWS), states: onT("usable")},
		{name: "a local and a managed queue on aws", text: twoOf("a, b", "queue", local, managed, onAWS), want: []string{onT1.localEngine("a", "/resources/a/composition")}},
		{
			name: "queues and buckets of one entry",
			text: "entries: {web: {uses: [a, b, c, d]}}\n" + four + onOne(onPlain),
			want: []string{queues, buckets},
		},
		{
			name: "an entry and its serving side",
			text: "entries: {web: {path: app, language: rust, uses: [a, b, c, d]}}\nseams: {Billing: {}}\n" + four + onOne(onApart),
			want: []string{queues, buckets},
		},
		{
			name: "a serving side alone",
			text: "entries: {web: {path: app, language: rust, uses: [a, b]}, cli: {path: app, language: rust}}\nseams: {Billing: {provider: web, callers: [cli]}}\n" + four +
				onOne(onApart+", entries: {cli: container}"),
			want: []string{queues},
		},
		{
			name: "a serving side alone that is external",
			text: "entries: {web: {path: app, language: rust, uses: [a, b]}, cli: {path: app, language: rust}}\nseams: {Billing: {provider: web, callers: [cli]}}\n" + four +
				onOne(onExternal+", entries: {cli: container}"),
			want: []string{queues, onT1.wagon("external")},
		},
		{
			name:   "two engines in two entries",
			text:   "entries: {web: {uses: [a, c]}, worker: {uses: [b, d]}}\n" + four + onOne(onPlain),
			states: onT("usable"),
		},
	})
}
