package fate

import (
	"encoding/json"
	"math"
	"slices"
	"strings"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/edit"
)

// How an entry is built and run was said here, and is said in the compose file now.
var entryRows = []row{
	toCompose("entry-dockerfile", "dockerfile", "build.dockerfile", ", as a path from the service's build context"),
	toCompose("entry-runtime-target", "runtime_target", "build.target", ""),
	toCompose("entry-env-file", "env_file", "env_file", ", as a path from the compose file"),
}

func toCompose(id, key, there, how string) row {
	return row{
		id: id, at: "/entries/*/" + key, code: diag.FateMoved,
		message: quote(key) + ` of an entry is now stated in the compose file, as "` + there + `" of the entry's service`,
		rule:    `how an entry is built and run is stated by its service in the compose file, here as "` + there + `"`,
		advise: func(f *file, h hit) advice {
			if isEmpty(h.value) {
				return do(offering(with("remove {}, which holds nothing", asQuoted("", key)), remove(h.pointer())))
			}
			a := do(offering(with("remove {} here", asQuoted("", key)), remove(h.pointer())))
			a.before = with("state it as {} of the entry's service in the compose file"+how+", unless it is there already, and ", asQuoted("", there))
			return a
		},
	}
}

// kinds are the keys that a trigger of the old format could have.
var kinds = []string{"http", "queue", "cron", "stream"}

// kindsOf returns the kinds that a trigger has, in the order of kinds.
func kindsOf(trigger map[string]any) []string {
	return slices.DeleteFunc(slices.Clone(kinds), func(kind string) bool { _, ok := trigger[kind]; return !ok })
}

// triggerItem is what an entry's list of triggers says about one of them.
type triggerItem struct {
	kinds []string // those it has, in the order of kinds
	read  []string // those of them that count: what readOf returns
	// first is the index of an earlier trigger that this one repeats, or -1, and equal says
	// that the two state the same, or the same but for the path of an http trigger, which
	// goes in any case. Then otherPath is set.
	first     int
	equal     bool
	otherPath bool
	// repeats is how many later triggers repeat this one, and otherwise how many of them
	// state something else. several says that which of them stays is one question for all:
	// two state something else, or one does and a later one states the same as this again.
	repeats, otherwise int
	several            bool
}

// triggersOf reads the triggers of an entry, once: entries that share a list by an alias
// have findings at one position, so their findings take turns.
func (f *file) triggersOf(entry string) []triggerItem {
	if known, ok := f.triggersKnown[entry]; ok {
		return known
	}
	if f.triggersKnown == nil {
		f.triggersKnown = map[string][]triggerItem{}
	}
	list := listOf(f.entry(entry)["triggers"])
	f.work.take(len(list))
	var out []triggerItem
	http, queues := -1, map[string]int{}
	for i, v := range list {
		item := mapOf(v)
		kinds := kindsOf(item)
		t := triggerItem{kinds: kinds, read: f.readOf(at("entries", entry, "triggers", decimal(i)), kinds), first: -1}
		if len(t.read) == 1 {
			switch t.read[0] {
			case "http":
				if http < 0 {
					http = i
				} else {
					one := mapOf(list[http])["http"]
					t.first, t.equal = http, equalMembers(one, item["http"], "port")
					t.otherPath = t.equal && !equalMembers(one, item["http"], "path")
				}
			case "queue":
				from := textOf(mapOf(item["queue"])["from"])
				if f.isNoQueue(from) {
					break // each of them asks for a queue, and two may get two
				}
				if first, ok := queues[from]; ok {
					t.first, t.equal = first, equalMembers(mapOf(list[first])["queue"], item["queue"], "batch")
				} else if from != "" {
					queues[from] = i
				}
			}
		}
		if t.first >= 0 {
			one := &out[t.first]
			one.repeats++
			one.several = one.several || one.otherwise > 0
			if !t.equal {
				one.otherwise++
			}
		}
		out = append(out, t)
	}
	f.triggersKnown[entry] = out
	return out
}

// isNoQueue says whether an id that a queue trigger names is not that of a queue.
func (f *file) isNoQueue(from string) bool {
	if from == "" {
		return false
	}
	resource, there := f.section("resources")[from]
	kind, isText := mapOf(resource)["type"].(string)
	return !there || isText && kind != "queue"
}

// equalMembers says whether two maps hold the same scalars under some keys. A null is as
// good as nothing.
func equalMembers(a, b any, keys ...string) bool {
	return !slices.ContainsFunc(keys, func(key string) bool {
		x, y := mapOf(a)[key], mapOf(b)[key]
		return !isScalar(x) || !isScalar(y) || x != y && !sameNumber(x, y)
	})
}

// exact is the size up to which every whole number is a float64 of its own.
const exact = 1 << 53

// sameNumber says whether two values are numbers that are equal, however each is written,
// such as 80 and 8.0e1.
func sameNumber(x, y any) bool {
	a, one := x.(json.Number)
	b, two := y.(json.Number)
	if !one || !two {
		return false
	}
	n, first := a.Float64()
	m, second := b.Float64()
	return first == nil && second == nil && n == m && math.Abs(n) < exact
}

// readOf returns which of the kinds of a trigger were read. The old format read the key
// written first and passed over the rest, so it is that one alone, and none where the text
// does not show which it was. In a file that states its version nothing was read before,
// and each counts.
//
// A kind that was not read is spoken of by the row for a trigger with several keys and by
// no other: the rows below it do not run (see unread), it repeats no trigger, gives the
// entry nothing, and names no resource.
func (f *file) readOf(pointer string, kinds []string) []string {
	if len(kinds) < 2 || f.stated {
		return kinds
	}
	f.work.take(len(kinds))
	if order := written(f, pointer, kinds); order != nil {
		return order[:1]
	}
	return nil
}

// kindAt returns the kind of a trigger that a place is, or is in, or "".
func kindAt(place string) string {
	rest, inside := strings.CutPrefix(place, "/entries/*/triggers/*/")
	if kind, _, _ := strings.Cut(rest, "/"); inside && slices.Contains(kinds, kind) {
		return kind
	}
	return ""
}

// unread says whether a place is a kind of a trigger that was not read, or is in one.
// names are what the * of the place stand for.
func (f *file) unread(place string, names []string) bool {
	kind := kindAt(place)
	return kind != "" && !slices.Contains(itemOf(f, names[0], names[1]).read, kind)
}

func isScalar(v any) bool {
	switch v.(type) {
	case nil, string, bool, json.Number:
		return true
	}
	return false
}

// itemOf returns what is known of the trigger that a place is, or is in.
func itemOf(f *file, entry, index string) triggerItem {
	items := f.triggersOf(entry)
	if i, ok := indexOf(index); ok && i < len(items) {
		return items[i]
	}
	return triggerItem{first: -1}
}

// written returns the kinds of a trigger in the order in which they are written, where the
// text shows it: a key that a merge brought stands where it was written first, which says
// nothing of its order here.
func written(f *file, pointer string, kinds []string) []string {
	if f.plain == nil || !f.plain(pointer, false) {
		return nil
	}
	kinds = slices.Clone(kinds)
	for _, kind := range kinds {
		if _, ok := f.places.At(pointer + at(kind)); !ok {
			return nil
		}
	}
	slices.SortStableFunc(kinds, func(a, b string) int {
		x, _ := f.places.At(pointer + at(a))
		y, _ := f.places.At(pointer + at(b))
		return comparePositions(x.Key, y.Key)
	})
	return kinds
}

var triggerRows = []row{
	{
		id: "trigger-keys", at: "/entries/*/triggers/*", about: aboutItem, code: diag.FateChanged,
		when:    condition{"the trigger has several of the keys http, queue, cron and stream", func(f *file, p place) bool { return len(itemOf(f, p.names[0], p.key).kinds) > 1 }},
		message: "a trigger has one key, and this one has several",
		rule:    "a trigger has one key, and the old format read the first one written",
		// That a key can have a trigger of its own is said and not offered: that trigger would
		// be new to the file, and each kind asks for something else in it.
		advise: func(f *file, h hit) advice {
			pointer, item := h.pointer(), itemOf(f, h.names[0], h.key)
			if len(item.read) != 1 {
				except := ""
				if slices.Contains(item.kinds, "stream") {
					except = ", which a stream cannot"
				}
				return ask("leave one key, and write a trigger of its own for any other that is to act" + except + ": the old format read the first one written")
			}
			var unread, able []string
			var edits []edit.Edit
			for _, kind := range item.kinds {
				if kind == item.read[0] {
					continue
				}
				unread, edits = append(unread, kind), append(edits, remove(pointer+at(kind)))
				if kind != "stream" {
					able = append(able, kind)
				}
			}
			a := do(offering(with("remove {}", asQuoted("and", unread...)), edits...))
			a.before = with("the old format read the key written first, {}, and nothing else here: ", asQuoted("", item.read[0]))
			if len(able) > 0 {
				a.asks = true
				a.after = with("; if {} is to act from now on, write a trigger of its own for it, with what the format asks of one", asQuoted("or", able...))
			}
			return a
		},
	},
	repeated("http-repeated", "http", true, "the entry has an http trigger"),
	repeated("http-repeated-otherwise", "http", false, "the entry has an http trigger"),
	repeated("queue-repeated", "queue", true, "the entry has a trigger for this queue"),
	repeated("queue-repeated-otherwise", "queue", false, "the entry has a trigger for this queue"),
	{
		id: "trigger-stream", at: "/entries/*/triggers/*/stream", code: diag.FateNotCarried,
		message: "a stream trigger is not part of the format",
		rule:    "the format reserves the word stream, and has nothing in its place",
		advise: func(f *file, h hit) advice {
			words, where := "remove the trigger", h.holder
			if f.stated && len(kindsOf(h.object())) > 1 {
				words, where = `remove "stream"`, h.pointer()
			}
			a := do(offering(words, remove(where)))
			a.after = phraseOf(": the format has nothing in its place")
			return a
		},
	},
	{
		id: "http-path", at: "/entries/*/triggers/*/http/path", code: diag.FateDropped,
		message: `"path" of an http trigger is no longer part of the format`,
		rule:    "which paths an entry answers is for its own server to say",
		advise:  dropping(": which paths an entry answers is for its own server to say"),
	},
	{
		id: "http-public", at: "/entries/*/triggers/*/http/public", code: diag.FateDropped,
		message: `"public" of an http trigger had no effect, and is not part of this version of the format`,
		rule:    `the only key here is "port"`,
		// In a file that states its version the schema says this of every key of a later one.
		advise: func(f *file, h hit) advice {
			words := "remove it"
			if len(h.object()) == 1 {
				words = "remove it and leave an empty map, {}"
			}
			a := do(offering(words, remove(h.pointer())))
			a.after = phraseOf(": this version of the format does not have it")
			return a
		},
	},
	{
		id: "queue-from", at: "/entries/*/triggers/*/queue/from", about: aboutValue, code: diag.FateChanged,
		when: condition{`"from" names something that is not a queue`, func(f *file, p place) bool {
			return f.isNoQueue(textOf(p.value))
		}},
		message: `"from" of a queue trigger names something that is not a queue`,
		rule:    `"from" of a queue trigger is the id of a resource with the type "queue"`,
		advise: func(f *file, h hit) advice {
			a := ask("",
				offering(`name a resource with the type "queue"`, chosen(h.pointer())),
				offering("remove the trigger", remove(h.holder[:len(h.holder)-len("/queue")])))
			a.asksFor = &asked{question: whichQueue, entry: h.names[0]}
			a.open = phraseOf("; a queue named here gives the entry its settings: compare them with what the entry gets already, and check the definition again before the version is stated")
			return a
		},
	},
	{
		id: "queue-not-used", at: "/entries/*/triggers/*/queue", code: diag.FateDefaultChanged,
		when: condition{`the queue is not named in "uses" of the entry`, func(f *file, p place) bool {
			from := textOf(mapOf(p.value)["from"])
			return from != "" && f.typeOf(from) == "queue" && !f.isUsed(p.names[0], from) && itemOf(f, p.names[0], p.names[1]).first < 0
		}},
		message: `the entry now gets the settings of the queue of this trigger, which its "uses" does not name`,
		rule:    "a queue trigger gives the entry the settings of its queue",
		advise: func(f *file, h hit) advice {
			a := tell("before, the entry could read the queue and was not given its address; ")
			a.notice = &notice{
				overlapping: overlapping{thing{"resources", textOf(mapOf(h.value)["from"])}, h.names[:1]},
				found:       phraseOf("now "),
				otherwise:   phraseOf("nothing has to change here, unless the entry's service in the compose file sets the same setting itself"),
			}
			return a
		},
	},
	{
		id: "cron-path", at: "/entries/*/triggers/*/cron/path", about: aboutHolder, code: diag.FateChanged,
		when:    condition{`"path" is left out`, func(f *file, p place) bool { return !p.stated }},
		message: `a cron trigger needs a "path"`,
		rule:    `"path" of a cron trigger is the URL path that each call is posted to, and begins with "/"`,
		advise: func(f *file, h hit) advice {
			return do(offering(`add "path", the URL path of the entry that each call is posted to, such as "/tick"`, chosen(h.pointer())))
		},
	},
}

// dropping is the advice to remove the key and nothing else, with words that follow.
func dropping(after string) func(*file, hit) advice {
	return func(f *file, h hit) advice {
		a := do(offering(with("remove {}", asQuoted("", h.key)), remove(h.pointer())))
		a.after = phraseOf(after)
		return a
	}
}

// repeated is the row for a trigger that an earlier one of the entry has the kind of, and
// for a queue the queue of, and that states the same as that one or something else.
func repeated(id, kind string, equal bool, message string) row {
	when := "an earlier trigger of the entry is for http, and states "
	if kind == "queue" {
		when = "an earlier trigger of the entry is for the same queue, and states "
	}
	if equal {
		when += "the same"
	} else {
		when += "something else"
	}
	rule := "an entry has at most one http trigger, and one trigger for each queue"
	if !equal {
		rule += ", and which of them stays is for the author to say"
	}
	return row{
		id: id, at: "/entries/*/triggers/*/" + kind, code: diag.FateChanged,
		when: condition{when, func(f *file, p place) bool {
			t := itemOf(f, p.names[0], p.names[1])
			return t.first >= 0 && t.equal == equal
		}},
		message: message + " already, which states {}",
		named: func(f *file, p place) string {
			switch {
			case itemOf(f, p.names[0], p.names[1]).otherPath:
				return `the same but for "path"`
			case equal:
				return "the same"
			}
			return "something else"
		},
		rule: rule,
		advise: func(f *file, h hit) advice {
			item := itemOf(f, h.names[0], h.names[1])
			switch {
			case item.otherPath:
				return ask(`which of the two stays? They differ by "path" alone, which the format does not have, so either will do: `, offering("remove this one", remove(h.holder)))
			case equal:
				return do(offering("remove the repeat, which had no effect", remove(h.holder)))
			}
			first := item.first
			if one := itemOf(f, h.names[0], decimal(first)); one.several {
				// What is done with one of them depends on the others.
				return ask("trigger " + decimal(first+1) + " of the entry and " + decimal(one.repeats) + " later ones like it do not all state the same: decide which of them stays, and remove the others")
			}
			return ask("which of the two stays? ",
				offering("remove this one", remove(h.holder)),
				offering("remove trigger "+decimal(first+1)+" of the entry", remove(at("entries", h.names[0], "triggers", decimal(first)))))
		},
	}
}
