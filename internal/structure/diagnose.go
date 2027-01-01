package structure

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/display"
)

// KeyHint is a source of hints for unknown keys, and for the words that the format from
// before there was a version had and this one has not. It returns the hint for the key it
// is asked about or, when it knows nothing of the key, "". Where the key stands for
// one the format has in that object, key is that one: if it is required and missing,
// it is not reported as well.
//
// Such a word is a value, as the placement "lambda" is, or the key of a trigger. The code
// and the message of its finding are those of this package, and the source gives the hint
// alone.
//
// A hint of a source is not tried against the schema, so the source answers for it.
type KeyHint func(Asked) (hint, key string)

// Asked is what a source of hints is asked with.
type Asked struct {
	// Value is the whole value the key or the word is in. It is not to be changed.
	Value any
	// Pointer is the JSON Pointer of the key, or of the value that is the word. It is the
	// exact one, and can have text in it that may not be shown. A hint therefore repeats
	// nothing of it, and nothing of Value: it names keys of the format, and no key that
	// was written.
	Pointer string
	// Advise says whether the hint may tell an edit. Where it is false the source
	// explains the rule for the key or the word and names no edit. It leaves out why: the
	// finding is marked as Withheld, and who shows it says so. The source knows the
	// same keys either way, and returns the same key for them.
	Advise bool
	// Returned are the pointers, as Pointer is one, of all findings that the caller returns, so
	// that a source can work out the hints for them together. It is nil where the caller has
	// not said that. See Report.Returns.
	Returned []string
	// Plain answers for any other part an edit would touch, as Given.Plain does. It is
	// never nil.
	Plain func(pointer string, onKey bool) bool
}

// Given is what the caller knows of a value beyond the value itself.
type Given struct {
	// KeyHints are the sources of hints for unknown keys and old words, asked in order.
	KeyHints []KeyHint
	// Plain says whether a part of the value may be given edit advice: whether an
	// edit of what is written for it changes this part and nothing else. With onKey
	// it is asked about the key written at the pointer (renaming it, taking the
	// member out or moving it), and without it about the value there (changing it,
	// or adding to it). It is nil when every part is plain, as in a value built in
	// Go.
	Plain func(pointer string, onKey bool) bool
	// View decides what of the written text the findings show: display.Written for a
	// value read from a text, display.Built for one built in Go, and display.Changed for
	// one that was loaded and changed since. The zero View shows fixed words only.
	View display.View
}

// Finding is one diagnostic and what at its pointer it is about.
//
// The Pointer of the diagnostic is the public one. It is the longest beginning of
// Exact in which every key may be shown, so two findings can have the same.
type Finding struct {
	diag.Diagnostic
	// Exact is the JSON Pointer of what the finding is about. It is for looking up a
	// position and for telling findings apart, and is not to be shown.
	Exact string
	// OnKey says that it is about the key written at Exact, and not about the
	// value the key holds. A missing key is about the value that lacks it.
	OnKey bool
	// Withheld says that edit advice was withheld because the part is not plain.
	// The hint then states what the format asks of the place, and nothing else.
	Withheld bool
}

// Report is what the schema refuses in one value. The value must not change
// while the report is in use, and one goroutine at a time may use it.
type Report struct {
	schema   *Schema
	root     any
	given    Given
	shows    shows
	problems []problem
	nodes    map[string]node // by the location of a keyword, the object that has it
	checks   int             // how often the schema was asked about a value or a part of it
	returned []string        // the exact pointers of the findings that the caller returns, or nil
}

// problem is a failure that is a finding of its own. Its words are made when
// they are asked for, since there can be far more problems than are shown.
type problem struct {
	Failure
	at   string // the pointer of the finding
	code string
	// missing has, for an unknown key, the keys that are missing from its object.
	missing []string
}

// Diagnose finds what the schema refuses in a definition: nothing when it accepts
// it. The value is the one Check takes.
//
// There is one finding for each problem, sorted by pointer, code, key and
// message. Which there are and how they are sorted does not depend on their
// hints. The schema is asked once, about the whole value, and the rest is work in
// proportion to what it refuses. A hint costs more: see Advise.
//
// The caller must have bounded the value, in two ways besides the one Check asks
// for. Each failure holds its whole pointer, so a long key above many refused
// values costs memory in proportion to the product of the two; a pointer is a
// step for each level, so depth counts the same way. A reader of text can refuse
// such a value before it is built. For one built in Go, that is on its maker.
func (s *Schema) Diagnose(value any, given Given) *Report {
	r := &Report{schema: s, root: value, given: given, shows: shows{view: given.View}, nodes: map[string]node{}}
	failures := r.check(value)
	r.problems = make([]problem, 0, len(failures))
	for len(failures) > 0 {
		// The failures of one object or value stand side by side.
		n := 1
		for n < len(failures) && failures[n].Pointer == failures[0].Pointer {
			n++
		}
		r.add(failures[:n])
		failures = failures[n:]
	}
	slices.SortFunc(r.problems, func(a, b problem) int {
		return cmp.Or(r.compare(a, b), compare(a.Failure, b.Failure))
	})
	r.problems = slices.CompactFunc(r.problems, func(a, b problem) bool { return r.compare(a, b) == 0 })
	return r
}

// Len returns how many findings there are.
func (r *Report) Len() int { return len(r.problems) }

// Finding returns finding i, from 0, without a hint. It has its pointers, a message
// and no file, line or column. Exact is that of the refused value, that of
// an unknown key, or that of the object which lacks a key; at the root it is
// empty. OnKey tells the unknown key from the other two.
func (r *Report) Finding(i int) Finding {
	p := r.problems[i]
	f := r.fault(p)
	code, message := f.words()
	d := diag.New(code, message)
	d.Pointer = r.shows.view.Pointer(p.at)
	return Finding{Diagnostic: d, Exact: p.at, OnKey: f.onKey}
}

// Returns says which findings the caller returns, by their numbers, before it asks for the
// first hint. Without it each source has to answer for one finding at a time. Neither changes
// what the findings are.
func (r *Report) Returns(numbers []int) {
	r.returned = make([]string, 0, len(numbers))
	for _, i := range numbers {
		r.returned = append(r.returned, r.problems[i].at)
	}
}

// Advise returns the same finding with its hint, which is never empty.
//
// Where the part is plain, a hint that proposes a change, such as another value
// or another key, is given only when the schema accepts that change, and where a
// hint has several of them, each alone. For an unknown key and for a word of the older
// format the sources are asked first, in order, and the first hint is taken. Without
// one, the hint is the closest key of that place, or the values it takes.
//
// Where the part is not plain, no change is tried and the hint is a constraint of
// the place, or the explanation of a source.
//
// It asks the schema about the part of the value that bears on the finding, once
// before and once after each change it tries. The other findings cost nothing.
func (r *Report) Advise(i int) Finding { return r.advise(i).Finding }

// finding is a Finding with how its hint was made.
type finding struct {
	Finding
	proposes []proposal // the edits the hint tells
	limit    constraint // where advice was withheld, all that the hint says
	source   bool       // whether the hint is that of a source
}

// advise is the one place a hint is made.
func (r *Report) advise(i int) finding {
	f := r.fault(r.problems[i])
	out := finding{Finding: r.Finding(i)}
	plain := r.plain(out.Exact, out.OnKey)
	out.Withheld = !plain
	if f.asksSources() {
		for _, source := range r.given.KeyHints {
			if out.Hint, _ = r.ask(source, out.Exact, plain); out.Hint != "" {
				out.source = true
				return out
			}
		}
	}
	if !plain {
		out.limit = f.rule().limit(f.spot())
		out.Hint = out.limit.text
		return out
	}
	out.Hint, out.proposes = f.choose(f.advice())
	return out
}

// plain says whether a part may be given edit advice, see Given.Plain.
func (r *Report) plain(pointer string, onKey bool) bool {
	return r.given.Plain == nil || r.given.Plain(pointer, onKey)
}

// ask asks a source of hints about the unknown key or the old word at a pointer.
func (r *Report) ask(source KeyHint, pointer string, advise bool) (hint, key string) {
	return source(Asked{Value: r.root, Pointer: pointer, Advise: advise, Returned: r.returned, Plain: r.plain})
}

func (r *Report) check(value any) []Failure {
	r.checks++
	return r.schema.Check(value)
}

// add takes the failures at one pointer. Two of them can be one problem: a value
// that is longer than both of two bounds, and a missing key that is there under a
// misspelled name.
func (r *Report) add(failures []Failure) {
	first := len(r.problems)
	var missing []string
	overLong := false
	for _, x := range failures {
		if x.Keyword == "required" {
			missing = append(missing, x.Member)
		}
		overLong = overLong || x.Keyword == "maxLength"
	}
	meant := map[string]bool{} // the missing keys that unknown ones stand for
	for _, x := range failures {
		p := problem{Failure: x, at: x.Pointer}
		f := r.fault(p)
		if f.unknown() {
			p.missing = missing
			f.missing = missing
			if _, special := specialOf(f); !special && len(missing) > 0 {
				meant[f.standsFor()] = true
			}
		}
		if f.onKey {
			p.at = pointer(f.place)
		}
		if t, ok := f.value.(string); ok && x.Keyword == "pattern" && overLong {
			if form, ok := f.node.form(); ok && form.tooLong(t) {
				continue // the lower of the two bounds says it
			}
		}
		p.code = f.code().String()
		r.problems = append(r.problems, p)
	}
	if len(meant) > 0 {
		kept := slices.DeleteFunc(r.problems[first:], func(p problem) bool {
			return p.Keyword == "required" && p.Pointer == failures[0].Pointer && meant[p.Member]
		})
		r.problems = r.problems[:first+len(kept)]
	}
}

// compare orders problems. Messages are made only for two that are equal in the
// rest, which are few: they are at one place, and have one code and one key. They
// have all of the text, so that withholding some of it makes no two equal.
func (r *Report) compare(a, b problem) int {
	if c := cmp.Or(cmp.Compare(a.at, b.at), cmp.Compare(a.code, b.code), cmp.Compare(a.Member, b.Member)); c != 0 {
		return c
	}
	_, first := r.fault(a).telling().words()
	_, second := r.fault(b).telling().words()
	return cmp.Compare(first, second)
}

// fault is a failure with what is needed to put it in words.
type fault struct {
	Failure
	report  *Report
	schema  *Schema
	shows   shows
	root    any      // the whole value
	value   any      // the value at Pointer
	place   []string // the tokens of the finding's place
	onKey   bool     // whether the finding is about the key at place
	node    node     // the schema object that refused the value
	missing []string // as in problem
}

func (r *Report) fault(p problem) fault { return r.faultIn(r.root, p) }

// telling returns the fault with words that have all of the text, for comparing two
// faults and for nothing else.
func (f fault) telling() fault {
	f.shows.all = true
	return f
}

// faultIn is fault for a failure of another value, such as a part of the whole.
func (r *Report) faultIn(root any, p problem) fault {
	n, ok := r.nodes[p.Location]
	if !ok {
		n = r.schema.nodeAt(holder(p.Location))
		r.nodes[p.Location] = n
	}
	at := tokensOf(p.Pointer)
	f := fault{Failure: p.Failure, report: r, schema: r.schema, shows: r.shows, root: root,
		value: valueAt(root, at), place: at, node: n, missing: p.missing}
	if p.Keyword == "additionalProperties" {
		f.place, f.onKey = append(at, p.Member), true
	}
	return f
}

// unknown says whether the failure is a key the object cannot have, and not one
// of a map of names.
func (f fault) unknown() bool {
	names := f.node["patternProperties"] != nil && len(f.node.keys()) == 0
	return f.Keyword == "additionalProperties" && !names
}

// rules says for each keyword of the schema that can fail how it is put in
// words. The other keywords either hold no value to a rule or only lead to these:
// $ref, properties, patternProperties, items, if, then.
//
//	keyword               code
//	additionalProperties  invalid-name, in a map of names; elsewhere, see unknownKey
//	required              missing-key
//	type                  wrong-type
//	pattern, maxLength    invalid-value; where the value is a name, invalid-name
//	const, enum           invalid-value
//	minimum, maximum      invalid-value
//	minProperties         invalid-value
//	oneOf                 invalid-value
var rules = map[string]rule{
	"additionalProperties": {always(diag.DefinitionInvalidName), nameMessage, nameLimit, nameAdvice},
	"required":             {always(diag.DefinitionMissingKey), missingMessage, missingLimit, missingAdvice},
	"type":                 {typeCode, typeMessage, typeLimit, typeAdvice},
	"pattern":              {formCode, formMessage, textLimit, formAdvice},
	"maxLength":            {lengthCode, lengthMessage, textLimit, lengthAdvice},
	"const":                {valueCode, valueMessage, valueLimit, valueAdvice},
	"enum":                 {valueCode, valueMessage, valueLimit, valueAdvice},
	"minimum":              {rangeCode, rangeMessage, rangeLimit, rangeAdvice},
	"maximum":              {rangeCode, rangeMessage, rangeLimit, rangeAdvice},
	"minProperties":        {always(diag.DefinitionInvalidValue), sizeMessage, sizeLimit, sizeAdvice},
	"oneOf":                {choiceCode, choiceMessage, choiceLimit, choiceAdvice},
}

var unknownKey = rule{always(diag.DefinitionUnknownKey), unknownMessage, keyLimit, unknownAdvice}

// otherwise is the rule for a failure without one, or without the detail its own
// needs: it is still a finding.
var otherwise = rule{always(diag.DefinitionInvalidValue), otherMessage, noLimit,
	func(fault) advice { return words(reference) }}

func (f fault) rule() rule {
	if f.unknown() {
		return unknownKey
	}
	if r, ok := rules[f.Keyword]; ok && r.code(f) != (diag.Code{}) {
		return r
	}
	return otherwise
}

func (f fault) code() diag.Code {
	if s, ok := specialOf(f); ok && s.code != (diag.Code{}) {
		return s.code
	}
	return f.rule().code(f)
}

// words returns the code and the message.
func (f fault) words() (diag.Code, string) {
	if s, ok := specialOf(f); ok && s.code != (diag.Code{}) {
		return s.code, s.message()
	}
	r := f.rule()
	return r.code(f), r.message(f)
}

func (f fault) advice() advice {
	if s, ok := specialOf(f); ok {
		return f.special(s)
	}
	return f.rule().advise(f)
}

func always(code diag.Code) func(fault) diag.Code { return func(fault) diag.Code { return code } }

func codeIf(ok bool, code diag.Code) diag.Code {
	if !ok {
		return diag.Code{}
	}
	return code
}

func otherMessage(f fault) string {
	switch {
	case f.onKey:
		return "the key" + f.member() + " of " + f.subject() + " is not valid"
	case f.Member != "":
		return fmt.Sprintf("the key %s of %s is not valid", quote(f.Member), f.subject())
	}
	return "the value of " + f.subject() + " is not valid"
}

func (f fault) special(s special) advice {
	hint := oneOf(f.node.options())
	switch {
	case s.write != "":
		hint.offers = slices.Insert(hint.offers, 0, propose(write(s.write)))
	case s.onKey():
		hint = words(cmp.Or(s.fact, keysHere(f.choices()).text))
		if o, ok := f.oneTooMany(""); ok {
			hint.offers = append(hint.offers, o)
		} else if s.code == diag.DefinitionLaterVersion {
			hint.offers = append(hint.offers, offer{ways: []proposal{{action: removeKey}}, why: s.fact})
		}
	case s.fact != "":
		hint = words(s.fact)
	}
	return hint
}

// choices returns what the refused key could have been.
func (f fault) choices() []string { return f.schema.knownKeys(f.Location) }

// oneOf is the advice where a place takes only the values given: each that does
// is proposed. One that asks for more, such as another key, is not.
func oneOf(values []any) advice {
	var ways []proposal
	for _, v := range values {
		ways = append(ways, write(v))
	}
	return advice{words: valuesHere(values).text, offers: []offer{{ways: ways, listed: true}}}
}

func unknownMessage(f fault) string {
	return "unknown key" + f.member() + " in " + f.subject()
}

// near returns the key that an unknown one was likely meant to be, or "".
func (f fault) near() string { return nearest(f.Member, f.choices(), f.missing) }

// standsFor returns the key that an unknown one stands for: what a source says
// of it, or the key it is near to. If that key is missing, the two are one
// problem. It holds whether or not the schema accepts what the unknown key has
// under the other name, so that no change needs to be tried for it.
func (f fault) standsFor() string {
	for _, source := range f.report.given.KeyHints {
		if hint, key := f.report.ask(source, pointer(f.place), false); hint != "" {
			return key
		}
	}
	return f.near()
}

func unknownAdvice(f fault) advice {
	known, near := f.choices(), f.near()
	object, _ := f.value.(map[string]any)
	_, stated := object[near]

	hint := words(keysHere(known).text)
	why := hint.words
	if len(known) == 0 {
		why = ""
	}
	if near != "" && stated {
		why = quote(near) + " is there as well"
	} else if near != "" {
		closest := "the closest key here is " + quote(near) + ", which takes " + f.schema.member(f.Location, near).takes()
		rename := propose(proposal{action: renameKey, key: near, guess: true, instead: closest})
		if slices.Contains(f.missing, near) {
			// The finding is also that of the missing key, which would stay if the
			// author only removed this one.
			return advice{words: closest, offers: []offer{rename}}
		}
		hint.offers = append(hint.offers, rename)
	}
	if o, ok := f.oneTooMany(near); ok && !stated {
		hint.offers = append(hint.offers, o)
	}
	hint.offers = append(hint.offers, offer{ways: []proposal{{action: removeKey}}, why: why})
	return hint
}

// oneTooMany returns the ways out for a key of an object that may have only one
// of several, and has one: to remove it, and where it was meant to be another of
// them, to give it an item of its own under that name.
func (f fault) oneTooMany(meant string) (offer, bool) {
	if !f.schema.oneOfSeveral(f.Location) {
		return offer{}, false
	}
	object, _ := f.value.(map[string]any)
	known := f.choices()
	stated := slices.DeleteFunc(slices.Clone(known), func(k string) bool { _, ok := object[k]; return !ok })
	if len(stated) == 0 {
		return offer{}, false
	}
	verb := "is"
	if len(stated) > 1 {
		verb = "are"
	}
	o := offer{ways: []proposal{{action: removeKey}},
		why: fmt.Sprintf("%s %s there, and only one of %s can be", list(stated, "and"), verb, list(known, "and"))}
	if meant != "" {
		o.ways = append(o.ways, proposal{action: moveKey, key: meant})
	}
	return o, true
}

func nameMessage(f fault) string {
	kind := "a key here"
	if n, ok := namedAt(f.place); ok {
		kind = n.kind
	}
	key, shown := f.shows.key(f.place)
	name := "this key"
	if shown {
		name = quote(key)
	}
	message := name + " cannot be the name of " + kind
	form, ok := f.node.nameForm()
	if !ok {
		return message
	}
	if form.tooLong(f.Member) {
		return length(message+": it", key, shown, form.most)
	}
	return message + ": " + form.rule
}

func nameAdvice(f fault) advice {
	form, ok := f.node.nameForm()
	if !ok {
		return words("choose another name")
	}
	if form.tooLong(f.Member) {
		return words(shorten(form.most))
	}
	hint := words(form.advice())
	if r, ok := form.repaired(f.Member); ok {
		hint.offers = []offer{propose(proposal{action: renameKey, key: r, echoes: true, instead: "a name of that form is " + quote(r)})}
	}
	return hint
}

func missingMessage(f fault) string {
	return fmt.Sprintf("the key %s is missing from %s", quote(f.Member), f.subject())
}

func missingAdvice(f fault) advice {
	hint := words("add " + quote(f.Member))
	if n := f.schema.member(f.Location, f.Member); n != nil {
		says := n.says()
		if options := n.options(); len(options) > 0 {
			says = cmp.Or(n.describes(), says)
			var ways []proposal
			for _, v := range options {
				ways = append(ways, proposal{action: addKey, key: f.Member, value: v})
			}
			hint.offers = []offer{{ways: ways, listed: true}}
		}
		hint.words += ": " + says
	}
	return hint
}

func typeCode(f fault) diag.Code { return codeIf(len(f.Want) > 0, diag.DefinitionWrongType) }

// kindTaken says in words what a value of the wrong type should have been.
func (f fault) kindTaken() string {
	if takes, ok := unions[f.Location]; ok {
		return takes
	}
	return f.node.takes()
}

func typeMessage(f fault) string {
	if f.value == nil {
		return fmt.Sprintf("%s has no value: it must be %s", f.subject(), f.kindTaken())
	}
	return fmt.Sprintf("%s must be %s, not %s", f.subject(), f.kindTaken(), f.typed())
}

func typeAdvice(f fault) advice {
	kind := f.node["type"]
	hint := words("write " + f.kindTaken())
	if options := f.schema.optionsAt(f.Location, f.node); len(options) > 0 {
		hint = oneOf(options)
	} else if form, ok := f.node.form(); ok {
		hint = words(form.advice())
	}
	if f.value == nil {
		if kind == "object" {
			hint = words("write a map, with each key and its value")
			hint.offers = []offer{propose(write(map[string]any{}))}
		}
		return hint
	}
	_, isList := f.value.([]any)
	_, isMap := f.value.(map[string]any)
	first := func(v any) { hint.offers = slices.Insert(hint.offers, 0, propose(rewrite(v))) }
	switch kind {
	case "string":
		if !isList && !isMap {
			first(plain(f.value))
		}
	case "integer", "boolean":
		if s, ok := f.value.(string); ok {
			if v, ok := unquoted(s); ok {
				first(v)
			}
		}
	case "array":
		hint = words("write a list, in which each item is " + f.schema.itemTakes(f.node))
		first([]any{f.value})
	case "object":
		if !isMap {
			hint = words("write it as a map, with each key and its value")
		}
	}
	return hint
}

// codeFor returns the code for a text of the wrong form or length.
func (n node) codeFor() diag.Code {
	if f, ok := n.form(); ok && f.name {
		return diag.DefinitionInvalidName
	}
	return diag.DefinitionInvalidValue
}

func formCode(f fault) diag.Code {
	_, known := f.node.form()
	_, isText := f.value.(string)
	return codeIf(known && isText, f.node.codeFor())
}

func formMessage(f fault) string {
	form, _ := f.node.form()
	written, _ := f.value.(string)
	if form.tooLong(written) {
		return f.tooLongMessage(written, form.most)
	}
	return f.cannotBe() + ": " + form.rule
}

func formAdvice(f fault) advice {
	form, _ := f.node.form()
	written, _ := f.value.(string)
	if form.tooLong(written) {
		return words(shorten(form.most))
	}
	hint := words(form.advice())
	if r, ok := form.repaired(written); ok {
		hint.offers = []offer{propose(rewrite(r))}
	}
	return hint
}

func (f fault) tooLongMessage(written string, most any) string {
	return length(f.subject(), written, f.valueShown(), most)
}

func lengthCode(f fault) diag.Code {
	_, isText := f.value.(string)
	return codeIf(isText && len(f.Want) == 1, f.node.codeFor())
}

func lengthMessage(f fault) string {
	written, _ := f.value.(string)
	return f.tooLongMessage(written, f.Want[0])
}

func lengthAdvice(f fault) advice {
	return words("shorten it to " + f.Want[0] + " characters or fewer")
}

func valueCode(f fault) diag.Code { return codeIf(len(f.Want) > 0, diag.DefinitionInvalidValue) }

func valueMessage(f fault) string {
	return f.cannotBe() + ": it takes " + list(f.Want, "or")
}

func valueAdvice(f fault) advice {
	if written, ok := f.value.(string); ok && len(f.Want) > 1 {
		if meant := slip(written, f.Want); meant != "" {
			hint := words("the closest value here is " + quote(meant))
			hint.offers = []offer{propose(proposal{action: setValue, value: meant, guess: true})}
			return hint
		}
	}
	return oneOf(f.node.options())
}

func rangeCode(f fault) diag.Code { return codeIf(len(f.Want) == 1, diag.DefinitionInvalidValue) }

func rangeMessage(f fault) string {
	return f.cannotBe() + ": it must be " + f.node.takes()
}

func rangeAdvice(f fault) advice {
	if f.Keyword == "maximum" {
		return words("write " + f.Want[0] + " or less")
	}
	return words("write " + f.Want[0] + " or more")
}

func sizeMessage(f fault) string {
	if keys := f.node.keys(); len(keys) > 0 {
		return fmt.Sprintf("%s is empty: it takes at least one of the keys %s", f.subject(), list(keys, "and"))
	}
	return f.subject() + " is empty: it needs " + f.spot().kind
}

func sizeAdvice(f fault) advice {
	if keys := f.node.keys(); len(keys) > 0 {
		return words("add " + list(keys, "or"))
	}
	return words("add " + f.spot().kind)
}

func choiceCode(f fault) diag.Code {
	_, isMap := f.value.(map[string]any)
	return codeIf(isMap && len(f.Want) > 0, diag.DefinitionInvalidValue)
}

// stated returns those of the keys of a choice that are there.
func (f fault) stated() []string {
	object, _ := f.value.(map[string]any)
	var out []string
	for _, k := range f.Want {
		if _, ok := object[k]; ok {
			out = append(out, k)
		}
	}
	return out
}

func choiceMessage(f fault) string {
	if stated := f.stated(); len(stated) > 0 {
		return fmt.Sprintf("%s has the keys %s: it takes only one", f.subject(), list(stated, "and"))
	}
	return fmt.Sprintf("%s has none of the keys %s: it takes exactly one", f.subject(), list(f.Want, "and"))
}

func choiceAdvice(f fault) advice {
	stated := f.stated()
	if len(stated) == 0 {
		return words("add one of them")
	}
	hint := words(oneKeyOf(f.Want).text)
	if len(stated) > 1 {
		hint.offers = []offer{propose(proposal{action: splitItem, keys: stated})}
	}
	return hint
}
