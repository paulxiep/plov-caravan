package resolve

import (
	"fmt"
	"slices"

	"github.com/paulxiep/caravan/definition"
	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/tree"
)

// languageLack is why the language of an entry is not known.
type languageLack int

const (
	languageKnown     languageLack = iota
	languageUnspoken               // none is stated, and no file shows one
	languageAmbiguous              // none is stated, and files show several
	languageConflict               // the one stated is not one that files show
	languageHidden                 // none is stated, and the path cannot be looked at
)

// languageOf returns the language of an entry. The one stated is the entry's,
// unless files show others and could have shown it. Files decide where none is
// stated.
func languageOf(id string, e definition.Entry, found sourceFacts) (Fact[string], languageLack) {
	from := Origin{at("entries", id, "language"), e.Language != nil}
	if e.Language != nil {
		agrees := func(shown string) bool { return oneLanguage(shown, *e.Language) }
		if len(found.Languages) > 0 && detectable(*e.Language) && !slices.ContainsFunc(found.Languages, agrees) {
			return notKnown[string](from), languageConflict
		}
		return known(*e.Language, from), languageKnown
	}
	switch {
	case found.Asked && found.At.State != tree.Directory:
		return notKnown[string](from), languageHidden
	case len(found.Languages) > 1:
		return notKnown[string](from), languageAmbiguous
	case len(found.Languages) == 0:
		return notKnown[string](from), languageUnspoken
	}
	return known(found.Languages[0], from), languageKnown
}

// pathStates says of a path that cannot be used what is wrong with it.
var pathStates = map[tree.State]struct {
	code diag.Code
	what string
}{
	tree.Missing:      {diag.SourcePathMissing, "does not exist"},
	tree.Link:         {diag.SourcePathUnreadable, "is a symbolic link or lies below one, and links are not followed"},
	tree.NotDirectory: {diag.SourcePathUnreadable, "is not a directory or lies below something that is none"},
	tree.Unreadable:   {diag.SourcePathUnreadable, "cannot be read"},
}

// sourcesOfEntries: the path of an entry is a directory of the project, and the
// files there agree on one language, which is the one stated.
func sourcesOfEntries(c *check) {
	for _, id := range c.facts.entryIDs {
		if !c.work.take(1) {
			return
		}
		e := c.facts.entries[id]
		if fault, ok := pathStates[e.source.At.State]; ok && e.source.Asked {
			p := value(at("entries", id, "path"))
			c.raise(fault.code, "", Subject{Kind: OfEntry, ID: id, Part: "path"}, p,
				fmt.Sprintf("the path of %s %s", c.words.the(OfEntry, id), fault.what),
				advice{rule: `"path" is the directory of the entry's code, relative to the directory of the definition`,
					fixes: choosing(p.pointer, Choice{What: "the path of a directory in the project"}, leadsOf.Path...)})
		}
		about, language := Subject{Kind: OfEntry, ID: id, Part: "language"}, at("entries", id, "language")
		shown := list(e.source.Languages, "and")
		switch e.lacks {
		case languageAmbiguous:
			c.raise(diag.SourceLanguageAmbiguous, "", about, value(at("entries", id)),
				fmt.Sprintf(`%s states no "language", and the files at its path, %s, show several: %s`,
					c.words.the(OfEntry, id), list(e.source.Manifests, "and"), shown),
				advice{rule: `an entry has one language, and "language" states it where files show several`,
					fixes: setting(language, e.source.Languages, leadsOf.LanguageShown...)})
		case languageConflict:
			c.raise(diag.SourceLanguageConflict, "", about, value(language),
				fmt.Sprintf(`%s states %s, and the files at its path, %s, show %s`, c.words.the(OfEntry, id),
					c.words.valueAs("the language", language, *c.d.Entries[id].Language, "another language"), list(e.source.Manifests, "and"), shown),
				advice{rule: "a stated language agrees with the files at the entry's path",
					fixes: setting(language, e.source.Languages, leadsOf.LanguageShown...)})
		}
	}
}

// languagesWithoutSDK warns of an entry that provides or calls a wagon and states
// a language that has no SDK.
func languagesWithoutSDK(c *check) {
	if len(c.facts.withoutSDK) == 0 {
		return
	}
	involved, all := map[string]bool{}, false
	for _, id := range c.facts.wagonIDs {
		w := c.facts.wagons[id]
		if provider, ok := w.Provider.Get(); ok {
			involved[provider] = true
		}
		callers, _ := w.Callers.Get()
		if all = all || callers.every; callers.every {
			continue
		}
		if !c.work.take(1 + callers.Len()) {
			return
		}
		for caller := range callers.All() {
			involved[caller] = true
		}
	}
	for _, id := range c.facts.withoutSDK {
		if !c.work.take(1) {
			return
		}
		if !all && !involved[id] {
			continue
		}
		p := value(at("entries", id, "language"))
		c.raise(diag.DefinitionLanguageNoSDK, "", Subject{Kind: OfEntry, ID: id, Part: "language"}, p,
			fmt.Sprintf("%s provides or calls a wagon, and Caravan has no SDK for %s", c.words.the(OfEntry, id),
				c.words.valueAs("the language", p.pointer, *c.d.Entries[id].Language, "its language")),
			advice{rule: "the languages with an SDK are " + list(sdkLanguages, "and") + "; code in another one serves and calls a wagon by the wagon's description"})
	}
}

// languagesOfServing: how a wagon placed apart is served and called depends on the
// language of its provider and of each caller on the target.
func languagesOfServing(c *check, t *TargetFacts) {
	if len(c.facts.unspoken) == 0 || !c.work.take(1+len(t.wagons)) {
		return
	}
	needed, all := map[string]bool{}, false
	for id := range t.wagons {
		if placement, ok := t.WagonPlacement(id).Get(); !ok || placement == definition.WagonInProcess {
			continue
		}
		w := c.facts.wagons[id]
		if provider, ok := w.Provider.Get(); ok {
			needed[provider] = true
		}
		callers, _ := w.Callers.Get()
		if all = all || callers.every; callers.every {
			continue
		}
		if !c.work.take(callers.Len()) {
			return
		}
		for caller := range callers.All() {
			needed[caller] = needed[caller] || t.Holds(caller)
		}
	}
	if len(needed) == 0 && !all || !c.work.take(len(c.facts.unspoken)) {
		return
	}
	for _, id := range c.facts.unspoken {
		if !needed[id] && !(all && t.Holds(id)) {
			continue
		}
		p := value(at("entries", id))
		c.raise(diag.DefinitionLanguageRequired, t.id, Subject{Kind: OfEntry, ID: id, Part: "language"}, p,
			fmt.Sprintf(`the language of %s is not known, and %s runs a wagon that it provides or calls outside the callers' process`,
				c.words.the(OfEntry, id), c.words.the(OfTarget, t.id)),
			advice{rule: `"language" states the language of an entry where its files do not show it, and a wagon that runs apart needs it of its provider and of each caller`,
				fixes: choosing(p.pointer+"/language", Choice{What: "the language of the entry's code"}, leadsOf.Language...)})
	}
}
