package fate

import "strings"

// parts has for each row the least that makes it fire in a file that the old parser takes,
// as sections of a definition. A $ ends each id, so that two parts can stand in one file
// apart from each other, under ids of their own, or on the same entry, resource, wagon,
// secret and target. Some parts make other rows fire as well.
var parts = map[string]string{
	"entry-dockerfile":     "{entries: {api$: {path: a$, dockerfile: D}}}",
	"entry-runtime-target": "{entries: {api$: {path: a$, runtime_target: run}}}",
	"entry-env-file":       "{entries: {api$: {path: a$, env_file: .env}}}",

	"trigger-keys":             "{entries: {api$: {triggers: [{cron: {path: /tick, schedule: '* * * * *'}, http: {}}]}}}",
	"http-repeated":            "{entries: {api$: {triggers: [{http: {port: 80}}, {http: {port: 8.0e1}}]}}}",
	"http-repeated-otherwise":  "{entries: {api$: {triggers: [{http: {port: 80}}, {http: {port: 81}}]}}}",
	"queue-repeated":           "{entries: {api$: {uses: [jobs$], triggers: [{queue: {from: jobs$}}, {queue: {from: jobs$, batch: null}}]}}, resources: {jobs$: {type: queue}}}",
	"queue-repeated-otherwise": "{entries: {api$: {uses: [jobs$], triggers: [{queue: {from: jobs$}}, {queue: {from: jobs$, batch: 5}}]}}, resources: {jobs$: {type: queue}}}",
	"trigger-stream":           "{entries: {api$: {triggers: [{stream: {from: jobs$}}]}}, resources: {jobs$: {type: queue}}}",
	"http-path":                "{entries: {api$: {triggers: [{http: {path: /a}}]}}}",
	"http-public":              "{entries: {api$: {triggers: [{http: {public: true}}]}}}",
	"queue-from":               "{entries: {api$: {triggers: [{queue: {from: db$}}]}}, resources: {db$: {type: kv}, more$: {type: queue}}}",
	"queue-not-used":           "{entries: {api$: {triggers: [{queue: {from: jobs$}}]}}, resources: {jobs$: {type: queue}}}",
	"cron-path":                "{entries: {api$: {triggers: [{cron: {schedule: '* * * * *'}}]}}}",

	"wagon-path":                   "{entries: {api$: {path: a$}}, seams: {Render$: {path: a$}}}",
	"wagon-provider":               "{entries: {api$: {}, web$: {}}, seams: {Render$: {}}}",
	"wagon-dockerfile":             "{entries: {api$: {}}, seams: {Render$: {provider: api$, dockerfile: D}}}",
	"wagon-env-file":               "{entries: {api$: {}}, seams: {Render$: {provider: api$, env_file: .env}}}",
	"wagon-uses":                   "{entries: {api$: {}}, seams: {Render$: {provider: api$, uses: [db$]}}, resources: {db$: {type: kv}}}",
	"wagon-impl":                   "{entries: {api$: {}}, seams: {Render$: {provider: api$, impl: x}}}",
	"wagon-image-target":           "{entries: {api$: {}}, seams: {Render$: {provider: api$, impl: x, image_target: fn}}, targets: {dev$: {runtime: fargate, region: r, backend: {bucket: b, lock_table: l}, aws_profile: me, entries: {api$: container}, seams: {Render$: lambda}}}}",
	"wagon-image-target-elsewhere": "{entries: {api$: {}}, seams: {Render$: {provider: api$, image_target: fn}}}",

	"resource-stream":         "{resources: {db$: {type: stream}}}",
	"resource-llm":            "{resources: {db$: {type: llm}}}",
	"resource-by-id":          "{resources: {db$: {type: kv, composition: by-id}}}",
	"resource-kind":           "{resources: {db$: {type: db.sql, database: d, kind: postgres}}}",
	"resource-user":           "{resources: {db$: {type: kv, user: me}}}",
	"resource-password":       "{resources: {db$: {type: kv, password: marker}}}",
	"database-name":           "{resources: {db$: {type: db.sql, dbname: shop}}}",
	"database-name-elsewhere": "{resources: {db$: {type: kv, dbname: a}}}",
	"database-name-default":   "{resources: {db$: {type: db.sql}}}",
	"database-name-null":      "{resources: {db$: {type: db.sql, dbname: null}}}",
	"shared-type-name":        "{entries: {api$: {uses: [db$]}}, resources: {db$: {type: db.sql, database: a}, old$: {type: db.sql, database: b}}, targets: {prod$: {runtime: docker-compose}}}",
	"shared-type-value":       "{entries: {api$: {uses: [db$]}}, resources: {db$: {type: db.sql, database: a, composition: cloud-managed}, old$: {type: db.sql, database: b, composition: cloud-managed}}, targets: {dev$: {runtime: docker-compose, creds_passthrough: true, region: r, backend: {bucket: b, lock_table: l}, aws_profile: me, entries: {api$: container}}}}",

	"secret-from":             "{secrets: {key$: {from: vault}}}",
	"secret-path-environment": "{secrets: {key$: {from: env, path: KEY_OF$}}}",
	"secret-path-store":       "{secrets: {key$: {from: store, path: prod/key}}}",
	"secret-name-default":     "{entries: {api$: {uses: [key$]}}, secrets: {key$: {from: env}}, targets: {dev$: {runtime: fargate, region: r, backend: {bucket: b, lock_table: l}, aws_profile: me, entries: {api$: container}}}}",

	"runtime-fargate":            "{entries: {api$: {}}, targets: {dev$: {runtime: fargate, region: r, backend: {bucket: b, lock_table: l}, aws_profile: me, entries: {api$: container}}}}",
	"default-by-id":              "{targets: {dev$: {runtime: docker-compose, default_composition: by-id}}}",
	"override-by-id":             "{resources: {db$: {type: kv}}, targets: {dev$: {runtime: docker-compose, composition: {db$: by-id}}}}",
	"override-mode-by-id":        "{resources: {db$: {type: kv}}, targets: {dev$: {runtime: docker-compose, composition: {db$: {mode: by-id}}}}}",
	"override-kind":              "{resources: {jobs$: {type: queue}}, targets: {dev$: {runtime: docker-compose, composition: {jobs$: {mode: oss-local, kind: rabbitmq}}}}}",
	"override-kind-managed":      "{resources: {jobs$: {type: queue}}, targets: {dev$: {runtime: docker-compose, composition: {jobs$: {mode: cloud-managed, kind: rabbitmq}}}}}",
	"aws-profile":                "{targets: {dev$: {runtime: docker-compose, aws_profile: me}}}",
	"aws-profile-default":        "{resources: {db$: {type: kv, composition: cloud-managed}}, targets: {dev$: {runtime: docker-compose, creds_passthrough: true, region: r, backend: {bucket: b, lock_table: l}}}}",
	"backend-lacks":              "{targets: {dev$: {runtime: docker-compose, region: r, backend: {region: r, key: k}}}}",
	"backend-lacks-region":       "{targets: {dev$: {runtime: docker-compose, backend: {bucket: b, lock_table: l, region: r, key: k}}}}",
	"backend-defaults":           "{targets: {dev$: {runtime: docker-compose, region: r, backend: {bucket: b, lock_table: l}}}}",
	"target-vpc":                 "{targets: {dev$: {runtime: docker-compose, vpc: {}}}}",
	"target-cloud_map_namespace": "{targets: {dev$: {runtime: docker-compose, cloud_map_namespace: x}}}",
	"target-ecs_cluster_name":    "{targets: {dev$: {runtime: docker-compose, ecs_cluster_name: y}}}",

	"bucket-region": "{entries: {api$: {uses: [db$, jobs$]}}, resources: {db$: {type: bucket, composition: oss-local}, jobs$: {type: queue, composition: cloud-managed}}, targets: {dev$: {runtime: docker-compose, entries: {api$: container}}}}",
	"bucket-keys":   "{entries: {api$: {uses: [db$, hits$]}}, resources: {db$: {type: bucket, composition: oss-local}, hits$: {type: cache, composition: cloud-managed}}, targets: {dev$: {runtime: docker-compose, entries: {api$: container}}}}",

	"entry-lambda":            "{entries: {api$: {}}, targets: {dev$: {runtime: docker-compose, entries: {api$: lambda}}}}",
	"entry-batch":             "{entries: {api$: {}}, targets: {dev$: {runtime: docker-compose, entries: {api$: batch}}}}",
	"entry-left-out":          "{entries: {api$: {uses: [db$]}, web$: {}}, resources: {db$: {type: db.sql, database: d}}, targets: {dev$: {runtime: docker-compose, entries: {web$: container}}}}",
	"entries-default-fargate": "{entries: {api$: {}}, seams: {Render$: {provider: api$, impl: x}}, targets: {dev$: {runtime: fargate, region: r, backend: {bucket: b, lock_table: l}, aws_profile: me, seams: {Render$: container}}}}",
	"entries-default-compose": "{entries: {api$: {path: a$}}, seams: {Render$: {path: a$}}, targets: {dev$: {runtime: docker-compose}}}",
	"wagon-lambda":            "{entries: {api$: {}}, seams: {Render$: {provider: api$, impl: x}}, targets: {dev$: {runtime: docker-compose, entries: {api$: container}, seams: {Render$: lambda}}}}",
	"unknown-key":             "{entries: {api$: {nmae: x}}}",
}

// partOf returns the part of a row with an ending for its ids.
func partOf(row, ending string) string { return strings.ReplaceAll(parts[row], "$", ending) }
