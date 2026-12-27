package structure

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// form says in words what a pattern of the schema asks for.
type form struct {
	pattern *regexp.Regexp
	// name says that what the pattern describes is a name.
	name bool
	// what is what to write, as "a duration"; rule is the form as a sentence.
	what, rule string
	// example is a text of the form, and tip the hint where an example would not
	// help.
	example, tip string
	// repair mends the usual slips. Its result is a proposal, which the schema has
	// yet to accept.
	repair func(string) string
	// most is the highest number of characters, when the pattern sets one, and
	// anyLength is the pattern without that bound.
	most      int
	anyLength *regexp.Regexp
}

// The forms of the definition's schema, one for each of its patterns.
var forms = []form{
	{
		pattern: regexp.MustCompile(`^[a-z][a-z0-9_-]{0,62}$`), name: true,
		what: "a name", rule: `a name here is a lowercase letter, then lowercase letters, digits, "_" or "-"`,
		example: "web", repair: strings.ToLower,
		most: 63, anyLength: regexp.MustCompile(`^[a-z][a-z0-9_-]*$`),
	},
	{
		pattern: regexp.MustCompile(`^[A-Z][A-Za-z0-9]*$`), name: true,
		what: "a wagon's name", rule: `a wagon's name is a capital letter, then letters or digits`,
		example: "Billing", repair: capitalize,
	},
	{
		pattern: regexp.MustCompile(`^[A-Z_][A-Z0-9_]{0,127}$`), name: true,
		what: "a setting name", rule: `a setting name is a capital letter or "_", then capital letters, digits or "_"`,
		example: "DATABASE_URL", repair: func(s string) string { return strings.ReplaceAll(strings.ToUpper(s), "-", "_") },
		most: 128, anyLength: regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`),
	},
	{
		pattern: regexp.MustCompile(`^[a-z][a-z0-9_]*$`), name: true,
		what: "a detail's name", rule: `a detail's name is a lowercase letter, then lowercase letters, digits or "_"`,
		example: "url", repair: func(s string) string { return strings.ReplaceAll(strings.ToLower(s), "-", "_") },
	},
	{
		pattern: regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`), name: true,
		what: "a service name", rule: `a service name holds lowercase letters, digits and "-", and begins and ends with a letter or a digit`,
		example: "billing-api", repair: func(s string) string {
			return strings.Trim(strings.ReplaceAll(strings.ToLower(s), "_", "-"), "-")
		},
		most: 63, anyLength: regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`),
	},
	{
		pattern: regexp.MustCompile(`^([A-Za-z]|([^/\\A-Za-z]|[A-Za-z][^:\\])[^\\]*)$`),
		what:    "a path", rule: `a path is relative to the definition's directory and has "/" between its parts`,
		example: "services/api", tip: `write a path from the definition's directory, which is "."`, repair: func(s string) string { return strings.ReplaceAll(s, `\`, "/") },
	},
	{
		pattern: regexp.MustCompile("^[^\n\r]+$"),
		what:    "text", rule: "text here has at least one character and no line break",
		example: "16", tip: "write at least one character, on one line", repair: strings.TrimSpace,
	},
	{
		pattern: regexp.MustCompile(`^[a-z][a-z0-9+#-]*$`),
		what:    "a language", rule: "a language is one lowercase word",
		example: "python", repair: strings.ToLower,
	},
	{
		pattern: regexp.MustCompile(`^[1-9][0-9]*(s|m|h|d)$`),
		what:    "a duration", rule: "a duration is a whole number above 0 and one of the units s, m, h and d",
		example: "4d", repair: strings.ToLower,
	},
	{
		pattern: regexp.MustCompile(`^/`),
		what:    "a URL path", rule: `a URL path begins with "/"`,
		example: "/tick", repair: rooted,
	},
}

func capitalize(s string) string {
	_, n := utf8.DecodeRuneInString(s)
	return strings.ToUpper(s[:n]) + s[n:]
}

// onlyPath is a path whose first part cannot be the name of a host with a dot or
// a port.
var onlyPath = regexp.MustCompile(`^[A-Za-z0-9_~-]+(/[A-Za-z0-9._~%/-]*)?$`)

func rooted(s string) string {
	if !onlyPath.MatchString(s) {
		return s
	}
	return "/" + s
}

func formOf(pattern string) (form, bool) {
	for _, f := range forms {
		if f.pattern.String() == pattern {
			return f, true
		}
	}
	return form{}, false
}

// tooLong says whether length is all that is wrong with a text.
func (f form) tooLong(s string) bool {
	return f.anyLength != nil && f.anyLength.MatchString(s) && !f.pattern.MatchString(s)
}

// repaired returns s with the usual slips of its form mended, if that gives a
// text to propose. A text with "://" is an address, and what its author meant by
// it here is anyone's guess.
func (f form) repaired(s string) (string, bool) {
	if strings.Contains(strings.ReplaceAll(s, `\`, "/"), "://") {
		return "", false
	}
	r := f.repair(s)
	return r, r != "" && r != s
}

// advice says what to write, whatever stands there now.
func (f form) advice() string {
	if f.tip != "" {
		return f.tip
	}
	return fmt.Sprintf("write %s such as %s", f.what, quote(f.example))
}

func shorten(most int) string { return fmt.Sprintf("shorten it to %d characters or fewer", most) }

// unions says what a value of one of several forms may be, by the place of the
// choice in the schema.
var unions = map[string]string{
	"#/$defs/use/oneOf":                 `the name of a resource or a secret, or a map with the keys "resource" and "access"`,
	"#/$defs/trigger/oneOf":             `a map with one of the keys "cron", "http" and "queue"`,
	"#/$defs/compositionOverride/oneOf": `"oss-local" or "cloud-managed", or a map with the key "mode", "variant" or both`,
}

// named is a place whose last step is a name the author chose, or an item that
// has a word of its own.
type named struct {
	at string // as in special
	// text names the place. In it, {n} is token n of the pointer, from 0, and
	// {#n} is that token as an index, counted from 1.
	text string
	kind string // what the last step names
}

var namedPlaces = []named{
	{"/entries/*", `the entry {1}`, "an entry"},
	{"/resources/*", `the resource {1}`, "a resource"},
	{"/seams/*", `the wagon {1}`, "a wagon"},
	{"/secrets/*", `the secret {1}`, "a secret"},
	{"/targets/*", `the target {1}`, "a target"},
	{"/entries/*/triggers/*", `trigger {#3} of the entry {1}`, "a trigger"},
	{"/resources/*/settings/*", `the setting for {3} of the resource {1}`, "a detail"},
	{"/targets/*/composition/*", `the composition of the resource {3} on the target {1}`, "a resource"},
	{"/targets/*/entries/*", `the placement of the entry {3} on the target {1}`, "an entry"},
	{"/targets/*/seams/*", `the placement of the wagon {3} on the target {1}`, "a wagon"},
}

func namedAt(place []string) (named, bool) {
	for _, n := range namedPlaces {
		if matches(n.at, place) {
			return n, true
		}
	}
	return named{}, false
}

// subject names a place for the author, from the nearest thing with a name:
// "http.port" of trigger 1 of the entry "web".
func subject(root any, place []string) string {
	var keys []string
	for i := len(place); ; i-- {
		here := place[:i]
		whole := ""
		if n, ok := namedAt(here); ok {
			var pairs []string
			for j, token := range here {
				pairs = append(pairs, "{"+strconv.Itoa(j)+"}", quote(token), "{#"+strconv.Itoa(j)+"}", ordinal(token))
			}
			whole = strings.NewReplacer(pairs...).Replace(n.text)
		} else if i == 0 {
			if len(keys) == 0 {
				return "the definition"
			}
		} else if _, ok := valueAt(root, here[:i-1]).([]any); ok {
			whole = "item " + ordinal(here[i-1]) + " of " + subject(root, here[:i-1])
		} else {
			keys = append([]string{here[i-1]}, keys...)
			continue
		}
		if len(keys) == 0 {
			return whole
		}
		s := quote(strings.Join(keys, "."))
		if whole != "" {
			s += " of " + whole
		}
		return s
	}
}

func ordinal(index string) string {
	n, err := strconv.Atoi(index)
	if err != nil {
		return index
	}
	return strconv.Itoa(n + 1)
}

// longest is how many characters of a key or a value a message repeats.
const longest = 80

// clip shortens a text that is too long for a message.
func clip(s string) (string, bool) {
	n := 0
	for i := range s {
		if n == longest {
			return s[:i], true
		}
		n++
	}
	return s, false
}

// quote writes a text in quotes, as JSON and a double-quoted text of YAML both
// read it, and cuts a long one.
func quote(s string) string {
	s, cut := clip(s)
	s, _ = spell(s)
	if cut {
		return s + "..."
	}
	return s
}

// spell writes a text in quotes. What does not print is escaped, in the ways that
// JSON and YAML share. Those have none for a character above U+FFFF, since JSON
// writes it as two halves and YAML refuses them, or for bytes that are no text.
// Such a text gets an escape of Go, to be looked at only, and spell fails.
func spell(s string) (string, bool) {
	var b strings.Builder
	shared := true
	b.WriteByte('"')
	for i, r := range s {
		switch {
		case r == '"' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case strings.ContainsRune("\b\f\n\r\t", r):
			b.WriteString(strings.Trim(strconv.QuoteRune(r), "'"))
		case r == utf8.RuneError && !strings.HasPrefix(s[i:], string(utf8.RuneError)):
			shared = false
			fmt.Fprintf(&b, `\x%02x`, s[i])
		case strconv.IsPrint(r):
			b.WriteRune(r)
		case r > 0xFFFF:
			shared = false
			fmt.Fprintf(&b, `\U%08x`, r)
		default:
			fmt.Fprintf(&b, `\u%04x`, r)
		}
	}
	b.WriteByte('"')
	return b.String(), shared
}

// list writes texts in quotes, as "a", "b" or "c".
func list(items []string, conjunction string) string {
	quoted := make([]string, len(items))
	for i, s := range items {
		quoted[i] = quote(s)
	}
	return join(quoted, conjunction)
}

// join writes texts as a, b or c.
func join(items []string, conjunction string) string {
	if len(items) < 2 {
		return strings.Join(items, "")
	}
	last := len(items) - 1
	return strings.Join(items[:last], ", ") + " " + conjunction + " " + items[last]
}

// show writes a value as a message repeats it: a scalar as it is written, and a
// list or a map as the word.
func show(v any) string {
	switch v := v.(type) {
	case string:
		return quote(v)
	case []any:
		return "a list"
	case map[string]any:
		return "a map"
	}
	s, cut := clip(plain(v))
	if cut {
		s += "..."
	}
	return s
}

// plain writes a number or a truth value as in the file.
func plain(v any) string {
	if n, ok := v.(json.Number); ok {
		return n.String()
	}
	return text(v)
}

// showTyped is show with the type of a scalar, for where the type is what is
// wrong.
func showTyped(v any) string {
	switch v.(type) {
	case string:
		return "the text " + show(v)
	case bool, []any, map[string]any:
		return show(v)
	}
	return "the number " + show(v)
}
