package fate

import (
	"path"
	"slices"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/edit"
)

// providerOf returns the entry that implements a wagon, as far as the file says: the one
// it names, else the only one that has its path, else the only one there is.
func (f *file) providerOf(wagon map[string]any) (id string, known bool) {
	code := f.code()
	if stated, ok := wagon["provider"]; ok {
		_, known = f.section("entries")[textOf(stated)]
		return textOf(stated), known
	}
	if with := f.entriesAt(wagon["path"]).entries; len(with) == 1 {
		return with[0], true
	}
	if len(code.ids) == 1 {
		return code.ids[0], true
	}
	return "", false
}

const implementer = "the entry that implements the wagon"

// implementer names the entry that implements a wagon, by its id where that may be shown.
func (f *file) implementer(id string) phrase {
	return phraseOf(func() string {
		if f.view.Key(at("entries", id)).Shown() {
			return f.the("entries", id)
		}
		return implementer
	})
}

// entriesAt returns what is known of a written path. It has no entries where none has its
// code there.
func (f *file) entriesAt(written any) *directory {
	if textOf(written) != "" {
		if d := f.code().at[path.Clean(textOf(written))]; d != nil {
			return d
		}
	}
	return &directory{}
}

// callersToo follows an offer that leaves out who calls a wagon, which no part of the old
// format said.
const callersToo = `, and the entries that call it under "callers", since every entry is taken for a caller otherwise`

const wagonBuild = "the serving side of a wagon runs what its provider runs, with the settings of its provider"

var wagonRows = []row{
	{
		id: "wagon-path", at: "/seams/*/path", code: diag.FateDropped, key: "provider",
		message: `"path" of a wagon is replaced by "provider", the entry that implements it`,
		rule:    `"provider" is the id of the entry that implements the wagon, and "callers" the ids of the entries that call it`,
		advise:  adviseWagonPath,
	},
	{
		id: "wagon-provider", at: "/seams/*/provider", about: aboutHolder, code: diag.FateChanged,
		when: condition{`"path" and "provider" are left out, and there are several entries`, func(f *file, p place) bool {
			_, old := p.sibling("path")
			return !p.stated && !old && len(f.section("entries")) > 1
		}},
		message: "nothing says which of the entries implements this wagon",
		rule:    `"provider" is the id of the entry that implements the wagon, and is needed where there are several entries`,
		advise: func(f *file, h hit) advice {
			a := do(offering(with(`name the entry that implements it under "provider"{}`, f.theListed("entries", f.code().ids)), chosen(h.pointer())))
			if callers, _ := h.sibling("callers"); callers == nil {
				a.after = phraseOf(callersToo)
			}
			return a
		},
	},
	{
		id: "wagon-dockerfile", at: "/seams/*/dockerfile", code: diag.FateDropped,
		message: `"dockerfile" of a wagon is no longer part of the format`,
		rule:    wagonBuild + `; one with a build of its own is an entry, named as its "provider"`,
		advise:  adviseWagonDockerfile,
	},
	{
		id: "wagon-env-file", at: "/seams/*/env_file", code: diag.FateDropped,
		message: `"env_file" of a wagon is no longer part of the format`,
		rule:    wagonBuild,
		advise:  dropping(`: the serving side gets what the provider's service states as "env_file" in the compose file, so state it there if it is not there yet`),
	},
	{
		id: "wagon-uses", at: "/seams/*/uses", code: diag.FateDropped,
		message: `"uses" of a wagon is no longer part of the format`,
		rule:    wagonBuild + `, and those come from the "uses" of the provider`,
		advise: func(f *file, h hit) advice {
			a := adviseWagonUses(f, h)
			a.asksFor = f.asksOfWagon(h)
			return a
		},
	},
	{
		id: "wagon-impl", at: "/seams/*/impl", code: diag.FateDropped,
		message: `"impl" of a wagon is no longer part of the format`,
		rule:    `what implements a wagon is what the provider's code registers with "provide"`,
		advise:  dropping(`: what implements the wagon is what the provider's code registers with "provide"`),
	},
	{
		id: "wagon-image-target", at: "/seams/*/image_target", code: diag.FateRenamed, key: "function_stage",
		when:    condition{"a cloud target places the wagon as a function", func(f *file, p place) bool { return f.isFunction(p.names[0]) }},
		message: `"image_target" of a wagon is now "function_stage"`,
		rule:    `"function_stage" is the build stage of the provider's image for a wagon that is placed as a function`,
		advise: func(f *file, h hit) advice {
			return f.rename(renamed{to: "function_stage", destination: "/seams/*/function_stage", form: "text on one line", optional: true}, h.place)
		},
	},
	{
		id: "wagon-image-target-elsewhere", at: "/seams/*/image_target", code: diag.FateDropped,
		when:    condition{"no cloud target places the wagon as a function", func(f *file, p place) bool { return !f.isFunction(p.names[0]) }},
		message: `"image_target" had no effect on a wagon that no cloud target places as a function`,
		rule:    `a wagon has a build stage of its own, "function_stage", only where a cloud target places it as a function`,
		advise:  dropping(`: a wagon has a build stage of its own only where a cloud target places it as a function, and there it is "function_stage"`),
	},
}

// isFunction says whether a target that can run functions places a wagon as one, in the old
// word or in the new one.
func (f *file) isFunction(wagon string) bool {
	if f.functionKnown == nil {
		f.functionKnown = map[string]bool{}
		for _, t := range f.section("targets") {
			placed := mapOf(mapOf(t)["seams"])
			if !f.work.take(1 + len(placed)) {
				break
			}
			for id, placement := range placed {
				if runtimeOf(mapOf(t)) != compose && (placement == "lambda" || placement == "function") {
					f.functionKnown[id] = true
				}
			}
		}
	}
	return f.functionKnown[wagon]
}

func adviseWagonPath(f *file, h hit) advice {
	dir := f.entriesAt(h.value)
	all, those := f.code().ids, dir.entries
	named, fitting := f.named(dir)
	here, provider := h.pointer(), h.holder+"/provider"
	implements := `name the entry that implements the wagon under "provider"`

	// Every entry is taken for a caller where none is listed, and before only those with the
	// path were.
	callers := func(o offer) offer {
		if value, _ := h.sibling("callers"); value != nil || len(those) == 0 || len(those) == len(all) {
			return o
		}
		return andSaid(o, with(`, and list the entries with that path under "callers"{}, since every entry is taken for a caller otherwise`, f.theListed("entries", those)),
			edit.Edit{Action: edit.Set, Pointer: h.holder + "/callers", Value: named})
	}

	unlisted := ""
	if value, _ := h.sibling("callers"); value == nil && len(all) > 1 {
		unlisted = `; list the entries that call the wagon under "callers", since every entry is taken for a caller otherwise`
	}

	var a advice
	stated, _ := h.sibling("provider")
	there := !isEmpty(stated)
	_, among := slices.BinarySearch(those, textOf(stated))
	switch {
	case there && among && fitting:
		a = do(callers(offering(`remove "path", since "provider" names an entry that has it`, remove(here))))
	case there:
		offers := []offer{offering(`remove "path" to keep "provider"`, remove(here))}
		if len(those) == 1 && fitting {
			offers = append(offers, callers(offering(with(`remove "path" and name {} under "provider"`, f.implementer(those[0])), remove(here), set(provider, those[0]))))
		}
		a = ask(`"path" and "provider" are both here and are not known to mean one entry; the old format went by "path": decide which holds, and `, offers...)
		a.after = phraseOf(unlisted)
	case isEmpty(h.value) && len(all) < 2:
		a = do(offering(`remove "path", which holds nothing`, remove(here)))
	case len(those) == 0:
		a = ask(`no entry is found by this path: remove it and `, offering(with(implements+"{}", f.theListed("entries", all)), remove(here), chosen(provider)))
		if unlisted != "" {
			a.after = phraseOf(callersToo)
		}
	case !fitting:
		a = ask(`an entry with this path has an id that the format does not take: correct the id first, and then ` + implements)
	case len(those) == 1:
		a = do(callers(offering(with(`replace "path" by "provider" with the id of the entry that has this path{}`, f.theListed("entries", those)), remove(here), set(provider, those[0]))))
		a.offers[0].renames = true
	default:
		a = ask(with("several entries have this path{}: remove it and ", f.theListed("entries", those)), callers(offering(implements, remove(here), chosen(provider))))
	}
	if dir.spelledOtherwise(textOf(h.value)) {
		a.after = strung(a.after, phraseOf(`; an entry whose "path" was spelled in another way for the same directory got no settings for the wagon before, and gets them now`))
	}
	return a
}

func adviseWagonDockerfile(f *file, h hit) advice {
	drop := offering(`remove "dockerfile"`, remove(h.pointer()))
	if isEmpty(h.value) {
		return do(drop.and(", which holds nothing"))
	}
	if id, ok := f.providerOf(h.object()); ok {
		provider, mine := textOf(f.entry(id)["dockerfile"]), textOf(h.value)
		switch {
		case provider != "" && mine != "" && path.Clean(provider) == path.Clean(mine):
			a := do(drop)
			a.after = phraseOf(", since the provider is built from the same one")
			return a
		case provider != "":
			return ask(`the wagon has a build of its own: make it an entry, built by its service in the compose file, name that entry under "provider", and then remove "dockerfile"`)
		}
	}
	a := ask("", drop)
	a.after = phraseOf(` if the provider is built from the same one; a wagon with a build of its own becomes an entry first, named under "provider"`)
	return a
}

func adviseWagonUses(f *file, h hit) advice {
	drop := offering(`remove "uses"`, remove(h.pointer()))
	used := listOf(h.value)
	if len(used) == 0 {
		return do(drop.and(", which names nothing"))
	}
	if !f.work.take(len(used)) {
		return advice{}
	}
	provider, known := f.providerOf(h.object())
	if !known {
		return ask(`add what it names to "uses" of ` + implementer + `, where that does not name it, and then remove it here`)
	}
	var lacking []any
	var added []string // of those, as long as each is declared
	goes := ""         // what is not added, since it goes itself
	seen := map[string]bool{}
	for _, item := range used {
		id := usedID(item)
		switch {
		case id == "":
			return ask(with(`add what it names to "uses" of {}, and then remove it here`, f.implementer(provider)))
		case f.isUsed(provider, id) || seen[id]:
			continue
		case !carried(f.typeOf(id)):
			goes = `; what it names of a type that the format does not have goes with that resource, and is not added`
			continue
		}
		seen[id] = true
		lacking, added = append(lacking, id), append(added, id)
	}
	if len(lacking) == 0 {
		a := do(drop)
		if a.after = phraseOf(", since the provider names all of it"); goes != "" {
			a.after = phraseOf(goes)
		}
		return a
	}
	list := at("entries", provider, "uses")
	var edits []edit.Edit
	if _, isList := f.entry(provider)["uses"].([]any); isList {
		for _, id := range lacking {
			edits = append(edits, edit.Edit{Action: edit.Add, Pointer: list, Value: id})
		}
	} else {
		edits = append(edits, edit.Edit{Action: edit.Set, Pointer: list, Value: f.frozen(lacking)})
	}
	what := phraseOf(func() string {
		if names := f.listItems(added); names != "" {
			return names
		}
		return "what is named here and not there"
	})
	a := do(offering(with(`add {} to "uses" of {}, and remove "uses" here`, what, f.implementer(provider)), append(edits, remove(h.pointer()))...))
	a.after = phraseOf(goes)
	return a
}
