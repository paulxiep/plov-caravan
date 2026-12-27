package structure

import (
	"strings"

	"github.com/paulxiep/caravan/internal/diag"
)

// special is a key or a value that the schema refuses as it refuses any other,
// and of which more can be said.
type special struct {
	// at is the place, as a JSON Pointer in which * stands for any one name or
	// index. For a key it is the place of the key itself.
	at string
	// value is the refused value. It is empty where the key is refused.
	value string
	// code replaces the structural code, and what names the key or the value in
	// the message. With the zero Code only the hint is replaced.
	code diag.Code
	what string
	// fact is what more there is to say. It tells the author to do nothing, since
	// nothing in it is tried.
	fact string
	// write is the value to propose first in its place.
	write string
}

const (
	laterFact = `this version of the format does not have it`
	byID      = `the composition "by-id"`
)

// specials is keyed by place, so that the same word anywhere else, such as a
// resource named "stream", is untouched.
var specials = []special{
	{at: "/entries/*/triggers/*/http/public", code: diag.DefinitionLaterVersion, what: `the key "public" of an http trigger`, fact: laterFact},
	{at: "/entries/*/triggers/*/http/domain", code: diag.DefinitionLaterVersion, what: `the key "domain" of an http trigger`, fact: laterFact},
	{at: "/entries/*/triggers/*/http/health", code: diag.DefinitionLaterVersion, what: `the key "health" of an http trigger`, fact: laterFact},
	{at: "/entries/*/triggers/*/http/websockets", code: diag.DefinitionLaterVersion, what: `the key "websockets" of an http trigger`, fact: laterFact},
	{at: "/targets/*/dns_zone", code: diag.DefinitionLaterVersion, what: `the key "dns_zone" of a target`, fact: laterFact},

	{at: "/resources/*/type", value: "stream", code: diag.DefinitionReserved, what: `the resource type "stream"`},
	{at: "/entries/*/triggers/*/stream", code: diag.DefinitionReserved, what: `the trigger "stream"`},
	{at: "/targets/*/entries/*", value: "lambda", code: diag.DefinitionReserved, what: `the placement "lambda" for an entry`},
	{at: "/targets/*/entries/*", value: "batch", code: diag.DefinitionReserved, what: `the placement "batch" for an entry`},
	{at: "/targets/*/entries/*", value: "function", code: diag.DefinitionReserved, what: `the placement "function" for an entry`},
	{at: "/resources/*/composition", value: "by-id", code: diag.DefinitionReserved, what: byID},
	{at: "/targets/*/default_composition", value: "by-id", code: diag.DefinitionReserved, what: byID},
	{at: "/targets/*/composition/*", value: "by-id", code: diag.DefinitionReserved, what: byID},
	{at: "/targets/*/composition/*/mode", value: "by-id", code: diag.DefinitionReserved, what: byID},

	{at: "/resources/*/type", value: "llm", code: diag.DefinitionDeclined, what: `the resource type "llm"`,
		fact: `a model is not a resource: an entry calls it from its own code`},

	{at: "/targets/*/runtime", value: "fargate", write: "aws"},
	{at: "/targets/*/seams/*", value: "lambda", write: "function"},
}

// onKey says whether the row is about a key, and not about a value.
func (s special) onKey() bool { return s.value == "" }

// specialOf returns the row for a failure, if there is one.
func specialOf(f fault) (special, bool) {
	written, isText := f.value.(string)
	for _, s := range specials {
		if !matches(s.at, f.place) {
			continue
		}
		if s.onKey() && f.Keyword == "additionalProperties" ||
			!s.onKey() && f.Keyword == "enum" && isText && s.value == written {
			return s, true
		}
	}
	return special{}, false
}

// message says which of the three a special with a code is.
func (s special) message() string {
	switch s.code {
	case diag.DefinitionLaterVersion:
		return s.what + " belongs to a later version of the format"
	case diag.DefinitionReserved:
		return s.what + " is reserved: no version of the format reads it yet"
	}
	return s.what + " is not supported by Caravan"
}

// matches says whether a place, given by its tokens, is one a pattern names.
func matches(pattern string, place []string) bool {
	rest := pattern
	for _, token := range place {
		if rest == "" {
			return false
		}
		var step string
		if step, rest = rest[1:], ""; strings.Contains(step, "/") {
			i := strings.IndexByte(step, '/')
			step, rest = step[:i], step[i:]
		}
		if step != "*" && step != token {
			return false
		}
	}
	return rest == ""
}
