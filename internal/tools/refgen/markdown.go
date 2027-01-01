package main

import (
	"fmt"
	"strings"
)

// page collects the document.
type page struct{ b strings.Builder }

func (p *page) heading(level int, title string) {
	fmt.Fprintf(&p.b, "%s %s\n\n", strings.Repeat("#", level), title)
}

func (p *page) para(format string, args ...any) { fmt.Fprintf(&p.b, format+"\n\n", args...) }

// table writes a table. The cells are markdown already.
func (p *page) table(head []string, rows [][]string) {
	line := func(cells []string) { fmt.Fprintf(&p.b, "| %s |\n", strings.Join(cells, " | ")) }
	line(head)
	rule := make([]string, len(head))
	for i := range rule {
		rule[i] = "---"
	}
	line(rule)
	for _, r := range rows {
		line(r)
	}
	p.b.WriteString("\n")
}

var prose = strings.NewReplacer(
	`\`, `\\`, "`", "\\`", "|", `\|`, "*", `\*`, "<", `\<`, "[", `\[`, "]", `\]`,
	"{", `\{`, "}", `\}`, "\n", " ", "\r", " ")

// text writes plain words, so that none of them is read as markup.
func text(s string) string { return prose.Replace(s) }

var literal = strings.NewReplacer("|", `\|`, "\n", `\n`, "\r", `\r`)

// code writes a code span, which can stand in a table. In one only the bar, which would end the
// cell, and a line end need another form. None of what is written has a backtick.
func code(s string) string { return "`" + literal.Replace(s) + "`" }

// codes writes several code spans, and none where there are none.
func codes[T ~string](values []T, none string) string {
	if len(values) == 0 {
		return none
	}
	out := make([]string, len(values))
	for i, v := range values {
		out[i] = code(string(v))
	}
	return strings.Join(out, ", ")
}
