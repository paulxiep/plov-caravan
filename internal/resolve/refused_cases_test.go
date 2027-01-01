package resolve

import "strings"

const (
	kept    = ", region: r, backend: {bucket: b, lock_table: l}"
	onCloud = "runtime: aws, default_composition: cloud-managed" + kept
	// eachService is a service for each of a to d: a runs twice and shows another port than 81, and
	// the port of b is a variable.
	eachService = "services: {a: {image: x, scale: 2, expose: [80]}, b: {image: x, expose: ['${P}']}, c: {image: x}, d: {image: x}}\n"
)

// refusedCases are definitions whose fixes lead to what is refused, or that are refused and
// whose ways out lead to other findings, for each lead that no other case shows.
var refusedCases = func() []inputCase {
	// Every entry asks for something that an "aws" target does not have, and a provides the
	// wagons that are placed there. The target has none of it until an entry a is on it.
	everything := func(target string) string {
		return head + `entries:
  a: {path: a, language: rust, singleton: true, uses: [k, l, {resource: f, access: read}], triggers: [{http: {port: 81}}, {queue: {from: q, batch: 5}}, {cron: {schedule: "0 9 * * 1", path: /x}}]}
  b: {path: b, language: go, triggers: [{http: {}}]}
  c: {path: c, language: python}
  d: {path: a, language: kotlin}
resources: {f: {type: bucket}, q: {type: queue}}
` + twoSecrets + target
	}
	placed := func(provider, more, placement string) string {
		return "seams: {W: {provider: " + provider + more + "}}\ntargets: {t: {" + onCloud + ", seams: {No: " + placement + "}}}\n"
	}
	languages := "entries: {go: {path: p, language: go}, rs: {path: p, language: rust}, py: {path: p, language: python}, kt: {path: p, language: kotlin}, far: {path: q, language: rust}}\n"
	twice := func(wagon, on string) string {
		return "seams: {W: {" + wagon + "}}\ntargets: {t: {" + onCloud + ", seams: {W: " + on + "}}, u: {" + onCloud + ", seams: {W: " + on + "}}}\n"
	}
	services := "services: {go: {image: x}, rs: {image: x}, py: {image: x}, kt: {image: x}, far: {image: x}}\n"
	queues := "resources: {q: {type: queue, variant: rabbitmq}, r: {type: queue}, f: {type: bucket, composition: cloud-managed}, g: {type: bucket}}\n"

	out := []inputCase{
		{name: "no entry, where each asks for something", text: everything("seams: {W: {provider: a, callers: [d], service_name: a}}\ntargets: {t: {" + onCloud + ", entries: {}, seams: {W: container}}}\n"), compose: eachService},
		{name: "no entry, where one has no language and no service", text: head + "entries: {a: {path: a}}\nseams: {W: {}}\ntargets: {t: {" + onCloud + ", entries: {}}}\n", compose: "services: {b: {image: x}}\n"},
		{name: "no entry, where a caller has no language", text: head + "entries: {a: {path: p}, b: {path: p, language: rust}}\nseams: {W: {provider: b, callers: [a]}}\ntargets: {t: {" + onCloud + ", entries: {}, seams: {W: container}}}\n", compose: eachService},
		{name: "no entry, where the file includes another", text: everything("targets: {t: {" + onCloud + ", entries: {}}}\n"), compose: "include: [o.yaml]\nservices: {b: {image: x, expose: ['${P}']}}\n"},
		{name: "a key that becomes an entry, which asks for something", text: everything("targets: {t: {" + onCloud + ", entries: {no: container}}}\n"), compose: eachService},
		{name: "a key that becomes an entry, which takes what is not delivered", text: everything("targets: {t: {" + onCompose + ", entries: {no: container}}}\n"), compose: eachService},
		{name: "an entry of someone else, which asks for something", text: everything("targets: {t: {" + onCompose + ", entries: {a: external, b: external}}}\n"), compose: eachService},
		{name: "a wagon of someone else, with no file", text: head + "entries: {a: {path: a, language: rust}}\nseams: {W: {callers: []}}\ntargets: {t: {" + onCloud + ", entries: {}, seams: {W: external}}}\n"},

		{name: "providers of a wagon that is a function", text: head + languages + twice("provider: no, callers: [go, kt], function_stage: f", "function"), compose: services},
		{name: "providers of a wagon that is called from outside", text: head + languages + twice("provider: no, callers: [far, kt], interface: i", "container"), compose: services},
		{name: "callers of a wagon that is a function", text: head + languages + twice("provider: rs, callers: [no], function_stage: f", "function"), compose: services},
		{name: "callers that are left for their language", text: head + languages + "seams: {W: {provider: rs, interface: i, function_stage: f}}\ntargets: {t: {" + onCloud + ", seams: {W: function}}, u: {" + onCompose + "}}\n", compose: services},
		{name: "callers that are left for their language, with two settings", text: head + "entries: {a: {path: a, language: rust, uses: [k, l]}, b: {path: b, language: kotlin}}\n" + twoSecrets +
			"seams: {W: {provider: a, callers: [b], interface: i}}\ntargets: {t: {" + onCompose + ", entries: {b: container}, seams: {W: container}}, u: {" + onCompose + ", entries: {b: container}, seams: {W: container}}}\n", compose: eachService},
		{name: "a provider on no target, which asks for something", text: head + "entries: {a: {path: a, language: rust, uses: [q, r, {resource: f, access: read}]}, b: {}}\n" + queues +
			"seams: {W: {provider: no, callers: []}}\ntargets: {t: {" + onCompose + ", entries: {b: container}, seams: {W: container}}}\n", compose: eachService},

		{name: "a volume that two items name", text: head + "entries: {a: {uses: [{resource: v, access: mount}, v]}}\nresources: {v: {type: volume, size_gib: 1}}\ntargets: {t: {" + onCompose + "}, u: {" + onCompose + "}}\n", compose: eachService},
		{name: "a function on a target that has none", text: head + "entries: {a: {language: rust}}\nseams: {W: {callers: [], function_stage: f}}\ntargets: {t: {" + onCompose + ", seams: {W: function}}}\n", compose: eachService},
		{name: "a managed resource that brings a setting", text: head + "entries: {c: {uses: [k, q]}}\nresources: {q: {type: queue}}\nsecrets: {k: {name: QUEUE_URL}}\ntargets: {t: {runtime: aws" + kept + "}}\n", compose: eachService},

		{name: "a queue with several messages that is none", text: head + "entries: {a: {uses: [r], triggers: [{queue: {from: no, batch: 5}}]}}\n" + queues + composeOnly, compose: eachService},
		{name: "a use that brings another engine", text: head + "entries: {a: {uses: [r, no]}}\n" + queues + composeOnly, compose: eachService},
		{name: "a variant that brings another engine", text: head + "entries: {a: {uses: [q, s]}}\nresources: {q: {type: queue, variant: rabbitmq}, s: {type: queue, variant: minio}}\ntargets: {t: {" + onCompose + "}, u: {" + onCompose + "}}\n", compose: eachService},
		{name: "a variant on a target that brings another engine", text: head + "entries: {a: {uses: [q, r]}}\n" + queues + "targets: {t: {" + onCompose + ", composition: {r: {variant: minio}}}}\n", compose: eachService},
		{name: "a key that brings another engine", text: head + "entries: {a: {uses: [q, r]}}\nresources: {q: {type: queue, variant: rabbitmq}, r: {type: queue, variant: rabbitmq}}\ntargets: {t: {" + onCompose + ", composition: {no: {variant: redis-streams}}}}\n", compose: eachService},
		{name: "a key that becomes an entry with two engines", text: head + "entries: {a: {uses: [q, r]}}\n" + queues + "targets: {t: {" + onCompose + ", entries: {no: container}}}\n", compose: eachService},
		{name: "a key that becomes a resource which is local", text: head + "entries: {a: {}}\n" + queues + "targets: {t: {" + onCloud + ", composition: {no: oss-local}}}\n", compose: eachService},
		{name: "a key that becomes a resource of another engine", text: head + "entries: {a: {}}\nresources: {s: {type: db.sql}}\ntargets: {t: {" + onCompose + ", composition: {no: {variant: mysql}}}}\n", compose: eachService},
		{name: "one engine, where another entry has both", text: head + "entries: {a: {uses: [b-c, b_c]}, b: {uses: [b-c, h]}, c: {uses: [k, b-c]}}\n" +
			"resources: {b-c: {type: bucket, composition: cloud-managed}, b_c: {type: bucket}, h: {type: bucket, composition: cloud-managed}}\nsecrets: {k: {name: S3_ENDPOINT_URL}}\ntargets: {t: {" + onCompose + "}}\n", compose: eachService},
		{name: "one engine, where credentials are passed on", text: head + "entries: {a: {uses: [f, g]}}\n" + queues + "targets: {t: {" + onCompose + kept + ", creds_passthrough: true}}\n", compose: eachService},
	}
	for placement, providers := range map[string][]string{"external": {"rs"}, "container": {"go", "py", "kt", "far"}, "function": {"go", "py", "rs"}} {
		for _, provider := range providers {
			out = append(out, inputCase{name: "a key that becomes a wagon: " + provider + ", " + placement, text: head + languages + placed(provider, ", callers: [go, kt, rs]", placement), compose: services})
		}
	}
	out = append(out, inputCase{name: "a key that becomes a wagon with an interface", text: head + languages + placed("rs", ", callers: [], interface: i", "container"), compose: services})
	apart := "entries: {a: {path: a, language: rust}, c: {path: c, language: rust}}\nseams: {W: {provider: a, callers: [], service_name: s}, X: {provider: c, callers: [], service_name: s}}\n" + apartOf("", "W: external, X: container")
	out = append(out, inputCase{name: "a wagon of someone else, with the name of an engine", compose: eachService,
		text: head + "entries: {c: {language: rust}}\nresources: {q: {type: cache}}\nseams: {W: {callers: [], service_name: redis}}\n" + apartOf("", "W: external")})
	// The caller runs on the target as what serves the wagon V.
	out = append(out, withAndWithout("the last caller is left for its language", "entries: {a: {path: a, language: rust}, b: {path: b, language: kotlin}, c: {path: c, language: rust}}\n"+
		"seams: {V: {provider: b, callers: []}, W: {provider: a, callers: [b], interface: i, service_name: s}, X: {provider: c, callers: [], service_name: s}}\n"+"targets: {t: {"+onCompose+", entries: {}, seams: {V: container, W: container, X: container}}, u: {"+onCompose+", entries: {}, seams: {V: container, W: container, X: container}}}\n")...)
	out = append(out, withAndWithout("a wagon of someone else, with a name that is taken", apart)...)
	out = append(out, withAndWithout("a wagon of someone else, with the same provider", strings.Replace(apart, "provider: a", "provider: c", 1))...)
	return append(out, withAndWithout("a wagon of someone else, with the name of a later one", strings.Replace(apart, "W: external, X: container", "W: container, X: external", 1))...)
}()
