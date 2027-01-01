package fate

import (
	"slices"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/edit"
)

// inHand says whether the old format gave a target the profile and the state of a cloud
// account: on fargate, and where credentials are passed through.
func inHand(target map[string]any) bool { return runtimeOf(target) == fargate || passes(target) }

// leftOut returns the keys that a map does not have, of those that are asked for.
func leftOut(in any, keys ...string) []string {
	return slices.DeleteFunc(keys, func(key string) bool { _, ok := mapOf(in)[key]; return ok })
}

// unchecked says whether a target has a backend that the old format neither checked nor gave
// a default: on docker-compose where credentials are not passed through.
func unchecked(p place) bool {
	return mapOf(p.value) != nil && runtimeOf(p.object()) == compose && !passes(p.object())
}

const profileRule = "Caravan takes credentials from the environment it is run in, and a definition names none"

var targetRows = []row{
	{
		id: "runtime-fargate", at: "/targets/*/runtime", about: aboutValue, code: diag.FateValueRenamed, when: has(fargate),
		message: `the runtime "fargate" is now "aws"`,
		rule:    `"runtime" is "docker-compose" or "aws"`,
		advise: func(f *file, h hit) advice {
			return do(offering(`write "aws"`, set(h.pointer(), aws)))
		},
	},
	{
		id: "default-by-id", at: "/targets/*/default_composition", about: aboutValue, code: diag.FateNotCarried, when: has(byID),
		message: byIDMessage, rule: byIDRule,
		advise: removingByID(`"oss-local" then applies to each resource that states no composition itself and has none on this target: Caravan provides those here`),
	},
	{
		id: "override-by-id", at: "/targets/*/composition/*", about: aboutValue, code: diag.FateNotCarried, when: has(byID),
		message: byIDMessage, rule: byIDRule,
		advise: removingByID(providedAgain),
	},
	{
		id: "override-mode-by-id", at: "/targets/*/composition/*/mode", about: aboutValue, code: diag.FateNotCarried, when: has(byID),
		message: byIDMessage, rule: byIDRule,
		advise: removingByID(providedAgain),
	},
	{
		id: "override-kind", at: "/targets/*/composition/*/kind", code: diag.FateRenamed, key: "variant",
		when:    condition{"the resource is not a managed queue or bucket on this target", func(f *file, p place) bool { return !f.isUnreadEngine(p) }},
		message: `"kind" of a resource on a target is now "variant"`,
		rule:    `"variant" is the engine of a resource on this target, by its type`,
		advise: func(f *file, h hit) advice {
			return f.rename(renamed{to: "variant", destination: "/targets/*/composition/*/variant", form: engines, optional: true}, h.place)
		},
	},
	{
		id: "override-kind-managed", at: "/targets/*/composition/*/kind", code: diag.FateDropped,
		when:    condition{"the resource is a managed queue or bucket on this target", func(f *file, p place) bool { return f.isUnreadEngine(p) }},
		message: `"kind" does not belong to a queue or a bucket that is managed on this target`,
		rule:    "a managed queue or bucket is the cloud provider's own, and has no engine to choose",
		advise: func(f *file, h hit) advice {
			a := do(removing(h.place, `remove "kind"`, phraseOf(`"kind"`)))
			a.after = phraseOf(": it had no effect, since a managed queue or bucket is the cloud provider's own")
			return a
		},
	},
	{
		id: "aws-profile", at: "/targets/*/aws_profile", code: diag.FateDropped,
		message: `"aws_profile" of a target is no longer part of the format`, rule: profileRule,
		advise: func(f *file, h hit) advice {
			if isEmpty(h.value) {
				return do(offering(`remove "aws_profile", which holds nothing`, remove(h.pointer())))
			}
			a := do(offering(`remove "aws_profile"`, remove(h.pointer())))
			grants := ""
			if passes(h.object()) {
				grants = "; grants go to the user that they belong to, and no longer to a user with the name of the profile"
			}
			a.after = phraseOf(", and run Caravan with AWS_PROFILE set to that profile to use the same credentials" + grants)
			return a
		},
	},
	{
		id: "aws-profile-default", at: "/targets/*/aws_profile", about: aboutHolder, code: diag.FateDefaultChanged,
		when:    condition{`"aws_profile" is left out or empty, on fargate or with "creds_passthrough"`, func(f *file, p place) bool { return isEmpty(p.value) && inHand(p.object()) }},
		message: `without "aws_profile" this target used the profile "caravan-poc", and now uses the credentials that Caravan is run with`, rule: profileRule,
		advise: func(f *file, h hit) advice {
			return tell("run Caravan with AWS_PROFILE=caravan-poc to use the same credentials, unless the definition named another profile until now; nothing has to change here")
		},
	},
	{
		id: "backend-lacks", at: "/targets/*/backend", code: diag.FateChanged,
		when: condition{`the target is docker-compose without "creds_passthrough", and "bucket" or "lock_table" is left out`, func(f *file, p place) bool {
			return unchecked(p) && len(leftOut(p.value, "bucket", "lock_table")) > 0
		}},
		message: `a "backend" needs {}, which nothing checked before`,
		named:   func(f *file, p place) string { return quoted(leftOut(p.value, "bucket", "lock_table"), "and") },
		rule:    `a "backend" needs "bucket" and "lock_table"`,
		advise: func(f *file, h hit) advice {
			missing := leftOut(h.value, "bucket", "lock_table")
			var edits []edit.Edit
			for _, key := range missing {
				edits = append(edits, chosen(h.pointer()+at(key)))
			}
			return do(offering(with("state {} in the backend", asQuoted("and", missing...)), edits...))
		},
	},
	{
		id: "backend-lacks-region", at: "/targets/*/region", about: aboutHolder, code: diag.FateChanged,
		when: condition{`the target is docker-compose without "creds_passthrough", has a "backend", and "region" is left out or empty`, func(f *file, p place) bool {
			backend, _ := p.sibling("backend")
			return isEmpty(p.value) && unchecked(place{in: p.in, value: backend})
		}},
		message: `a target with a "backend" needs "region", which nothing checked before`,
		rule:    `a target with a "backend" needs "region"`,
		advise: func(f *file, h hit) advice {
			return do(offering(`state "region", the region of the cloud provider that the target uses`, chosen(h.pointer())))
		},
	},
	{
		id: "backend-defaults", at: "/targets/*/backend", code: diag.FateDefaultChanged,
		when: condition{`the target is docker-compose without "creds_passthrough", and "region" or "key" of the backend is left out`, func(f *file, p place) bool {
			return unchecked(p) && len(leftOut(p.value, "region", "key")) > 0
		}},
		message: "the backend now has a default for {}, where it was written empty",
		named:   func(f *file, p place) string { return quoted(leftOut(p.value, "region", "key"), "and") },
		rule:    `"region" of a backend is by default that of the target, and "key" is "<name>/<target>.tfstate"`,
		advise: func(f *file, h hit) advice {
			return tell(`"region" of a backend is by default that of the target, and "key" is "<name>/<target>.tfstate", with the name of the definition and the id of the target; state them if the state is elsewhere`)
		},
	},
	covered("vpc", "a network"),
	covered("cloud_map_namespace", "a namespace"),
	covered("ecs_cluster_name", "a cluster"),
}

// isUnreadEngine says whether an override's engine is one that the old format never read.
func (f *file) isUnreadEngine(p place) bool {
	kind := f.typeOf(p.names[1])
	return (kind == "queue" || kind == "bucket") && f.compositionOn(f.target(p.names[0]), p.names[1]) == managed
}

// covered is the row for a key that a target never had, and that authors expect.
func covered(key, what string) row {
	return row{
		id: "target-" + key, at: "/targets/*/" + key, code: diag.FateUnknownKey,
		message: quote(key) + " is not a key of a target, and nothing acted on it before",
		rule:    what + " is not stated in a definition",
		advise: func(f *file, h hit) advice {
			a := do(offering("remove it", remove(h.pointer())))
			a.after = phraseOf(": " + what + " is not stated in a definition; Caravan makes its own, unless the program that runs it gives one")
			return a
		},
	}
}

const providedAgain = `the composition of the resource or the default of the target then applies: where that is not "by-id" as well, Caravan provides the resource on this target`
