package fate

// oneCase is a small file of the old format with exactly what the rows find in it.
type oneCase struct {
	name string
	text string
	// want has each finding as "row code pointer", in order.
	want []string
	// says has what the hint of the first finding holds.
	says []string
	// choose has what an author writes where an offer leaves it open, by the last key of
	// the place.
	choose map[string]any
}

// cases has at least one case for each row and for each branch of a row with a condition.
// Where a case isolates its row, the row's finding is the only one.
var cases = []oneCase{
	// What the format keeps.
	{name: "kept keys", text: `
name: shop
default_target: dev
output_dir: out
entries:
  api: {path: services/api, uses: [db, jobs, key], triggers: [{http: {port: 8000}}, {queue: {from: jobs}}]}
seams:
  Render: {service_name: render}
resources:
  db: {type: db.sql, composition: oss-local, database: shop}
  jobs: {type: queue}
secrets:
  key: {from: env, name: API_KEY}
targets:
  dev:
    runtime: docker-compose
    default_composition: oss-local
    region: eu-west-1
    entries: {api: container}
    seams: {Render: inproc}
    composition: {db: cloud-managed, jobs: {mode: oss-local}}
    creds_passthrough: false
    backend: {bucket: b, lock_table: l, region: r, key: k}
`},
	{name: "keys of this version", text: `
compose: compose.yaml
entries:
  api: {path: services/api, language: python, singleton: true, uses: [{resource: db, access: read}], triggers: [{cron: {path: /tick, schedule: "0 * * * *", timezone: UTC}}, {queue: {from: jobs, batch: 5}}]}
  web: {path: services/web, uses: [jobs]}
seams:
  Render: {provider: api, callers: [web], interface: a.b, function_stage: fn}
resources:
  db: {type: db.sql, database: x, variant: mysql, version: "8", extensions: [vector], size_gib: 5, settings: {url: DB}}
  files: {type: bucket, public_read: true, retention: 7d}
  jobs: {type: queue, max_message_bytes: 4}
secrets:
  key: {from: store, id: prod/key}
targets:
  prod: {runtime: aws, region: r, entries: {api: container}, composition: {db: {variant: postgres}}}
`, want: []string{"queue-not-used default-changed /entries/api/triggers/1/queue"}},
	{name: "nothing", text: "{}"},
	{name: "values that nothing judges", text: "{entries: [1], seams: x, resources: {a: 1}, secrets: null, targets: {t: [], u: {entries: 3, composition: 4, backend: 5}}}"},

	// What the old format took and this version judges by itself, once it is stated.
	{name: "no entry and no target", text: "{name: shop, entries: {}, targets: }"},
	{name: "ids of another form", text: "{entries: {Api: {}}, seams: {render: {}}, resources: {a.b: {type: kv}}, secrets: {TOK: {}}, targets: {Dev: {runtime: docker-compose}}}"},
	{name: "parts that hold nothing", text: "{name: null, entries: {api: null, web: {path: '', triggers: [{}, {cron: {schedule: '', path: /a, timezone: null}}, {queue: null}]}}, resources: {q: {type: queue, settings: {url: ''}}}, targets: {dev: {runtime: docker-compose, region: null}}}"},
	{name: "a name twice in uses", text: "{entries: {api: {uses: [q, db, q]}}, resources: {q: {type: queue}, db: {type: db.sql, database: d}}}"},
	{name: "a secret with the id of something else", text: "{entries: {api: {}}, resources: {db: {type: db.sql, database: d}}, secrets: {api: {}, db: {}}}"},
	{name: "a secret from a store that names no entry of it", text: "{secrets: {key: {from: store}, two: {from: store, name: A}}}"},
	{name: "a target that states nothing for a resource", text: "{resources: {q: {type: queue}}, targets: {dev: {runtime: docker-compose, composition: {q: {}}}}}"},
	{name: "a provider that is empty", text: "{entries: {api: {}, web: {}}, seams: {Render: {provider: null}, Embed: {provider: ''}}}"},
	{name: "a new key that names no entry", text: "{entries: {api: {}}, seams: {Render: {provider: api, callers: [gone]}}}"},
	{name: "a new key with an engine of a queue that is managed", text: "{resources: {q: {type: queue}}, targets: {dev: {runtime: docker-compose, region: eu-west-1, composition: {q: {mode: cloud-managed, variant: rabbitmq}}}}}"},

	// Entries.
	{name: "how an entry is built", text: "entries: {api: {path: a, dockerfile: Dockerfile, runtime_target: run, env_file: .env}}", want: []string{
		"entry-dockerfile moved /entries/api/dockerfile",
		"entry-runtime-target moved /entries/api/runtime_target",
		"entry-env-file moved /entries/api/env_file",
	}, says: []string{`"build.dockerfile"`, "compose file", `remove "dockerfile" here`}},
	{name: "a dockerfile that is empty", text: "entries: {api: {path: a, dockerfile: }}", want: []string{"entry-dockerfile moved /entries/api/dockerfile"}, says: []string{"holds nothing"}},

	// Triggers.
	{name: "http keys", text: "entries: {api: {triggers: [{http: {port: 80, path: /a, public: true}}]}}", want: []string{
		"http-path dropped /entries/api/triggers/0/http/path",
		"http-public dropped /entries/api/triggers/0/http/public",
	}},
	{name: "from names a database", text: "{entries: {api: {uses: [db], triggers: [{queue: {from: db}}]}}, resources: {db: {type: db.sql, database: a}, jobs: {type: queue}}}",
		want: []string{"queue-from changed /entries/api/triggers/0/queue/from"}, choose: map[string]any{"from": "jobs"}},
	{name: "from names nothing", text: "{entries: {api: {triggers: [{queue: {from: jobs}}]}}, resources: {more: {type: queue}}}",
		want: []string{"queue-from changed /entries/api/triggers/0/queue/from"}, choose: map[string]any{"from": "more"}},
	{name: "from is left out or empty", text: `entries: {api: {triggers: [{queue: {}}, {queue: {from: ""}}, {queue: }]}}`},
	{name: "a queue that is not used", text: "{entries: {api: {uses: [], triggers: [{queue: {from: jobs}}]}}, resources: {jobs: {type: queue}}}",
		want: []string{"queue-not-used default-changed /entries/api/triggers/0/queue"}, says: []string{"nothing has to change here"}},
	{name: "a queue that is used, in both forms", text: "{entries: {a: {uses: [jobs], triggers: [{queue: {from: jobs}}]}, b: {uses: [{resource: jobs}], triggers: [{queue: {from: jobs}}]}}, resources: {jobs: {type: queue}}}"},
	{name: "cron without a schedule", text: `entries: {api: {triggers: [{cron: {path: /tick}}, {cron: {timezone: UTC, path: /tick}}]}}`},
	{name: "one port in two spellings", text: `entries: {api: {triggers: [{http: {port: 8.0e1}}, {http: {port: 80}}]}}`,
		want: []string{"http-repeated changed /entries/api/triggers/1/http"}, says: []string{"which had no effect"}},
	{name: "cron without a path", text: `entries: {api: {triggers: [{cron: {schedule: "* * * * *"}}]}}`,
		want: []string{"cron-path changed /entries/api/triggers/0/cron"}, choose: map[string]any{"path": "/tick"}},
	{name: "cron with an empty path, and with nothing", text: `entries: {api: {triggers: [{cron: {schedule: "* * * * *", path: ""}}, {cron: }]}}`},
	{name: "a stream trigger", text: "entries: {api: {triggers: [{stream: {from: events, other: 1}}]}}",
		want: []string{"trigger-stream not-carried /entries/api/triggers/0/stream"}, says: []string{"remove the trigger"}},
	{name: "a second http trigger that states the same", text: "entries: {api: {triggers: [{http: {port: 80}}, {http: {port: 80}}]}}",
		want: []string{"http-repeated changed /entries/api/triggers/1/http"}, says: []string{"remove the repeat"}},
	{name: "a second http trigger with another port", text: "entries: {api: {triggers: [{http: {port: 80}}, {http: {port: 81}}]}}",
		want: []string{"http-repeated-otherwise changed /entries/api/triggers/1/http"}, says: []string{"which of the two stays?"}},
	{name: "a second trigger for a queue", text: "{entries: {api: {triggers: [{queue: {from: jobs}}, {queue: {from: more}}, {queue: {from: jobs}}]}}, resources: {jobs: {type: queue}, more: {type: queue}}}", want: []string{
		"queue-not-used default-changed /entries/api/triggers/0/queue",
		"queue-not-used default-changed /entries/api/triggers/1/queue",
		"queue-repeated changed /entries/api/triggers/2/queue",
	}},
	{name: "a second trigger for a queue with another batch", text: "{entries: {api: {uses: [jobs], triggers: [{queue: {from: jobs, batch: 1}}, {queue: {from: jobs}}]}}, resources: {jobs: {type: queue}}}",
		want: []string{"queue-repeated-otherwise changed /entries/api/triggers/1/queue"}},
	{name: "a trigger with two keys, cron first", text: `entries: {api: {triggers: [{cron: {schedule: "* * * * *", path: /a}, http: {}}]}}`,
		want: []string{"trigger-keys changed /entries/api/triggers/0"}, says: []string{`written first, "cron"`, `remove "http"`}},
	{name: "a trigger with two keys, http first", text: "entries:\n  api:\n    triggers:\n      - http: {}\n        cron: {schedule: \"* * * * *\", path: /a}\n",
		want: []string{"trigger-keys changed /entries/api/triggers/0"}, says: []string{`written first, "http"`, `remove "cron"`}},
	{name: "a trigger with two keys, in JSON", text: `{"entries": {"api": {"triggers": [{"cron": {"schedule": "* * * * *", "path": "/a"}, "http": {}}]}}}`,
		want: []string{"trigger-keys changed /entries/api/triggers/0"}, says: []string{`written first, "cron"`}},
	{name: "a trigger with two keys, one from a merge", text: "entries:\n  api:\n    triggers:\n      - <<: {http: {}}\n        cron: {schedule: \"* * * * *\", path: /a}\n",
		want: []string{"trigger-keys changed /entries/api/triggers/0"}, says: []string{"the first one written; an anchor"}},

	// Wagons.
	{name: "the path of the only entry", text: "{entries: {api: {path: a}}, seams: {Render: {path: ./a/}}}",
		want: []string{"wagon-path dropped /seams/Render/path"}, says: []string{`by "provider"`, `"api"`, "spelled in another way"}},
	{name: "the path of one entry of two", text: "{entries: {api: {path: a}, web: {path: w}}, seams: {Render: {path: a}}}",
		want: []string{"wagon-path dropped /seams/Render/path"}, says: []string{`by "provider"`, `under "callers"`}},
	{name: "the path of one entry of two, with callers", text: "{entries: {api: {path: a}, web: {path: w}}, seams: {Render: {path: a, callers: [web]}}}",
		want: []string{"wagon-path dropped /seams/Render/path"}},
	{name: "the path of several entries", text: "{entries: {api: {path: a}, web: {path: a}, z: {path: z}}, seams: {Render: {path: a}}}",
		want: []string{"wagon-path dropped /seams/Render/path"}, says: []string{"several entries", `"api" and "web"`}, choose: map[string]any{"provider": "api"}},
	{name: "the path of no entry", text: "{entries: {api: {path: a}, web: {path: w}}, seams: {Render: {path: b}}}",
		want: []string{"wagon-path dropped /seams/Render/path"}, says: []string{"no entry"}, choose: map[string]any{"provider": "api"}},
	{name: "a path and the provider that has it", text: "{entries: {api: {path: a}}, seams: {Render: {path: a, provider: api}}}",
		want: []string{"wagon-path dropped /seams/Render/path"}, says: []string{`remove "path"`}},
	{name: "a path and another provider", text: "{entries: {api: {path: a}, web: {path: w}}, seams: {Render: {path: a, provider: web}}}",
		want: []string{"wagon-path dropped /seams/Render/path"}, says: []string{"decide which holds"}},
	{name: "an empty path with one entry", text: `{entries: {api: {path: a}}, seams: {Render: {path: ""}}}`,
		want: []string{"wagon-path dropped /seams/Render/path"}, says: []string{"holds nothing"}},
	{name: "an empty path with several entries", text: `{entries: {api: {path: a}, web: {path: w}}, seams: {Render: {path: }}}`,
		want: []string{"wagon-path dropped /seams/Render/path"}, choose: map[string]any{"provider": "api"}},
	{name: "no path, and several entries", text: "{entries: {api: {path: a}, web: {path: w}}, seams: {Render: {}}}",
		want: []string{"wagon-provider changed /seams/Render"}, choose: map[string]any{"provider": "api"}},
	{name: "no path, and one entry", text: "{entries: {api: {path: a}}, seams: {Render: {}}}"},
	{name: "a wagon with its provider's dockerfile", text: "{entries: {api: {path: a, dockerfile: a/D}}, seams: {Render: {dockerfile: ./a/D}}}", want: []string{
		"entry-dockerfile moved /entries/api/dockerfile",
		"wagon-dockerfile dropped /seams/Render/dockerfile",
	}},
	{name: "a wagon with a dockerfile", text: "{entries: {api: {path: a}}, seams: {Render: {dockerfile: D}}}",
		want: []string{"wagon-dockerfile dropped /seams/Render/dockerfile"}, says: []string{"if the provider is built from the same one", "becomes an entry"}},
	{name: "a wagon with a build of its own", text: "{entries: {api: {path: a, dockerfile: A}}, seams: {Render: {dockerfile: D}}}", want: []string{
		"entry-dockerfile moved /entries/api/dockerfile",
		"wagon-dockerfile dropped /seams/Render/dockerfile",
	}},
	{name: "what a wagon no longer states", text: "{entries: {api: {path: a}}, seams: {Render: {env_file: .env, impl: x, image_target: fn, dockerfile: ''}}}", want: []string{
		"wagon-env-file dropped /seams/Render/env_file",
		"wagon-impl dropped /seams/Render/impl",
		"wagon-image-target-elsewhere dropped /seams/Render/image_target",
		"wagon-dockerfile dropped /seams/Render/dockerfile",
	}},
	{name: "a stage of a function", text: "{seams: {Render: {image_target: fn}, Embed: {image_target: fn}}, targets: {dev: {runtime: docker-compose, seams: {Render: container, Embed: lambda}}, prod: {runtime: fargate, aws_profile: x, entries: {api: container}, seams: {Render: lambda}}}}", want: []string{
		"wagon-image-target renamed /seams/Render/image_target",
		"wagon-image-target-elsewhere dropped /seams/Embed/image_target",
		"wagon-lambda value-renamed /targets/dev/seams/Embed",
		"runtime-fargate value-renamed /targets/prod/runtime",
		"aws-profile dropped /targets/prod/aws_profile",
		"wagon-lambda value-renamed /targets/prod/seams/Render",
	}, says: []string{`rename "image_target" to "function_stage"`}},
	{name: "a stage beside the same one", text: "{seams: {Render: {image_target: fn, function_stage: fn}}, targets: {p: {runtime: aws, seams: {Render: function}}}}",
		want: []string{"wagon-image-target renamed /seams/Render/image_target"}, says: []string{`remove "image_target"`}},
	{name: "a stage beside another", text: "{seams: {Render: {image_target: fn, function_stage: other}}, targets: {p: {runtime: aws, seams: {Render: function}}}}",
		want: []string{"wagon-image-target renamed /seams/Render/image_target"}, says: []string{"decide which holds"}},
	{name: "uses of a wagon that its provider lacks", text: "{entries: {api: {path: a, uses: [db]}}, seams: {Render: {uses: [db, files, key]}}, resources: {db: {type: db.sql, database: d}, files: {type: bucket}}, secrets: {key: {name: KEY}}}",
		want: []string{"wagon-uses dropped /seams/Render/uses"}, says: []string{`add "files" and "key" to "uses" of the entry "api"`}},
	{name: "uses of a wagon whose provider has none", text: "{entries: {api: {path: a}}, seams: {Render: {uses: [files]}}, resources: {files: {type: bucket}}}",
		want: []string{"wagon-uses dropped /seams/Render/uses"}},
	{name: "uses of a wagon that its provider has", text: "{entries: {api: {path: a, uses: [files]}}, seams: {Render: {uses: [files]}}, resources: {files: {type: bucket}}}",
		want: []string{"wagon-uses dropped /seams/Render/uses"}, says: []string{"the provider names all of it"}},
	{name: "uses of a wagon that is empty", text: "{entries: {api: {path: a}}, seams: {Render: {uses: []}}}", want: []string{"wagon-uses dropped /seams/Render/uses"}},
	{name: "uses of a wagon with no known provider", text: "{entries: {api: {path: a}, web: {path: a}}, seams: {Render: {provider: x, uses: [files]}}}", want: []string{"wagon-uses dropped /seams/Render/uses"}},

	{name: "uses of a wagon that name nothing readable", text: "{entries: {api: {path: a}}, seams: {Render: {uses: [1]}}}", want: []string{"wagon-uses dropped /seams/Render/uses"}, says: []string{`of the entry "api"`}},
	{name: "a path that is a number", text: "{entries: {api: {path: a}, web: {path: 5}}, seams: {Render: {path: 5}}}",
		want: []string{"wagon-path dropped /seams/Render/path"}, says: []string{"no entry"}, choose: map[string]any{"provider": "api"}},
	{name: "a path beside a provider that is empty", text: "{entries: {api: {path: a}, web: {path: w}}, seams: {Render: {path: a, provider: null}}}", want: []string{"wagon-path dropped /seams/Render/path"},
		says: []string{`replace "path" by "provider"`}},
	{name: "the path of an entry whose id is refused", text: "{entries: {Api_1: {path: a}, web: {path: w}}, seams: {Render: {path: a}}}",
		want: []string{"wagon-path dropped /seams/Render/path"}, says: []string{"correct the id first"}},

	// Resources.
	{name: "a queue that a wagon brings beside another", text: "{entries: {api: {uses: [jobs]}}, resources: {jobs: {type: queue}, q: {type: queue}}, seams: {Embed: {uses: [q]}}}", want: []string{
		"shared-type-name default-changed /resources/jobs", "wagon-uses dropped /seams/Embed/uses",
	}},
	{name: "uses of an id that is refused", text: "{entries: {api: {}}, seams: {Render: {uses: [KEY]}, Embed: {uses: [found]}}, resources: {found: {type: search}}, secrets: {KEY: {}}}", want: []string{
		"wagon-uses dropped /seams/Render/uses", "wagon-uses dropped /seams/Embed/uses",
	}, says: []string{`"uses" of the entry "api"`}},
	{name: "a stream that a wagon uses", text: "{entries: {api: {}}, seams: {Render: {uses: [events]}}, resources: {events: {type: stream}}}", want: []string{
		"wagon-uses dropped /seams/Render/uses", "resource-stream not-carried /resources/events/type",
	}, says: []string{`remove "uses"; what it names of a type that the format does not have goes with that resource, and is not added`}},
	{name: "a model that a wagon uses beside a cache", text: "{entries: {api: {path: a}}, seams: {Render: {provider: api, uses: [gpt, hits]}}, resources: {gpt: {type: llm}, hits: {type: cache}}}", want: []string{
		"wagon-uses dropped /seams/Render/uses", "resource-llm not-carried /resources/gpt/type",
	}, says: []string{`add "hits" to "uses"`, "goes with that resource"}},
	{name: "a stream that credentials are passed for", text: "{entries: {api: {}}, resources: {events: {type: stream, composition: cloud-managed}}, targets: {dev: {runtime: docker-compose, creds_passthrough: true, region: r, aws_profile: x, entries: {api: container}}}}", want: []string{
		"resource-stream not-carried /resources/events/type", "aws-profile dropped /targets/dev/aws_profile",
	}, says: []string{`"creds_passthrough"`, "decide what the target is for"}},
	{name: "a stream", text: "{entries: {api: {uses: [events, x]}, web: {triggers: [{stream: {from: events}}]}}, resources: {events: {type: stream}}, targets: {dev: {runtime: docker-compose, entries: {}, composition: {events: oss-local}}}}", want: []string{
		"trigger-stream not-carried /entries/web/triggers/0/stream",
		"resource-stream not-carried /resources/events/type",
	}},
	{name: "a model", text: "{entries: {api: {uses: [a, model, b, model]}}, resources: {model: {type: llm}}}", want: []string{"resource-llm not-carried /resources/model/type"}},
	{name: "by-id everywhere", text: "{resources: {db: {type: db.sql, database: d, composition: by-id}}, targets: {dev: {runtime: docker-compose, entries: {}, default_composition: by-id, composition: {db: by-id, q: {mode: by-id}, c: {mode: by-id, variant: redis}}}}}", want: []string{
		"resource-by-id not-carried /resources/db/composition",
		"default-by-id not-carried /targets/dev/default_composition",
		"override-by-id not-carried /targets/dev/composition/db",
		"override-mode-by-id not-carried /targets/dev/composition/q/mode",
		"override-mode-by-id not-carried /targets/dev/composition/c/mode",
	}},
	{name: "kind", text: "{resources: {db: {type: db.sql, database: d, kind: postgres}}}", want: []string{"resource-kind renamed /resources/db/kind"}, says: []string{`rename "kind" to "variant"`}},
	{name: "kind that holds nothing", text: `{resources: {a: {type: cache, kind: ""}, b: {type: bucket, kind: }}}`, want: []string{
		"resource-kind renamed /resources/a/kind", "resource-kind renamed /resources/b/kind",
	}, says: []string{`remove "kind"`}},
	{name: "kind that is no engine", text: "{resources: {db: {type: db.sql, database: d, kind: oracle}}}", want: []string{"resource-kind renamed /resources/db/kind"},
		says: []string{`"variant" takes the name of an engine`}, choose: map[string]any{"variant": "postgres"}},
	{name: "kind that is a number", text: "{resources: {db: {type: db.sql, database: d, kind: 5}}}", want: []string{"resource-kind renamed /resources/db/kind"}, choose: map[string]any{"variant": "postgres"}},
	{name: "kind beside the same variant", text: "{resources: {db: {type: db.sql, database: d, kind: postgres, variant: postgres}}}", want: []string{"resource-kind renamed /resources/db/kind"}, says: []string{`remove "kind"`}},
	{name: "kind beside another variant", text: "{resources: {db: {type: db.sql, database: d, kind: postgres, variant: mysql}}}", want: []string{"resource-kind renamed /resources/db/kind"}, says: []string{`"kind" and "variant" differ`}},
	{name: "an empty kind beside a variant", text: "{resources: {db: {type: db.sql, database: d, kind: '', variant: mysql}}}", want: []string{"resource-kind renamed /resources/db/kind"}, says: []string{"as its default"}},
	{name: "credentials", text: "{resources: {db: {type: db.sql, database: d, user: me, password: marker}}}", want: []string{
		"resource-user dropped /resources/db/user", "resource-password dropped /resources/db/password",
	}},

	// The name of a database, by what is written.
	{name: "no dbname", text: "{resources: {db: {type: db.sql}}}", want: []string{"database-name-default default-changed /resources/db"}, says: []string{`state "database" as "caravan"`}},
	{name: "dbname", text: "{resources: {db: {type: db.sql, dbname: shop}}}", want: []string{"database-name renamed /resources/db/dbname"}, says: []string{`rename "dbname" to "database"`}},
	{name: "an empty dbname", text: `{resources: {db: {type: db.sql, dbname: ""}}}`, want: []string{
		"database-name-default default-changed /resources/db", "database-name renamed /resources/db/dbname",
	}},
	{name: "a null dbname", text: `{resources: {db: {type: db.sql, dbname: ~}}}`, want: []string{
		"database-name-null default-changed /resources/db", "database-name renamed /resources/db/dbname",
	}, choose: map[string]any{"database": "null"}},
	{name: "a dbname that is a number", text: `{resources: {db: {type: db.sql, dbname: 0x2a}}}`, want: []string{"database-name renamed /resources/db/dbname"},
		says: []string{"put its value in quotes"}, choose: map[string]any{"database": "0x2a"}},
	{name: "a dbname that is true", text: `{resources: {db: {type: db.sql, dbname: true}}}`, want: []string{"database-name renamed /resources/db/dbname"},
		says: []string{"put its value in quotes"}, choose: map[string]any{"database": "true"}},
	{name: "a dbname of two lines", text: `{resources: {db: {type: db.sql, dbname: "a\nb"}}}`, want: []string{"database-name renamed /resources/db/dbname"},
		says: []string{"text on one line"}, choose: map[string]any{"database": "a"}},
	{name: "dbname beside the same database", text: `{resources: {db: {type: db.sql, dbname: a, database: a}}}`, want: []string{"database-name renamed /resources/db/dbname"}, says: []string{`remove "dbname"`}},
	{name: "dbname beside another database", text: `{resources: {db: {type: db.sql, dbname: marker, database: other}}}`, want: []string{"database-name renamed /resources/db/dbname"}, says: []string{"differ"}},
	{name: "dbname beside a number", text: `{resources: {db: {type: db.sql, dbname: "42", database: 42}}}`, want: []string{"database-name renamed /resources/db/dbname"}, says: []string{"decide which holds"}},
	{name: "a number beside a database", text: `{resources: {db: {type: db.sql, dbname: 42, database: "42"}}}`, want: []string{"database-name renamed /resources/db/dbname"},
		says: []string{"not known to say the same"}, choose: map[string]any{"database": "42"}},
	{name: "an empty dbname beside the old default", text: `{resources: {db: {type: db.sql, dbname: "", database: caravan}}}`, want: []string{"database-name renamed /resources/db/dbname"}, says: []string{`remove "dbname"`}},
	{name: "an empty dbname beside a database", text: `{resources: {db: {type: db.sql, dbname: "", database: a}}}`, want: []string{"database-name renamed /resources/db/dbname"}, says: []string{`as "caravan"`}},
	{name: "a null dbname beside a database", text: `{resources: {db: {type: db.sql, dbname: null, database: a}}}`, want: []string{"database-name renamed /resources/db/dbname"},
		says: []string{"is not known"}, choose: map[string]any{"database": "null"}},
	{name: "dbname of a bucket", text: `{resources: {files: {type: bucket, dbname: a}}}`, want: []string{"database-name-elsewhere dropped /resources/files/dbname"}},

	// Unknown keys.
	{name: "unknown keys", text: `
Caravan: "0.1"
version: 1
entries: {api: {nmae: x, triggers: [{http: {tls: marker}}, {queue: {rate: 1}}, {cron: {path: /a, zone: 1}}, {tick: 1}, {http: {port: 5}, tick: 1}]}}
seams: {Render: {note: marker}}
resources: {files: {type: bucket, acl: marker}}
secrets: {key: {name: K, valeu: marker}}
targets: {dev: {runtime: docker-compose, entries: {}, tags: 1, region: r, backend: {bucket: b, lock_table: l, region: r, key: k, encrypt: 1}, composition: {files: {size: 1}, db: {mode: oss-local, size: 1}}}}
`, want: []string{
		"unknown-key unknown-key /Caravan",
		"unknown-key unknown-key /version",
		"unknown-key unknown-key /entries/api/nmae",
		"unknown-key unknown-key /entries/api/triggers/0/http/tls",
		"unknown-key unknown-key /entries/api/triggers/1/queue/rate",
		"unknown-key unknown-key /entries/api/triggers/2/cron/zone",
		"unknown-key unknown-key /entries/api/triggers/3/tick",
		"http-repeated-otherwise changed /entries/api/triggers/4/http",
		"unknown-key unknown-key /entries/api/triggers/4/tick",
		"unknown-key unknown-key /seams/Render/note",
		"unknown-key unknown-key /resources/files/acl",
		"unknown-key unknown-key /secrets/key",
		"unknown-key unknown-key /targets/dev/tags",
		"unknown-key unknown-key /targets/dev/backend/encrypt",
		"unknown-key unknown-key /targets/dev/composition/files/size",
		"unknown-key unknown-key /targets/dev/composition/db/size",
	}, says: []string{`the key for the version is "caravan"`}},

	// Secrets.
	{name: "a secret from elsewhere", text: "{secrets: {key: {from: vault}, k2: {from: }}}", want: []string{
		"secret-from not-carried /secrets/key/from", "secret-from not-carried /secrets/k2/from",
	}, says: []string{`"env"`, `"store"`}, choose: map[string]any{"id": "prod/key"}},
	{name: "the path of a secret", text: "{secrets: {key: {from: env, path: API_KEY}, k2: {path: OTHER_KEY}}}", want: []string{
		"secret-path-environment renamed /secrets/key/path", "secret-path-environment renamed /secrets/k2/path",
	}, says: []string{`rename "path" to "name"`}},
	{name: "a path that is no setting name", text: "{secrets: {key: {from: env, path: prod/key}}}", want: []string{"secret-path-environment renamed /secrets/key/path"},
		says: []string{"takes a setting name"}, choose: map[string]any{"name": "API_KEY"}},
	{name: "a path beside a name", text: "{secrets: {a: {path: X, name: X}, b: {path: X, name: Y}, c: {path: '', name: Y}, d: {path: 1, name: Y}}}", want: []string{
		"secret-path-environment renamed /secrets/a/path", "secret-path-environment renamed /secrets/b/path",
		"secret-path-environment renamed /secrets/c/path", "secret-path-environment renamed /secrets/d/path",
	}, choose: map[string]any{"name": "Z"}},
	{name: "the path of a secret in a store", text: "{secrets: {key: {from: store, path: prod/key}}}", want: []string{"secret-path-store renamed /secrets/key/path"}, says: []string{`rename "path" to "id"`}},
	{name: "a store's path in other forms", text: "{secrets: {a: {from: store, path: 5}, b: {from: store, path: ''}, c: {from: store, path: x, id: x}, d: {from: store, path: x, id: y}, e: {from: store, path: , id: y}}}", want: []string{
		"secret-path-store renamed /secrets/a/path", "secret-path-store renamed /secrets/b/path", "secret-path-store renamed /secrets/c/path",
		"secret-path-store renamed /secrets/d/path", "secret-path-store renamed /secrets/e/path",
	}, says: []string{"in quotes"}, choose: map[string]any{"id": "5"}},
	{name: "a path from elsewhere", text: "{secrets: {key: {from: vault, path: a/b}}}", want: []string{
		"secret-from not-carried /secrets/key/from", "secret-path-store renamed /secrets/key/path",
	}},
	{name: "a secret delivered under its id", text: "{entries: {api: {uses: [api-key, OTHER]}}, secrets: {api-key: {}, OTHER: {}, unused: {}}, targets: {p: {runtime: fargate, entries: {api: container}, aws_profile: x}}}", want: []string{
		"secret-name-default default-changed /secrets/api-key", "runtime-fargate value-renamed /targets/p/runtime", "aws-profile dropped /targets/p/aws_profile",
	}, says: []string{`"API_KEY"`}},
	{name: "an empty path delivered under its id", text: "{entries: {api: {uses: [key]}}, secrets: {key: {from: env, path: ''}}, targets: {p: {runtime: fargate, entries: {api: container}, aws_profile: x}}}", want: []string{
		"secret-name-default default-changed /secrets/key", "secret-path-environment renamed /secrets/key/path", "runtime-fargate value-renamed /targets/p/runtime", "aws-profile dropped /targets/p/aws_profile",
	}},
	{name: "a secret with a name, an id, or no delivery", text: "{entries: {api: {uses: [a, b, c]}, web: {uses: [d]}}, secrets: {a: {name: A}, b: {id: x}, c: {from: store}, d: {}}, targets: {p: {runtime: docker-compose, entries: {api: container, web: container}}, q: {runtime: aws, entries: {api: container, web: container}}}}"},

	// Targets.
	{name: "fargate", text: "{targets: {p: {runtime: fargate}}}", want: []string{"aws-profile-default default-changed /targets/p", "runtime-fargate value-renamed /targets/p/runtime"}},
	{name: "a profile", text: "{targets: {dev: {runtime: docker-compose, aws_profile: me}}}", want: []string{"aws-profile dropped /targets/dev/aws_profile"}, says: []string{"AWS_PROFILE"}},
	{name: "an empty profile", text: "{targets: {dev: {runtime: docker-compose, aws_profile: '', creds_passthrough: true}}}", want: []string{
		"aws-profile-default default-changed /targets/dev", "aws-profile dropped /targets/dev/aws_profile",
	}, says: []string{"AWS_PROFILE=caravan-poc"}},
	{name: "credentials passed in every spelling", text: "{targets: {a: {runtime: docker-compose, creds_passthrough: true}, b: {runtime: docker-compose, creds_passthrough: yes}, c: {runtime: docker-compose, creds_passthrough: on}, d: {runtime: docker-compose, creds_passthrough: no}, e: {runtime: docker-compose}}}", want: []string{
		"aws-profile-default default-changed /targets/a", "aws-profile-default default-changed /targets/b", "aws-profile-default default-changed /targets/c",
	}},
	{name: "a backend that lacks everything", text: "{targets: {dev: {runtime: docker-compose, backend: {}}}}", want: []string{
		"backend-lacks-region changed /targets/dev", "backend-lacks changed /targets/dev/backend", "backend-defaults default-changed /targets/dev/backend",
	}, says: []string{`state "region"`}, choose: map[string]any{"bucket": "b", "lock_table": "l", "region": "r"}},
	{name: "a backend with its defaults", text: "{targets: {dev: {runtime: docker-compose, region: r, backend: {bucket: b, lock_table: l}}}}", want: []string{"backend-defaults default-changed /targets/dev/backend"}},
	{name: "a backend without a bucket", text: "{targets: {dev: {runtime: docker-compose, region: r, backend: {lock_table: l, region: r, key: k}}}}", want: []string{"backend-lacks changed /targets/dev/backend"}, choose: map[string]any{"bucket": "b"}},
	{name: "a backend whose target has no region", text: "{targets: {dev: {runtime: docker-compose, backend: {bucket: b, lock_table: l, region: r, key: k}}}}", want: []string{"backend-lacks-region changed /targets/dev"}, choose: map[string]any{"region": "r"}},
	{name: "a backend that was checked", text: "{targets: {a: {runtime: docker-compose, creds_passthrough: true, aws_profile: x, backend: {}}, b: {runtime: aws, backend: {}}}}", want: []string{"aws-profile dropped /targets/a/aws_profile"}},
	{name: "what a target never had", text: "{targets: {p: {runtime: aws, vpc: {}, cloud_map_namespace: x, ecs_cluster_name: y}}}", want: []string{
		"target-vpc unknown-key /targets/p/vpc", "target-cloud_map_namespace unknown-key /targets/p/cloud_map_namespace", "target-ecs_cluster_name unknown-key /targets/p/ecs_cluster_name",
	}},

	// Engines on a target.
	{name: "an engine that nothing reads", text: `
resources: {q: {type: queue}, b: {type: bucket, composition: cloud-managed}, d: {type: queue}}
targets:
  dev:
    runtime: docker-compose
    default_composition: cloud-managed
    composition: {q: {mode: cloud-managed, kind: rabbitmq}, b: {kind: minio}, d: {kind: rabbitmq}}
`, want: []string{
		"override-kind-managed dropped /targets/dev/composition/q/kind",
		"override-kind-managed dropped /targets/dev/composition/b/kind",
		"override-kind-managed dropped /targets/dev/composition/d/kind",
	}, says: []string{`remove "kind"`}},
	{name: "an engine that is read", text: `
resources: {q: {type: queue}, b: {type: bucket, composition: oss-local}, d: {type: queue}, db: {type: db.sql, database: d}}
targets:
  dev:
    runtime: docker-compose
    default_composition: cloud-managed
    composition: {q: {mode: oss-local, kind: rabbitmq}, b: {kind: minio}, db: {mode: cloud-managed, kind: postgres}}
  two:
    runtime: docker-compose
    composition: {d: {kind: ""}}
`, want: []string{
		"override-kind renamed /targets/dev/composition/q/kind",
		"override-kind renamed /targets/dev/composition/b/kind",
		"override-kind renamed /targets/dev/composition/db/kind",
		"override-kind renamed /targets/two/composition/d/kind",
	}, says: []string{`rename "kind" to "variant"`}},

	{name: "an empty engine beside a variant, and nothing else", text: "{resources: {q: {type: queue}}, targets: {dev: {runtime: docker-compose, composition: {q: {kind: '', variant: rabbitmq}}}}}",
		want: []string{"override-kind renamed /targets/dev/composition/q/kind"}, says: []string{`which is "kind" and "variant" alone`}},

	// Placements.
	{name: "an entry placed lambda on fargate", text: "{targets: {p: {runtime: fargate, aws_profile: x, entries: {api: lambda, web: container}}}}", want: []string{
		"runtime-fargate value-renamed /targets/p/runtime", "aws-profile dropped /targets/p/aws_profile", "entry-lambda not-carried /targets/p/entries/api",
	}},
	{name: "an entry placed batch on aws", text: "{targets: {p: {runtime: aws, entries: {api: batch, web: container}}}}", want: []string{"entry-batch not-carried /targets/p/entries/api"}, says: []string{"remove the entry from the map"}},
	{name: "the last entries of a map", text: "{targets: {p: {runtime: aws, entries: {api: batch, web: lambda}}}}", want: []string{
		"entry-batch not-carried /targets/p/entries/api", "entry-lambda not-carried /targets/p/entries/web",
	}, says: []string{"keep the map", "an empty map is refused", "every entry is deployed"}, choose: map[string]any{"api": "container", "web": "container"}},
	{name: "an entry placed lambda on docker-compose", text: "{targets: {dev: {runtime: docker-compose, entries: {api: lambda}}}}", want: []string{"entry-lambda not-carried /targets/dev/entries/api"}, says: []string{`write "container"`}},
	{name: "an entry placed lambda with a wagon", text: "{entries: {api: {path: a}}, seams: {Render: {path: a}}, targets: {dev: {runtime: docker-compose, entries: {api: lambda}, seams: {Render: container}}}}", want: []string{
		"wagon-path dropped /seams/Render/path", "entry-lambda not-carried /targets/dev/entries/api",
	}},
	{name: "an entry placed lambda on nothing", text: "{targets: {dev: {entries: {api: lambda}}}}", want: []string{"entry-lambda not-carried /targets/dev/entries/api"}},
	{name: "an entry left out", text: `
entries: {api: {path: a, uses: [db]}, web: {path: w}, kv: {path: k, uses: [store]}, job: {path: j, uses: [{resource: db}]}, on: {path: o, uses: [db]}}
resources: {db: {type: db.sql, database: d}, store: {type: kv}}
targets: {dev: {runtime: docker-compose, entries: {on: container}}, p: {runtime: aws, entries: {on: container}}}
`, want: []string{"entry-left-out default-changed /targets/dev/entries", "entry-left-out default-changed /targets/dev/entries"}, says: []string{`list it as "container"`}},
	{name: "an entry left out on fargate", text: "{entries: {api: {uses: [db]}, web: {}}, resources: {db: {type: db.sql, database: d}}, targets: {p: {runtime: fargate, aws_profile: x, entries: {web: container}}}}", want: []string{
		"runtime-fargate value-renamed /targets/p/runtime", "aws-profile dropped /targets/p/aws_profile",
	}},
	{name: "no map on fargate", text: "{entries: {api: {}}, targets: {p: {runtime: fargate, aws_profile: x}}}", want: []string{
		"entries-default-fargate default-changed /targets/p", "runtime-fargate value-renamed /targets/p/runtime", "aws-profile dropped /targets/p/aws_profile",
	}},
	{name: "no map on aws", text: "{entries: {api: {path: a}}, seams: {Render: {}}, targets: {p: {runtime: aws}}}"},
	{name: "no map on docker-compose", text: "{entries: {api: {path: ./a}, web: {path: w}}, seams: {Render: {path: a}}, targets: {dev: {runtime: docker-compose}}}", want: []string{
		"wagon-path dropped /seams/Render/path", "entries-default-compose default-changed /targets/dev",
	}},
	{name: "no map on docker-compose, and the only entry", text: "{entries: {api: {path: a}}, seams: {Render: {}}, targets: {dev: {runtime: docker-compose}}}", want: []string{"entries-default-compose default-changed /targets/dev"}},
	{name: "no map on docker-compose, and no wagon", text: "{entries: {api: {path: a}}, targets: {dev: {runtime: docker-compose}}}"},
	{name: "a wagon placed lambda", text: "{targets: {p: {runtime: aws, seams: {Render: lambda}}, dev: {runtime: docker-compose, seams: {Render: lambda}}}}", want: []string{
		"wagon-lambda value-renamed /targets/p/seams/Render", "wagon-lambda value-renamed /targets/dev/seams/Render",
	}, says: []string{`write "function"`}},

	// Several resources of one type.
	{name: "a local bucket beside a managed queue", text: "{entries: {api: {uses: [photos, jobs]}}, resources: {photos: {type: bucket}, jobs: {type: queue, composition: cloud-managed}}, targets: {dev: {runtime: docker-compose}}}", want: []string{
		"bucket-region default-changed /targets/dev", "bucket-keys default-changed /targets/dev",
	}, says: []string{`state "us-east-1" as the "region" of this target to keep what the entry got, since Caravan gives it no region now; a queue in another region needs that region here instead, and "region" can stay out where whoever runs the compose file supplies "AWS_REGION"`}},
	{name: "the same with a region", text: "{entries: {api: {uses: [photos, jobs]}}, resources: {photos: {type: bucket}, jobs: {type: queue, composition: cloud-managed}}, targets: {dev: {runtime: docker-compose, region: eu-west-1}}}", want: []string{
		"bucket-region default-changed /targets/dev", "bucket-keys default-changed /targets/dev",
	}, says: []string{"a managed queue needs the region that it is in, so nothing has to change here where that is the one that this target states"}},
	{name: "the same with the region of the engine", text: "{entries: {api: {uses: [photos, jobs]}}, resources: {photos: {type: bucket}, jobs: {type: queue, composition: cloud-managed}}, targets: {dev: {runtime: docker-compose, region: us-east-1}}}", want: []string{"bucket-keys default-changed /targets/dev"},
		says: []string{"if your code connects to the local engine directly, configure that client separately; no edit of the definition restores these two settings for this entry"}},
	{name: "the same with a backend and no region", text: "{entries: {api: {uses: [photos, jobs]}}, resources: {photos: {type: bucket}, jobs: {type: queue, composition: cloud-managed}}, targets: {dev: {runtime: docker-compose, backend: {bucket: b, lock_table: l, region: r, key: k}}}}", want: []string{
		"backend-lacks-region changed /targets/dev", "bucket-region default-changed /targets/dev", "bucket-keys default-changed /targets/dev",
	}, choose: map[string]any{"region": "eu-west-1"}},
	{name: "two databases, one in use", text: "{entries: {api: {uses: [db]}}, resources: {db: {type: db.sql, database: a}, old: {type: db.sql, database: b}}}", want: []string{"shared-type-name default-changed /resources/db"},
		says: []string{`"url" as "DATABASE_URL"`, `("api")`}},
	{name: "two databases with the name restored", text: "{entries: {api: {uses: [db]}}, resources: {db: {type: db.sql, database: a, settings: {url: DATABASE_URL}}, old: {type: db.sql, database: b}}, targets: {dev: {runtime: docker-compose, entries: {api: container}, creds_passthrough: yes, aws_profile: x, default_composition: cloud-managed}}}", want: []string{
		"shared-type-value default-changed /resources/db", "aws-profile dropped /targets/dev/aws_profile",
	}, says: []string{`the resource "old"`}},
	{name: "two databases with another name", text: "{entries: {api: {uses: [db]}}, resources: {db: {type: db.sql, database: a, settings: {url: DB}}, old: {type: db.sql, database: b}}}", want: []string{"shared-type-name default-changed /resources/db"}, says: []string{"decide which names"}},
	{name: "two databases, both in one entry", text: "{entries: {api: {uses: [a, b]}, web: {uses: [a]}}, resources: {a: {type: db.sql, database: a}, b: {type: db.sql, database: b}}}", want: []string{
		"shared-type-name default-changed /resources/a", "shared-type-name default-changed /resources/b",
	}, says: []string{"decide which resource"}},
	{name: "a queue in use and one of a trigger", text: "{entries: {api: {uses: [a], triggers: [{queue: {from: b}}]}}, resources: {a: {type: queue}, b: {type: queue}}}", want: []string{
		"queue-not-used default-changed /entries/api/triggers/0/queue", "shared-type-name default-changed /resources/a",
	}},
	{name: "two buckets, managed and local", text: "{entries: {api: {uses: [a]}, web: {uses: [b]}}, resources: {a: {type: bucket, composition: cloud-managed, settings: {}}, b: {type: bucket}}, targets: {dev: {runtime: docker-compose, entries: {api: container, web: container}}}}", want: []string{
		"shared-type-name default-changed /resources/a", "shared-type-name default-changed /resources/b",
	}},
	{name: "two stores of keys", text: "{entries: {api: {uses: [a, b]}}, resources: {a: {type: kv}, b: {type: kv}}}"},
}
