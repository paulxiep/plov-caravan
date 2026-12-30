package fate

import (
	"strconv"
	"strings"
	"unicode/utf8"
)

// A finding prints no value that is written in the file. The names of entries, resources
// and secrets are keys, and are printed where package display lets them.

// nouns are how the things of a section are written about.
var nouns = map[string]struct{ a, one, many string }{
	"entries":   {"an entry", "entry", "entries"},
	"resources": {"a resource", "resource", "resources"},
	"secrets":   {"a secret", "secret", "secrets"},
	"targets":   {"a target", "target", "targets"},
}

// the names a thing: the entry "api", or an entry where its id is withheld.
func (f *file) the(section, id string) string {
	if t := f.view.Key(at(section, id)); t.Shown() {
		return "the " + nouns[section].one + " " + quote(t.String())
	}
	return nouns[section].a
}

// maxListed is how many names a hint lists.
const maxListed = 10

// mostTold is how many setting names a hint tells of.
const mostTold = 3

// list names several things, as "a", "b" and "c". It is empty where there are too many to
// be of use, or where one of them is withheld, since the list would then be wrong.
func (f *file) list(most int, section string, ids []string) string {
	if len(ids) == 0 || len(ids) > most {
		return ""
	}
	var shown []string
	for _, id := range ids {
		t := f.view.Key(at(section, id))
		if !t.Shown() {
			return ""
		}
		shown = append(shown, t.String())
	}
	return quoted(shown, "and")
}

// listItems names items of "uses", which can be resources or secrets. It is empty like list,
// and where one of them is not declared.
func (f *file) listItems(ids []string) string {
	if len(ids) > maxListed {
		return ""
	}
	var shown []string
	for _, id := range ids {
		t := f.thingOf(id)
		_, declared := f.section(t.section)[id]
		key := f.view.Key(at(t.section, id))
		if !declared || !key.Shown() {
			return ""
		}
		shown = append(shown, key.String())
	}
	return quoted(shown, "and")
}

// listed is list in brackets, or nothing, to follow what the names are the names of.
func (f *file) listed(section string, ids []string) string {
	if names := f.list(maxListed, section, ids); names != "" {
		return " (" + names + ")"
	}
	return ""
}

// longest is how many characters of a name a finding repeats.
const longest = 80

func quote(s string) string {
	if utf8.RuneCountInString(s) <= longest {
		return strconv.Quote(s)
	}
	return strconv.Quote(string([]rune(s)[:longest])) + "..."
}

func quoted(items []string, conjunction string) string {
	out := make([]string, len(items))
	for i, s := range items {
		out[i] = quote(s)
	}
	return join(out, conjunction)
}

// join writes texts as a, b and c.
func join(items []string, conjunction string) string {
	if len(items) < 2 {
		return strings.Join(items, "")
	}
	last := len(items) - 1
	return strings.Join(items[:last], ", ") + " " + conjunction + " " + items[last]
}

// upperSnake writes an id as the first part of a setting name.
func upperSnake(id string) string { return strings.ToUpper(strings.ReplaceAll(id, "-", "_")) }

// public returns the pointer that a finding shows. A key that a row names is a word of the
// old format, and so is shown wherever the map it stands in is.
func (f *file) public(h hit) string {
	exact := h.exact()
	named := (h.row.about == aboutKey || h.row.about == aboutValue) && h.row.at != "" && !strings.HasSuffix(h.row.at, "/*")
	if named && f.view.Pointer(h.holder) == h.holder {
		return exact
	}
	return f.view.Pointer(exact)
}

func decimal(n int) string { return strconv.Itoa(n) }

// indexOf reads the index of an item.
func indexOf(key string) (int, bool) {
	i, err := strconv.Atoi(key)
	return i, err == nil && i >= 0
}
