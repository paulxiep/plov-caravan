package load

import (
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/display"
)

// TestHints holds the hint of each fault this package finds in a part of the value to
// how the part is written. For a plain part the hint may tell an edit. For one with an anchor,
// an alias or a merge key at, beside, around or inside it, the rule is told, with the one
// sentence that says why, and nothing of the text is repeated.
func TestHints(t *testing.T) {
	const (
		number  = "a number has at most 1,000 digits and is one a 64-bit float can hold, and text that looks like a number is in quotes"
		zero    = "a decimal integer of more than one digit does not have a zero as its first digit, and text that looks like a number is in quotes"
		inText  = "put it in quotes if it is text"
		tagRule = "keys and values are written without a tag, the word that starts with !"
		once    = "a map has each key once"
		cyclic  = "an alias stands for a value that is complete without it"
		merging = "<< takes a map, an alias of one, or a list of these"
	)
	deep := strings.Repeat("[", 64) + strings.Repeat("]", 64)
	deeper := strings.Repeat("[", 20_000)
	long := strings.Repeat("1", 70)
	for text, want := range map[string]struct {
		code diag.Code
		hint string
		rule bool // whether the hint is a rule, and ends with the sentence
	}{
		"a: 010\n":                  {diag.DefinitionUnsupportedValue, zero, false},
		"a: &x 010\n":               {diag.DefinitionUnsupportedValue, zero, true},
		"a: &x {b: 010}\n":          {diag.DefinitionUnsupportedValue, zero, true},
		"a: {<<: {b: 010}}\n":       {diag.DefinitionUnsupportedValue, zero, true},
		"a: {<<: {b: 1}, c: 010}\n": {diag.DefinitionUnsupportedValue, zero, false},
		"a: .inf\nb: &x 1\n":        {diag.DefinitionUnsupportedValue, inText, false},
		"a: &x .inf\n":              {diag.DefinitionUnsupportedValue, number, true},
		"a: 1e999\n":                {diag.DefinitionUnsupportedValue, inText, false},
		"a: &x 1e999\n":             {diag.DefinitionUnsupportedValue, number, true},
		"a: 1e-999\n":               {diag.DefinitionUnsupportedValue, inText, false},
		"a: &x 1e-999\n":            {diag.DefinitionUnsupportedValue, number, true},
		"a: 0." + strings.Repeat("1", 1000) + "\n":    {diag.DefinitionUnsupportedValue, inText, false},
		"a: &x 0." + strings.Repeat("1", 1000) + "\n": {diag.DefinitionUnsupportedValue, number, true},
		"a: 2026-12-25\n":                        {diag.DefinitionUnsupportedValue, "put it in quotes", false},
		"a: &x 2026-12-25\n":                     {diag.DefinitionUnsupportedValue, "a date is written as text, in quotes", true},
		"a: 2026-12-25T10:00:00." + long + "Z\n": {diag.DefinitionUnsupportedValue, "put it in quotes", false},
		"a: !!str x\nb: &x 1\n":                  {diag.DefinitionUnsupportedValue, tagRule, false},
		"a: &x !!str x\n":                        {diag.DefinitionUnsupportedValue, tagRule, true},
		"a: !!map {b: &x 1}\n":                   {diag.DefinitionUnsupportedValue, tagRule, true},
		"!!str a: 1\n":                           {diag.DefinitionUnsupportedValue, tagRule, false},
		"!!str a: &x 1\n":                        {diag.DefinitionUnsupportedValue, tagRule, true},
		"a: {!!str <<: {b: 1}}\n":                {diag.DefinitionUnsupportedValue, tagRule, true},
		"a: {!!str \"<<\": {b: 1}}\n":            {diag.DefinitionUnsupportedValue, tagRule, false},
		"a: {<<: !!map {b: 1}}\n":                {diag.DefinitionUnsupportedValue, tagRule, true},
		"80: a\n":                                {diag.DefinitionKeyNotString, `put it in quotes: "80"`, false},
		"80: a\nb: {<<: {}}\n":                   {diag.DefinitionKeyNotString, `put it in quotes: "80"`, false},
		"80: &x a\n":                             {diag.DefinitionKeyNotString, "a key is a string", true},
		"&x 80: a\n":                             {diag.DefinitionKeyNotString, "a key is a string", true},
		"80: a\n<<: {}\n":                        {diag.DefinitionKeyNotString, "a key is a string", true},
		"a: {<<: {80: a}}\n":                     {diag.DefinitionKeyNotString, "a key is a string", true},
		long + ": a\n":                           {diag.DefinitionKeyNotString, "put it in quotes", false},
		"80: a\n\"80\": b\n":                     {diag.DefinitionKeyNotString, "a key is a string, and in quotes this one would be in the map twice", false},
		"\"80\": b\n80: a\n":                     {diag.DefinitionKeyNotString, "a key is a string, and in quotes this one would be in the map twice", false},
		"? [a]\n: 1\n":                           {diag.DefinitionKeyNotString, "write a string as the key", false},
		"? [&x a]\n: 1\n":                        {diag.DefinitionKeyNotString, "a key is a string", true},
		"a: 1\na: 2\n":                           {diag.DefinitionDuplicateKey, removeOne, false},
		"a: 1\na: &x 2\n":                        {diag.DefinitionDuplicateKey, once, true},
		"a: &x 1\na: 2\n":                        {diag.DefinitionDuplicateKey, once, true},
		"a: 1\na: 2\n<<: {}\n":                   {diag.DefinitionDuplicateKey, once, true},
		"<<: {}\n<<: {}\n":                       {diag.DefinitionDuplicateKey, "a map has at most one key <<, and its value can be a list of maps", true},
		"a: &x [*x]\n":                           {diag.DefinitionAliasCycle, cyclic, true},
		"a: &x {<<: *x}\n":                       {diag.DefinitionAliasCycle, cyclic, true},
		"<<: text\n":                             {diag.DefinitionMergeInvalid, merging, true},
		"a: " + deep + "\nb: &x 1\n":             {diag.DefinitionTooDeep, fewerLevels, false},
		"a: &x " + deep + "\n":                   {diag.DefinitionTooDeep, levelsRule, true},
		"a: " + deeper + "\n":                    {diag.DefinitionTooDeep, fewerLevels, false},
		"b: &x 1\na: " + deeper + "\n":           {diag.DefinitionTooDeep, levelsRule, true},
		"a: *x\n":                                {diag.DefinitionSyntax, "an alias stands for a value earlier in the file that has & and the same name before it", true},
		"caravan: 16\n":                          {diag.DefinitionVersionNotString, `the version is a string, and the one this Caravan reads is "0.1"`, false},
		"?\n: a\n":                               {diag.DefinitionKeyNotString, "write a string as the key", false},
		"~: a\n":                                 {diag.DefinitionKeyNotString, `put it in quotes: "~"`, false},
		"?\n: &x a\n":                            {diag.DefinitionKeyNotString, "a key is a string", true},
		"caravan: &v 16\nport: *v\n":             {diag.DefinitionVersionNotString, `the version is a string, and the one this Caravan reads is "0.1"`, true},
		"caravan: \"0.2\"\n":                     {diag.DefinitionUnsupportedVersion, `the version it reads is "0.1"`, false},
		"caravan: &v \"0.2\"\nport: *v\n":        {diag.DefinitionUnsupportedVersion, `the version it reads is "0.1"`, true},
	} {
		_, found := Read("", []byte(text))
		shown := clip(text)
		if len(found) == 0 {
			t.Errorf("%q: no finding", shown)
			continue
		}
		hint := want.hint
		if want.rule {
			hint += "; " + display.EditReachesFurther
		}
		for _, d := range found {
			if d.Code == want.code.String() && d.Hint == hint {
				continue
			}
			if len(found) > 1 && d.Code != want.code.String() { // another fault of the same text
				continue
			}
			t.Errorf("%q: %s with the hint\n%s\nwant %s with\n%s", shown, d.Code, d.Hint, want.code, hint)
		}
	}
}
