package fate

import (
	"slices"
	"strings"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/edit"
)

// has is the condition that the value is one word.
func has(word string) condition {
	return condition{"the value is " + word, func(_ *file, p place) bool { return p.value == word }}
}

// engines are what "variant" takes, in words.
const engines = `the name of an engine: "postgres" or "mysql", "redis-streams" or "rabbitmq", "minio", "redis" or "opensearch", by the type`

var resourceRows = []row{
	{
		id: "resource-stream", at: "/resources/*/type", about: aboutValue, code: diag.FateNotCarried, when: has("stream"),
		message: `the resource type "stream" is not part of the format`,
		rule:    "the format reserves the type stream, and has nothing in its place",
		advise:  removingResource(": the format has nothing in its place"),
	},
	{
		id: "resource-llm", at: "/resources/*/type", about: aboutValue, code: diag.FateNotCarried, when: has("llm"),
		message: `the resource type "llm" is not part of the format`,
		rule:    "a model is not a resource: an entry calls it from its own code",
		advise:  removingResource(": a model is not a resource, and an entry calls it from its own code"),
	},
	{
		id: "resource-by-id", at: "/resources/*/composition", about: aboutValue, code: diag.FateNotCarried, when: has(byID),
		message: byIDMessage, rule: byIDRule,
		advise: removingByID(`on a target that states none for the resource the default of the target then applies: where that is not "by-id" as well, Caravan provides the resource there`),
	},
	{
		id: "resource-kind", at: "/resources/*/kind", code: diag.FateRenamed, key: "variant",
		message: `"kind" of a resource is now "variant"`,
		rule:    `"variant" is the engine of a resource, by its type`,
		advise: func(f *file, h hit) advice {
			return f.rename(renamed{to: "variant", destination: "/resources/*/variant", form: engines, optional: true}, h.place)
		},
	},
	{
		id: "resource-user", at: "/resources/*/user", code: diag.FateDropped,
		message: `"user" of a resource is no longer part of the format`, rule: credentials,
		advise: dropping(": " + credentials),
	},
	{
		id: "resource-password", at: "/resources/*/password", code: diag.FateDropped,
		message: `"password" of a resource is no longer part of the format`, rule: credentials,
		advise: dropping(": " + credentials),
	},
	{
		id: "database-name", at: "/resources/*/dbname", code: diag.FateRenamed, key: "database",
		when:    condition{"the resource is a db.sql, or states no type", func(f *file, p place) bool { return !anotherType(p) }},
		message: `"dbname" of a resource is now "database"`,
		rule:    `"database" is the name of a database, and is text`,
		advise: func(f *file, h hit) advice {
			a := f.rename(databaseName, h.place)
			if _, there := h.sibling("database"); h.value == nil && !there {
				a.offers[0] = a.offers[0].and(`, and state "database" beside it`, chosen(h.holder+at("database")))
			}
			return a
		},
	},
	{
		id: "database-name-elsewhere", at: "/resources/*/dbname", code: diag.FateDropped,
		when:    condition{"the resource has another type than db.sql", func(f *file, p place) bool { return anotherType(p) }},
		message: `"dbname" does not belong to a resource of this type`,
		rule:    `only a resource with the type "db.sql" has a database to name`,
		advise:  dropping(", which had no effect"),
	},
	{
		id: "database-name-default", at: "/resources/*/dbname", about: aboutHolder, code: diag.FateDefaultChanged,
		when: condition{"a db.sql without database has no dbname, or an empty one", func(f *file, p place) bool {
			return unnamedDatabase(p) && (!p.stated || p.value == "")
		}},
		message: `the database is now named by the id of the resource, where it was named "caravan"`,
		rule:    `"database" is the name of a database, by default the id of the resource`,
		advise: func(f *file, h hit) advice {
			a := do(offering(`state "database" as "caravan"`, set(h.holder+at("database"), "caravan")))
			a.after = phraseOf(" to keep the database there is")
			return a
		},
	},
	{
		id: "database-name-null", at: "/resources/*/dbname", about: aboutHolder, code: diag.FateDefaultChanged,
		when: condition{"a db.sql without database has a dbname that is null", func(f *file, p place) bool {
			return unnamedDatabase(p) && p.stated && p.value == nil
		}},
		message: `the database is now named by the id of the resource, and what it was named before is not known: the old format read "dbname" with nothing after it as the default, and "null" and "~" as names`,
		rule:    `"database" is the name of a database, by default the id of the resource`,
		advise: func(f *file, h hit) advice {
			return do(offering(`state "database": the name there was, in quotes, or "caravan" if "dbname" had nothing after it`, chosen(h.holder+at("database"))))
		},
	},
}

const credentials = "Caravan makes the credentials of what it creates, and none stands in a definition"

var databaseName = renamed{to: "database", destination: "/resources/*/database", form: "text on one line", empty: "caravan", optional: true}

// anotherType says whether a resource states a type that is not that of a database.
func anotherType(p place) bool {
	kind, ok := p.object()["type"].(string)
	return ok && kind != "db.sql"
}

func unnamedDatabase(p place) bool {
	_, named := p.sibling("database")
	return p.object()["type"] == "db.sql" && !named
}

// carried says whether the format has a type of the old one.
func carried(kind string) bool { return kind != "stream" && kind != "llm" }

// removingResource is the advice to remove a resource, and all that names it.
func removingResource(after string) func(*file, hit) advice {
	return func(f *file, h hit) advice {
		id := h.names[0]
		edits := f.mentions(id)
		if !f.work.take(len(edits)) {
			return advice{}
		}
		o := offering(`remove the resource, with every item of "uses" and every "composition" of a target that names it, and every trigger that reads from it`,
			append(slices.Clip(edits), remove(h.holder))...)
		if f.lone()[id] {
			a := ask(`a target with "creds_passthrough" has no managed resource besides, and is refused without one: decide what the target is for, and `, o)
			a.after = phraseOf(after)
			return a
		}
		a := do(o)
		a.after = phraseOf(after)
		return a
	}
}

// lone returns the resources of a type that the format does not have without which nothing
// is managed on some target that passes credentials through.
func (f *file) lone() map[string]bool {
	if f.loneKnown != nil {
		return f.loneKnown
	}
	f.loneKnown = map[string]bool{}
	ids := sortedKeys(f.section("resources"))
	if !f.work.take(len(ids)) {
		return f.loneKnown
	}
	var gone []string
	for _, t := range f.section("targets") {
		target := mapOf(t)
		if !passes(target) {
			continue
		}
		gone = gone[:0]
		stays := false
		for _, id := range ids {
			if !f.work.take(1) {
				return f.loneKnown
			}
			if f.compositionOn(target, id) != managed {
				continue
			}
			if stays = carried(f.typeOf(id)); stays {
				break
			}
			gone = append(gone, id)
		}
		if !stays {
			for _, id := range gone {
				f.loneKnown[id] = true
			}
		}
	}
	return f.loneKnown
}

// mentions returns the edits that take out all that names a resource. The items of a list
// go from the last to the first.
//
// A key of a trigger that was not read names nothing: the finding of the trigger takes it
// out. Where a key that counts is one of several, the offer waits, see unfounded.
func (f *file) mentions(id string) []edit.Edit {
	if f.mentionsKnown != nil {
		return f.mentionsKnown[id]
	}
	f.mentionsKnown = map[string][]edit.Edit{}
	gone := func(id string, keys ...string) {
		f.mentionsKnown[id] = append(f.mentionsKnown[id], remove(at(keys...)))
	}
	for _, entry := range f.code().ids {
		object := f.entry(entry)
		uses, triggers := listOf(object["uses"]), listOf(object["triggers"])
		if !f.work.take(1 + len(uses) + len(triggers)) {
			return nil
		}
		for i, item := range slices.Backward(uses) {
			if used := usedID(item); used != "" {
				gone(used, "entries", entry, "uses", decimal(i))
			}
		}
		for i, item := range slices.Backward(triggers) {
			t := f.triggersOf(entry)[i]
			counts := t.read
			if len(counts) == 0 {
				counts = t.kinds // which was read is not known
			}
			named := map[string]bool{"": true}
			for _, kind := range counts {
				if from := textOf(mapOf(mapOf(item)[kind])["from"]); !named[from] {
					named[from] = true
					gone(from, "entries", entry, "triggers", decimal(i))
				}
			}
		}
	}
	wagons := f.section("seams")
	for _, wagon := range sortedKeys(wagons) {
		uses := listOf(mapOf(wagons[wagon])["uses"])
		if !f.work.take(1 + len(uses)) {
			return nil
		}
		for i, item := range slices.Backward(uses) {
			if used := usedID(item); used != "" {
				gone(used, "seams", wagon, "uses", decimal(i))
			}
		}
	}
	for _, target := range sortedKeys(f.section("targets")) {
		overrides := mapOf(f.target(target)["composition"])
		if !f.work.take(1 + len(overrides)) {
			return nil
		}
		for id := range overrides {
			gone(id, "targets", target, "composition", id)
		}
	}
	return f.mentionsKnown[id]
}

const (
	byIDMessage = `the composition "by-id" is not part of the format`
	byIDRule    = "the format reserves the word by-id, and has nothing in its place"
)

// removingByID is the advice to remove the word. then says what decides after that, and as far as
// the removal alone does it: another place can have the word as well, or state what goes before.
func removingByID(then string) func(*file, hit) advice {
	return func(f *file, h hit) advice {
		a := do(removing(h.place, "remove it", asQuoted("", h.key)))
		without := ""
		runtime := ""
		if strings.HasPrefix(h.pointer(), "/targets/") {
			runtime = runtimeOf(f.targetOf(h))
		}
		if runtime == fargate || runtime == aws {
			without = `; an "aws" target runs no local engine, so a resource there is to be "cloud-managed"`
		}
		a.after = phraseOf(": the format has nothing in its place, and " + then + ", which it did not before" + without)
		return a
	}
}
