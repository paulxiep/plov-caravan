package fate

import "strings"

// phrase is a part of a hint. A row says it beside the edits that it tells, and where it
// names something of the file it is made when the hint is told and not before. So what a row
// says costs nothing while the findings are decided, and nothing can be decided by it.
type phrase struct {
	text string
	made func() string
}

// String makes the words.
func (p phrase) String() string {
	if p.made != nil {
		return p.made()
	}
	return p.text
}

// wording is what a phrase can be given as.
type wording interface {
	string | phrase | func() string
}

func phraseOf[W wording](words W) phrase {
	switch words := any(words).(type) {
	case phrase:
		return words
	case func() string:
		return phrase{made: words}
	case string:
		return phrase{text: words}
	}
	return phrase{}
}

// with returns words in which each {} stands for the next of some parts, as in the message
// of a row.
func with(words string, parts ...phrase) phrase {
	return phrase{made: func() string {
		said := words
		var b strings.Builder
		for _, part := range parts {
			before, after, _ := strings.Cut(said, "{}")
			b.WriteString(before + part.String())
			said = after
		}
		return b.String() + said
	}}
}

// asQuoted is a phrase of some words of the format or of the file.
func asQuoted(conjunction string, items ...string) phrase {
	return phrase{made: func() string { return quoted(items, conjunction) }}
}

// strung puts phrases one after another.
func strung(parts ...phrase) phrase {
	return phrase{made: func() string {
		var b strings.Builder
		for _, part := range parts {
			b.WriteString(part.String())
		}
		return b.String()
	}}
}

// theThing names a thing, and theListed several of them in brackets, or nothing where they
// cannot be listed.
func (f *file) theThing(section, id string) phrase {
	return phrase{made: func() string { return f.the(section, id) }}
}

func (f *file) theListed(section string, ids []string) phrase {
	return phrase{made: func() string { return f.listed(section, ids) }}
}
