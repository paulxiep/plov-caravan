package structure

import (
	"fmt"
	"slices"
	"strconv"

	"github.com/paulxiep/caravan/internal/diag"
)

// constraint is what the schema states of a place, in words: the kind of value,
// a range, the rule of a form, the listed values or the keys. It gives no
// example, and names nothing as what the author meant or should write. It is the
// whole hint where edit advice is withheld, and only this file makes one.
type constraint struct{ text string }

// spot is a refused place as the schema describes it. It has nothing of what the
// author wrote, so that no constraint can be a guess at what was meant.
type spot struct {
	schema   *Schema
	location string // of the keyword that failed
	node     node   // the schema object that has it
	// missing has the required keys that are missing, where the finding is about them.
	missing []string
	kind    string // what a key of the place names, as "an entry"
}

func (f fault) spot() spot {
	x := spot{schema: f.schema, location: f.Location, node: f.node, kind: "a key"}
	if f.Keyword == "required" {
		x.missing = []string{f.Member}
	} else if f.unknown() && slices.Contains(f.missing, f.near()) {
		// No other finding tells of the key this one stands for. All that are missing
		// are told, so that none is singled out as the one meant.
		x.missing = f.missing
	}
	if n, ok := namedAt(append(slices.Clone(f.place), "")); ok {
		x.kind = n.kind
	}
	return x
}

const reference = "compare it with the reference of the format"

func noLimit(spot) constraint { return constraint{reference} }

func keysHere(known []string) constraint {
	switch len(known) {
	case 0:
		return constraint{reference}
	case 1:
		return constraint{"the only key here is " + quote(known[0])}
	}
	return constraint{"the keys here are " + list(known, "and")}
}

func oneKeyOf(known []string) constraint {
	return constraint{"exactly one of " + list(known, "and") + " can be here"}
}

func valuesHere(values []any) constraint {
	var names []string
	for _, v := range values {
		s, _ := shown(v)
		names = append(names, s)
	}
	if len(names) == 1 {
		return constraint{"the only value here is " + names[0]}
	}
	return constraint{"the values here are " + join(names, "and")}
}

func takesHere(what string) constraint { return constraint{"this place takes " + what} }

func keyLimit(x spot) constraint {
	known := x.schema.knownKeys(x.location)
	if x.schema.oneOfSeveral(x.location) {
		return oneKeyOf(known)
	}
	hint := keysHere(known)
	if len(x.missing) > 0 {
		verb := "is"
		if len(x.missing) > 1 {
			verb = "are"
		}
		hint.text += "; " + list(x.missing, "and") + " " + verb + " required and missing"
	}
	return hint
}

func choiceLimit(x spot) constraint { return oneKeyOf(x.schema.knownKeys(x.location)) }

func nameLimit(x spot) constraint {
	form, ok := x.node.nameForm()
	if !ok {
		return constraint{reference}
	}
	return constraint{form.rule + atMost(form.most)}
}

func missingLimit(x spot) constraint {
	key := x.missing[0]
	hint := "the key " + quote(key) + " is required here"
	if n := x.schema.member(x.location, key); n != nil {
		hint += ": " + n.says()
	}
	return constraint{hint}
}

func typeLimit(x spot) constraint {
	if takes, ok := unions[x.location]; ok {
		return takesHere(takes)
	}
	if options := x.schema.optionsAt(x.location, x.node); len(options) > 0 {
		return valuesHere(options)
	}
	switch x.node["type"] {
	case "string":
		return textLimit(x)
	case "array":
		return takesHere("a list, in which each item is " + x.schema.itemTakes(x.node))
	}
	return takesHere(x.node.takes())
}

func textLimit(x spot) constraint {
	most := 0
	form, ok := x.node.form()
	if ok {
		most = form.most
	}
	if n, err := strconv.Atoi(plain(x.node["maxLength"])); err == nil && (most == 0 || n < most) {
		most = n
	}
	if !ok {
		return takesHere("text" + atMost(most))
	}
	return constraint{form.rule + atMost(most)}
}

func atMost(most int) string {
	if most == 0 {
		return ""
	}
	return fmt.Sprintf(", with at most %d characters", most)
}

func valueLimit(x spot) constraint { return valuesHere(x.node.options()) }

func rangeLimit(x spot) constraint { return takesHere(x.node.takes()) }

func sizeLimit(x spot) constraint {
	if keys := x.node.keys(); len(keys) > 0 {
		return takesHere("at least one of the keys " + list(keys, "and"))
	}
	return constraint{"this map cannot be empty: it needs " + x.kind}
}

// rule says how a failure of one keyword is put to an author.
type rule struct {
	// code is the code it gives. It is the zero Code where the failure lacks a
	// detail the rule needs.
	code    func(fault) diag.Code
	message func(fault) string
	// limit is the hint where edit advice is withheld, and advise what a hint is
	// chosen from elsewhere.
	limit  func(spot) constraint
	advise func(fault) advice
}
