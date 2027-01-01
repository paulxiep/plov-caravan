package fate

import "github.com/paulxiep/caravan/internal/diag"

// fromEnvironment says whether a secret comes from the environment, which is also the
// default.
func fromEnvironment(secret map[string]any) bool {
	from, stated := secret["from"]
	return !stated || from == "env"
}

const settingForm = `a setting name, which is a capital letter or "_", then capital letters, digits or "_"`

var secretRows = []row{
	{
		id: "secret-from", at: "/secrets/*/from", about: aboutValue, code: diag.FateNotCarried,
		when:    condition{"the value is neither env nor store", func(_ *file, p place) bool { return p.value != "env" && p.value != "store" }},
		message: `"from" of a secret is "env" or "store", and any other value did nothing`,
		rule:    `"from" of a secret is "env", for a value of the environment, or "store", for an entry of the cloud provider's secret store, which is not supported yet`,
		advise: func(f *file, h hit) advice {
			// An "id" that is there, or a "path" that becomes one, needs no other.
			store := offering(`write "store", which is not supported yet, if it is in the cloud provider's secret store`, set(h.pointer(), "store"))
			id, _ := h.sibling("id")
			if path, _ := h.sibling("path"); isEmpty(id) && isEmpty(path) {
				store = store.and(`, with its entry there under "id"`, chosen(h.holder+at("id")))
			}
			return ask("", offering(`write "env" if the value comes from the environment, where "name" is its setting and by default its id in capital letters`, set(h.pointer(), "env")), store)
		},
	},
	{
		id: "secret-path-environment", at: "/secrets/*/path", code: diag.FateRenamed, key: "name",
		when:    condition{`"from" is env or left out`, func(_ *file, p place) bool { return fromEnvironment(p.object()) }},
		message: `"path" of a secret from the environment is now "name"`,
		rule:    `"name" is the setting that a secret from the environment is read and delivered under: ` + settingForm,
		advise: func(f *file, h hit) advice {
			return delivering(h, f.rename(renamed{to: "name", destination: "/secrets/*/name", form: settingForm, optional: true,
				also: ", one that nothing else gives to an entry that uses the secret"}, h.place))
		},
	},
	{
		id: "secret-path-store", at: "/secrets/*/path", code: diag.FateRenamed, key: "id",
		when:    condition{`"from" is neither env nor left out`, func(_ *file, p place) bool { return !fromEnvironment(p.object()) }},
		message: `"path" of a secret from a store is now "id"`,
		rule:    `"id" is the entry of the store that a secret comes from, and is needed where "from" is "store", which is not supported yet`,
		advise: func(f *file, h hit) advice {
			if h.object()["from"] != "store" {
				return delivering(h, ask(`settle "from" of the secret first, and check the definition again: "path" is now "name" where "from" is "env", and "id" where it is "store", which is not supported yet`))
			}
			a := f.rename(renamed{to: "id", destination: "/secrets/*/id", form: "text on one line", unread: true}, h.place)
			if _, there := h.sibling("id"); isEmpty(h.value) && !there {
				a.offers[0] = a.offers[0].and(`, and state "id", the entry of the store`, chosen(h.holder+at("id")))
			}
			return delivering(h, a)
		},
	},
	{
		id: "secret-name-default", at: "/secrets/*/path", about: aboutHolder, code: diag.FateDefaultChanged,
		when: condition{`"path" is left out or empty, with neither "name" nor "id", for a secret from the environment that an entry placed container on a fargate target uses`, func(f *file, p place) bool {
			return fromEnvironment(p.object()) && f.namedAnew(p.names[0], p.object())
		}},
		message: "the secret is now delivered under its id in capital letters, where it was delivered under the id as it is written",
		rule:    `a secret from the environment is delivered under "name", by default its id in capital letters with "_" for "-"`,
		advise: func(f *file, h hit) advice {
			as := phraseOf(func() string {
				if t := f.view.Key(at("secrets", h.names[0])); t.Shown() {
					return ", " + quote(upperSnake(t.String())) + ","
				}
				return ""
			})
			const old = "; the old one cannot be stated, since a setting name has no lowercase letter"
			a := tell("")
			a.notice = &notice{
				overlapping: overlapping{thing{"secrets", h.names[0]}, f.uses().users[h.names[0]]},
				found:       with("under the new name{} ", as),
				end:         phraseOf(old),
				otherwise:   with("read the setting under the new name{} in the code"+old, as),
			}
			return a
		},
	},
}

// delivering adds to what is said of the "path" of a secret that it can become the "name" once
// something else is settled, also in place of one that is there.
func delivering(h hit, a advice) advice {
	if value := textOf(h.value); value != "" {
		a.binds = append(a.binds, binding{name{value, source{"secrets", h.names[0], ""}}, onceSettled})
	}
	return a
}

// namedAnew says whether a secret that the environment gives is delivered under another name
// than before, because it states none.
func (f *file) namedAnew(id string, secret map[string]any) bool {
	_, name := secret["name"]
	_, entry := secret["id"]
	return isEmpty(secret["path"]) && !name && !entry && id != upperSnake(id) && f.delivered()[id]
}

// delivered returns the secrets that the old format delivered under their own ids or
// paths: those that an entry uses which a fargate target places in a container.
func (f *file) delivered() map[string]bool {
	if f.deliveredOnce != nil {
		return f.deliveredOnce
	}
	placed := map[string]bool{}
	targets := f.section("targets")
	for _, t := range targets {
		target := mapOf(t)
		entries := mapOf(target["entries"])
		if !f.work.take(1 + len(entries)) {
			break
		}
		if runtimeOf(target) != fargate {
			continue
		}
		for id, placement := range entries {
			if placement == "container" {
				placed[id] = true
			}
		}
	}
	out := map[string]bool{}
	for id := range placed {
		if !f.work.take(1 + len(f.uses().of[id])) {
			break
		}
		for _, used := range f.uses().of[id] {
			out[used] = true
		}
	}
	f.deliveredOnce = out
	return out
}
