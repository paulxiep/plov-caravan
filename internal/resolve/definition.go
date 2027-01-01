package resolve

import (
	"context"

	"github.com/paulxiep/caravan/definition"
	"github.com/paulxiep/caravan/internal/bound"
	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/load"
	"github.com/paulxiep/caravan/internal/structure"
)

// Definition judges the whole of a definition: its structure first, by the schema that a
// text is judged by, and then what Check judges. Where the structure is wrong, nothing that
// depends on it is asked, and the result has those diagnostics alone.
//
// The definition may come from a text, from a text and be changed since, or be built in Go.
// What it comes to when it is written out is counted before it is written for the schema,
// and one that is past a limit gives one finding and is asked nothing more.
//
// The error is that of the context, once it has ended. The hints are those of
// load.Definition.
func Definition(ctx context.Context, d *definition.Definition, in Inputs, selected Selection, hints ...structure.KeyHint) (Result, error) {
	return definitionWithin(ctx, d, in, selected, largest, hints...)
}

func definitionWithin(ctx context.Context, d *definition.Definition, in Inputs, selected Selection, most extent, hints ...structure.KeyHint) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	c := newCheckOf(d, in, selected, maxWork, most)
	c.work.ended = func() bool { return ctx.Err() != nil }
	if c.garbled {
		return c.notText(), ctx.Err()
	}
	if !c.over && !c.work.exhausted() {
		if found := c.structure(hints); len(found) > 0 {
			return Result{Diagnostics: found, refused: map[string]bool{"": true}}, ctx.Err()
		}
	}
	r := c.run(selected)
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	return r, nil
}

// diagnose asks the schema about a definition. A test puts one that counts in its place, and
// must not be a parallel one.
var diagnose = (*structure.Schema).Diagnose

// structure returns what the schema refuses. A definition that was loaded and is unchanged has
// been asked about before, and is asked about again: whether it is unchanged is known by its
// digest alone, which its maker could have set.
func (c *check) structure(hints []structure.KeyHint) diag.Diagnostics {
	schema, err := structure.Definition()
	if err != nil {
		return c.ourFault("its schema cannot be used")
	}
	tree := treeOf(c.d)
	if tree == nil {
		return c.ourFault("it cannot be written as JSON")
	}
	report := diagnose(schema, tree, structure.Given{KeyHints: hints, Plain: c.words.plain, View: c.words.view})
	return load.Advised(c.words.file, report, func(pointer string, onKey bool) definition.Position {
		return c.words.position(part{pointer, onKey})
	})
}

// ourFault reports what can only be a defect of Caravan's.
func (c *check) ourFault(failed string) diag.Diagnostics {
	return load.OurFault(c.words.file, failed)
}

// notText is the result for a definition with a key or a text that is not UTF-8. A text that
// was read has none. JSON cannot hold it, and what would be written in its place is another
// text, so nothing else is asked.
func (c *check) notText() Result {
	c.findings, c.work = nil, &work{left: workOfFinding}
	c.raise(diag.DefinitionSyntax, "", Subject{Kind: OfDefinition}, value(""),
		"a name or a text of the definition is not valid UTF-8",
		advice{whole: true, rule: "give each name and each text as UTF-8"})
	return Result{Findings: c.findings, Diagnostics: bound.Cut(c.words.file, public(c.findings), false), refused: map[string]bool{"": true}}
}
