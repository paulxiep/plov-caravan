// Package resolve checks what the schema of a definition cannot say, and holds
// the facts that follow from a definition.
//
// It works on the typed value. A fact, such as which entry provides a wagon or
// who calls it, is derived once, in facts.go, and every rule reads it there. A
// rule states what a definition must keep, and raises a finding where it does
// not. The findings of one call come back sorted, and there are at most a
// hundred of them.
//
// Nothing here reads the environment or the clock. What a rule needs of
// the project's files, the caller supplies.
package resolve

import (
	"fmt"
	"io/fs"
	"slices"
	"sync"

	"github.com/paulxiep/caravan/definition"
	"github.com/paulxiep/caravan/internal/bound"
	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/display"
	"github.com/paulxiep/caravan/internal/load"
)

// Inputs are what a definition is checked against. The caller opens the files.
type Inputs struct {
	// Compose is the compose file. When nil there is none, which is an error only
	// on a target that needs one.
	Compose *ComposeFile
	// Source is the project's tree, rooted at the definition's directory. The rules
	// list the directories that entries name in "path", and open no file. When nil
	// nothing is looked at, and only the languages that are stated are known.
	Source fs.FS
}

// Selection says which targets a call checks. The zero value is OneTarget("").
type Selection struct {
	every bool
	name  string
}

// EveryTarget selects every target of the definition, whatever default it has.
func EveryTarget() Selection { return Selection{every: true} }

// OneTarget selects one target. An empty name selects the sole target, or else
// the default one.
func OneTarget(name string) Selection { return Selection{name: name} }

// Result is what one call found.
type Result struct {
	// Facts are the facts of the definition and of the selected targets. They do
	// not change afterwards, whatever becomes of the definition. They are nil
	// when the call stopped because the definition asks for too much work.
	//
	// All who hold a copy of the result share them. They are read through their methods,
	// and nothing is assigned through the pointer.
	Facts *Facts
	// Findings are all findings, in a fixed order, with what each is about.
	Findings []Finding
	// Diagnostics are the findings as they are reported: sorted, and cut to at
	// most bound.Most.
	Diagnostics diag.Diagnostics
}

// Check derives the facts of a definition and applies the rules to it. The
// definition must be one the schema accepts: this package judges no structure.
//
// To check one target, pass OneTarget with its name, or with "" for the sole or
// the default one. To check all of them, pass EveryTarget, once: a fault of the
// definition alone is then found once, where a call for each target would find it
// each time.
//
// The rules of the definition look at the whole of it, whichever targets are
// selected, and run also when no target could be. The rules of a target look at
// the selected ones only.
func Check(d *definition.Definition, in Inputs, selected Selection) Result {
	return checkWithin(d, in, selected, maxWork)
}

func checkWithin(d *definition.Definition, in Inputs, selected Selection, budget int) Result {
	return newCheck(d, in, selected, budget).run(selected)
}

// newCheck begins a call. What its looks cost is settled by the texts that they can
// handle: those of the definition, and the name that the caller selects by. The names of
// the files are in no words but those of a position, and all findings share them.
func newCheck(d *definition.Definition, in Inputs, selected Selection, budget int) *check {
	if d == nil {
		d = &definition.Definition{}
	}
	c := &check{d: d, in: in, work: &work{left: budget}, words: wordsFor(d)}
	of := textsOf(d)
	c.work.carries(max(of.longest, len(selected.name)))
	c.work.pay(of.steps)
	return c
}

func (c *check) run(selected Selection) Result {
	d := c.d
	c.facts = deriveFacts(d, c.in.Source, c.work)
	targets := c.selectTargets(selected)
	c.facts.deriveTargets(d, targets, c.work)
	c.readCompose()
	if c.compose != nil {
		// A rule can tell the name of a service, too.
		for _, name := range c.compose.file.Names() {
			c.work.carries(len(name))
		}
	}
	for _, rule := range definitionRules {
		rule(c)
	}
	rules := targetRules
	if c.compose != nil {
		rules = slices.Concat(targetRules, composeRules)
	}
	for _, id := range targets {
		if t, ok := c.facts.Target(id); ok {
			for _, rule := range rules {
				rule(c, t)
			}
		}
	}
	if c.work.exhausted() {
		return c.tooLarge()
	}
	found := ordered(c.findings)
	return Result{Facts: c.facts, Findings: found, Diagnostics: bound.Cut(c.words.file, public(found), c.stopped)}
}

// check is one call.
type check struct {
	d     *definition.Definition
	in    Inputs
	facts *Facts
	// compose is nil when there is no compose file that could be read.
	compose *compose
	// stopped says that not everything was looked at. Each reader that can stop
	// before its end adds to it.
	stopped bool
	work    *work
	words   words

	findings []Finding
	// outside has the wording of callers that several findings name, and inside the
	// callers that several hints would leave.
	outside map[outsideKey]string
	inside  map[outsideKey]any
	// queueIDs and usableIDs are ids that hints list, once one has asked for them.
	queueIDs, usableIDs []string
	reaches             reaches
}

// raise adds a finding.
func (c *check) raise(code diag.Code, target string, about Subject, at part, message string, a advice) {
	if !c.work.take(workOf(a)) {
		return
	}
	d := diag.New(code, message)
	hint, fixes, remedy := c.words.hint(at, a)
	d.Hint = hint
	d.Pointer = c.words.view.Pointer(at.pointer)
	where := c.words.position(at)
	d.File, d.Line, d.Column = where.File, where.Line, where.Column
	c.findings = append(c.findings, Finding{
		Code: code, Target: target, Subject: about, Pointer: at.pointer, OnKey: at.onKey, Fixes: fixes, remedy: remedy, Diagnostic: d,
	})
}

// tooLarge is the result of a call that ran out of work: one finding, and
// nothing of what was found or derived before.
func (c *check) tooLarge() Result {
	c.findings, c.work = nil, &work{left: workOfFinding}
	c.raise(diag.DefinitionTooLarge, "", Subject{Kind: OfDefinition}, value(""),
		"the definition takes more work to check than Caravan does for one",
		advice{whole: true, rule: "what is checked grows with the number of targets, entries, wagons and resources, with how many of them refer to each other, with the length of the longest name or text, and with how many files stand in the directories that lead to the entries"})
	return Result{Findings: c.findings, Diagnostics: public(c.findings)}
}

// selectTargets returns the ids of the selected targets, sorted. A selection that
// names none is a finding, and then there are none.
func (c *check) selectTargets(s Selection) []string {
	ids := c.facts.targetIDs
	if s.every {
		return ids
	}
	choose := "choose a target of the definition" + c.words.among(OfTarget, ids)
	switch name := c.d.DefaultTarget; {
	case s.name != "":
		if _, ok := c.d.Targets[s.name]; ok {
			return []string{s.name}
		}
		// The name is the caller's and not a text of the definition.
		c.raise(diag.DefinitionUnknownTarget, "", Subject{Kind: OfDefinition, Part: s.name}, value(at("targets")),
			"the definition has no target "+quote(s.name), advice{whole: true, rule: choose})
	case len(ids) == 1:
		return ids
	case name != nil:
		if _, ok := c.d.Targets[*name]; ok {
			return []string{*name}
		}
		// The rule of default_target says so.
	case len(ids) > 1:
		c.raise(diag.DefinitionTargetRequired, "", Subject{Kind: OfDefinition}, value(""),
			fmt.Sprintf("the definition has %d targets and no default one, and none was chosen", len(ids)),
			advice{rule: choose, before: choose + ", or ", fixes: choosingID("/default_target", "the id of a target", OfTarget, ids, leadsOf.DefaultTarget...)})
	}
	return nil
}

// wordsFor decides what the findings about a definition may show and advise.
//
// A definition that is still as it was loaded has positions, and the text
// written for it. One that was changed since has neither, and one built in Go
// never had a text. Neither of those has text that is read in more than one
// place, so that advice about them is free.
func wordsFor(d *definition.Definition) words {

	loaded := !d.Positions.Empty() || d.Positions.Digest() != ""
	if !loaded {
		return words{view: display.Built()}
	}
	if digest, err := load.Digest(d); err != nil || digest != d.Positions.Digest() {
		return words{view: display.Changed()}
	}
	root, _ := d.Positions.At("")
	return words{
		view: display.Written(d.Positions.Own), plain: d.Positions.Plain,
		tree:      sync.OnceValue(func() any { return treeOf(d) }),
		positions: d.Positions, file: root.File,
	}
}
