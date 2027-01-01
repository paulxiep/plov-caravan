package composefile

import (
	"fmt"
	"io"
)

// Text is a text of an environment entry, which may be a secret. However it is
// printed, nothing of it shows. Reveal returns it to code that asks on purpose.
type Text struct {
	// A pointer, so that printing a struct with a Text in a field that is not exported,
	// where the methods below cannot be called, shows an address and not the text.
	content *string
}

const hidden = "(hidden)"

func newText(s string) Text { return Text{&s} }

// Reveal returns the text as it is written in the file, with no variable expanded. It
// must not go into a message, an error or a log.
func (t Text) Reveal() string {
	if t.content == nil {
		return ""
	}
	return *t.content
}

// String returns a fixed word in place of the text.
func (Text) String() string { return hidden }

// GoString returns a fixed word in place of the text.
func (Text) GoString() string { return hidden }

// Format writes a fixed word in place of the text, whatever the verb.
func (Text) Format(s fmt.State, _ rune) { _, _ = io.WriteString(s, hidden) }

// MarshalText returns a fixed word in place of the text.
func (Text) MarshalText() ([]byte, error) { return []byte(hidden), nil }

// Entry is one entry of an environment.
type Entry struct {
	// Name is empty where the name itself holds a $, as in the item ${NAME}=x of a list.
	// Text is then the whole item, and Form is Mixed.
	Name string
	Text Text // empty for a bare name
	Kind Kind
	Form Form
	// The next three are set when Form is Placeholder.
	Operator Operator
	Variable Text // the name of the variable
	Argument Text // what follows the operator, if it has anything after it
	At       Place
}

// Kind is what YAML takes the text of an entry for. Anything in quotes and every item
// of a list is KindText. An environment holds texts only, so 0x1F is the text "0x1F" or
// "31" by who reads it, and the kind says that there is a choice.
type Kind int

const (
	KindText Kind = iota
	KindInteger
	KindFloat
	KindBool
	KindDate
	KindNull // the entry of a map with no value, which is a bare name
)

// String returns the name of the kind.
func (k Kind) String() string {
	return nameOf([]string{"text", "integer", "float", "bool", "date", "null"}, int(k))
}

// Form is the form of an entry's text.
type Form int

const (
	Literal     Form = iota // no $ in it
	Placeholder             // one variable and nothing around it
	Bare                    // a name with no value, whose value is that of the shell
	Mixed                   // anything else: text around a variable, one inside another, $$
)

// String returns the name of the form.
func (f Form) String() string {
	return nameOf([]string{"literal", "placeholder", "bare", "mixed"}, int(f))
}

func nameOf(names []string, i int) string {
	if i < 0 || i >= len(names) {
		return "unknown"
	}
	return names[i]
}

// Operator is the way a placeholder is written, with N for the name of the variable and
// x for the argument.
type Operator string

const (
	Unbraced          Operator = "$N"
	Braced            Operator = "${N}"
	DefaultIfEmpty    Operator = "${N:-x}" // x when N is not set or is empty
	DefaultIfUnset    Operator = "${N-x}"  // x when N is not set
	RequiredNotEmpty  Operator = "${N:?x}" // an error when N is not set or is empty
	RequiredSet       Operator = "${N?x}"  // an error when N is not set
	AlternativeFilled Operator = "${N:+x}" // x when N is set and not empty
	AlternativeSet    Operator = "${N+x}"  // x when N is set
)
