package description_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/conformance/wire/description"
)

// bs is one backslash, for writing JSON escapes in test inputs.
const bs = `\`

func comments(t *testing.T) string {
	t.Helper()
	return string(mustRead(t, canonicalDir+"/accept/comments.interface.json"))
}

func TestReadWorkedDescription(t *testing.T) {
	d, err := description.Read([]byte(comments(t)))
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if d.Name != "Comments" || d.Version != (description.Version{Major: 1, Minor: 4}) || d.Identity() != "Comments@1.4.0" {
		t.Fatalf("name %q version %v identity %q", d.Name, d.Version, d.Identity())
	}
	if d.Digest != "sha256:55a4d3069cb7e06ce7ffed829d381e24424c040b3a1c80e86ba607c6b9385440" {
		t.Fatalf("digest %s", d.Digest)
	}
	var names []string
	for _, m := range d.Methods {
		names = append(names, m.Name)
	}
	if strings.Join(names, ",") != "delete_comment,get_thread,post_comment" {
		t.Fatalf("methods %v", names)
	}
	del, _ := d.Method("delete_comment")
	if del.Result != nil || len(del.Errors) != 1 || del.Errors[0] != "NotFound" {
		t.Fatalf("delete_comment %+v", del)
	}
	get, _ := d.Method("get_thread")
	if get.Params[0].Name != "id" || get.Params[0].Optional() || get.Params[1].Name != "depth" ||
		string(get.Params[1].Default) != "3" || get.Params[1].Schema.Kind != description.Integer {
		t.Fatalf("get_thread params %+v", get.Params)
	}
	if r := get.Result; r == nil || r.Kind != description.Ref || r.Ref != "Comment" || !r.Nullable {
		t.Fatalf("get_thread result %+v", r)
	}
	post, _ := d.Method("post_comment")
	if p := post.Params[1]; p.Name != "parent_id" || p.Optional() || !p.Schema.Nullable || p.Schema.Kind != description.String {
		t.Fatalf("post_comment parent_id %+v", p)
	}
	if p := post.Params[2]; string(p.Default) != `"visible"` || p.Schema.Ref != "Status" {
		t.Fatalf("post_comment status %+v", p)
	}
	c, ok := d.Type("Comment")
	if !ok || c.Kind != description.Struct || len(c.Fields) != 6 {
		t.Fatalf("Comment %+v", c)
	}
	for _, f := range c.Fields {
		switch f.Name {
		case "edited_by":
			if f.Required || !f.Type.Nullable {
				t.Fatalf("edited_by %+v", f)
			}
		case "replies":
			if !f.Required || f.Type.Kind != description.List || f.Type.Elem.Ref != "Comment" {
				t.Fatalf("replies %+v", f)
			}
		}
	}
	s, _ := d.Type("Status")
	if s.Kind != description.Enum || strings.Join(s.Values, ",") != "hidden,visible" {
		t.Fatalf("Status %+v", s)
	}
	nf, _ := d.Error("NotFound")
	rl, _ := d.Error("RateLimited")
	if nf.Details != nil || rl.Details == nil || rl.Details.Ref != "RetryAfter" {
		t.Fatalf("errors %+v %+v", nf, rl)
	}
}

// TestByteFormRules covers byte-form departures the shared vectors do not:
// each mutation of the worked description is refused with its rule,
// position and expected text, and formats back to the worked description.
func TestByteFormRules(t *testing.T) {
	base := comments(t)
	cases := []struct {
		name, old, new string
		rule           string
		line, col      int
		expected       string
	}{
		{"no space after colon", `"format": "build`, `"format":"build`, "layout", 71, 12, ` "build.caravanserai.interface"`},
		{"two spaces after colon", `"format": "build`, `"format":  "build`, "layout", 71, 13, `"build.caravanserai.interface"`},
		{"space before colon", `"format": "build`, `"format" : "build`, "layout", 71, 11, `:`},
		{"trailing space", "\"name\": \"Comments\",\n", "\"name\": \"Comments\", \n", "layout", 150, 22, "\n  \"schemaVersion\""},
		{"space before comma", `"name": "Comments",`, `"name": "Comments" ,`, "layout", 150, 21, ","},
		{"two members on one line", "\"name\": \"Comments\",\n  \"schemaVersion\"", "\"name\": \"Comments\", \"schemaVersion\"", "layout", 150, 22, "\n  \"schemaVersion\""},
		{"blank line", "\"name\": \"Comments\",\n", "\"name\": \"Comments\",\n\n", "layout", 151, 1, "  \"schemaVersion\""},
		{"lone CR", "\"name\": \"Comments\",\n", "\"name\": \"Comments\",\r", "line-ending", 150, 22, "\n"},
		{"indent one short", "\n    \"Comment\": {", "\n   \"Comment\": {", "indentation", 3, 1, "    "},
		{"empty list split", "\"wait_ms\"\n", "\"wait_ms\" \n", "layout", 51, 18, "\n      ]"},
		{"needless hex escape", `"Comments",`, `"Comm` + bs + `u0065nts",`, "string-escape", 150, 11, `"Comments"`},
		{"escaped solidus", `"#/$defs/Status"`, `"#\/$defs/Status"`, "string-escape", 31, 19, `"#/$defs/Status"`},
		{"escaped key", `"wait_ms": {`, `"wait` + bs + `u005fms": {`, "string-escape", 46, 9, `"wait_ms"`},
		{"number with plus exponent", `"default": 3,`, `"default": 3e0,`, "number-spelling", 97, 22, "3"},
		{"keys swapped", "\"name\": \"Comments\",\n  \"schemaVersion\": \"0.1.0\",", "\"schemaVersion\": \"0.1.0\",\n  \"name\": \"Comments\",", "key-order", 150, 3, `"name"`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if !strings.Contains(base, c.old) {
				t.Fatalf("the worked description does not contain %q", c.old)
			}
			mutated := strings.Replace(base, c.old, c.new, 1)
			_, err := description.Read([]byte(mutated))
			if err == nil {
				t.Fatalf("Read accepted the mutation")
			}
			d := diagOf(t, err)
			if d.Rule != c.rule || d.Line != c.line || d.Column != c.col || d.Expected != c.expected {
				t.Fatalf("got %s %d:%d %q; want %s %d:%d %q", d.Rule, d.Line, d.Column, d.Expected, c.rule, c.line, c.col, c.expected)
			}
			out, err := description.Format([]byte(mutated))
			if err != nil || string(out) != base {
				t.Fatalf("Format did not restore the worked description (err %v)", err)
			}
		})
	}
}

// TestLeadingWhitespace: anything before the top-level value is the first
// departure, layout at 1:1 expecting "{", even when a later fault exists;
// the formatter removes it.
func TestLeadingWhitespace(t *testing.T) {
	base := comments(t)
	later := strings.Replace(base, `"format": "build`, `"format":"build`, 1)
	for name, in := range map[string]string{
		"blank line":              "\n" + base,
		"blank line, later fault": "\n" + later,
		"spaces":                  "  " + base,
		"CR LF":                   "\r\n" + base,
	} {
		_, err := description.Read([]byte(in))
		if err == nil {
			t.Fatalf("%s: accepted", name)
		}
		d := diagOf(t, err)
		if d.Rule != "layout" || d.Line != 1 || d.Column != 1 || d.Expected != "{" {
			t.Errorf("%s: got %s %d:%d %q, want layout 1:1 \"{\"", name, d.Rule, d.Line, d.Column, d.Expected)
		}
		if out, err := description.Format([]byte(in)); err != nil || string(out) != base {
			t.Errorf("%s: Format did not restore the worked description (err %v)", name, err)
		}
	}
}

// TestUppercaseHexEscape: a control character with no short escape is
// written \u00 and two lowercase hexadecimal digits.
func TestUppercaseHexEscape(t *testing.T) {
	base := string(mustRead(t, canonicalDir+"/accept/escape-control.interface.json"))
	short := `"a` + bs + `nb"`
	if !strings.Contains(base, short) {
		t.Fatalf("escape-control.interface.json no longer holds %s", short)
	}
	upper := strings.Replace(base, short, `"a`+bs+`u001Fb"`, 1)
	lower := strings.Replace(base, short, `"a`+bs+`u001fb"`, 1)
	if _, err := description.Read([]byte(lower)); err != nil {
		t.Fatalf("lowercase escape refused: %v", err)
	}
	_, err := description.Read([]byte(upper))
	if d := diagOf(t, err); d.Rule != "string-escape" || d.Expected != `"a`+bs+`u001fb"` {
		t.Fatalf("uppercase escape: %v", err)
	}
	if out, err := description.Format([]byte(upper)); err != nil || string(out) != lower {
		t.Fatalf("Format: %v", err)
	}
}

// TestFormatManyFaults formats a file with every byte-form fault at once.
func TestFormatManyFaults(t *testing.T) {
	base := comments(t)
	edits := [][2]string{
		{"\"hidden\",\n        \"visible\"", "\"visible\",\n        \"hidden\""},
		{"\"string\",\n            \"null\"", "\"null\", \"string\""},
		{`"Comments"`, `"Co` + bs + `u006dments"`},
		{`"default": 3`, `"default": 3.000`},
		{`"name": "get_thread",`, `"errors": [], "name": "get_thread",`},
		{`"name": "delete_comment",`, `"name": "delete_comment", "result": {"type": "null"},`},
	}
	m := base
	for _, e := range edits {
		if !strings.Contains(m, e[0]) {
			t.Fatalf("no %q", e[0])
		}
		m = strings.Replace(m, e[0], e[1], 1)
	}
	m = strings.ReplaceAll(m, "\n", "\r\n")
	m = strings.ReplaceAll(m, "  ", "\t")
	m = "\xef\xbb\xbf" + m + "\n\n"
	out, err := description.Format([]byte(m))
	if err != nil {
		t.Fatalf("Format: %v", err)
	}
	if string(out) != base {
		t.Fatalf("Format output differs from the worked description:\n%s", out)
	}
}

// TestFormatRefuses: a file wrong in structure or meaning is refused, not
// rewritten, with the position in the file as given.
func TestFormatRefuses(t *testing.T) {
	base := comments(t)
	cases := map[string]struct {
		mutated string
		rule    string
	}{
		"duplicate key":   {strings.Replace(base, `"name": "Comments",`, `"name": "Comments", "name": "Comments",`, 1), "duplicate-key"},
		"unknown member":  {strings.Replace(base, `"name": "Comments",`, `"name": "Comments", "title": "x",`, 1), "unknown-member"},
		"dangling":        {strings.Replace(base, `"$ref": "#/$defs/RetryAfter"`, `"$ref": "#/$defs/Retry"`, 1), "unused-type"},
		"not json":        {strings.TrimSuffix(base, "}\n"), "json-syntax"},
		"invalid utf-8":   {strings.Replace(base, "Comments", "Comm\xffents", 1), "utf8"},
		"version grammar": {strings.Replace(base, `"1.4.0"`, `"1.4"`, 1), "version-grammar"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := description.Format([]byte(c.mutated))
			if err == nil {
				t.Fatalf("Format rewrote the file")
			}
			if d := diagOf(t, err); d.Rule != c.rule {
				t.Fatalf("rule %s, want %s (%v)", d.Rule, c.rule, err)
			}
		})
	}
}

// TestNumberSpelling checks the ECMAScript Number-to-String spelling through
// a number default.
func TestNumberSpelling(t *testing.T) {
	base := string(mustRead(t, canonicalDir+"/accept/number-1.interface.json"))
	cases := map[string]string{
		"1": "1", "-1": "-1", "0": "0", "-0": "0", "0.0": "0", "1.5": "1.5", "100": "100",
		"1e2": "100", "123456789012345680000": "123456789012345680000", "1e21": "1e+21",
		"1.5e21": "1.5e+21", "0.000001": "0.000001", "1e-7": "1e-7", "1.25e-7": "1.25e-7",
		"0.1": "0.1", "0.30000000000000004": "0.30000000000000004", "5e-324": "5e-324",
		"1.7976931348623157e308": "1.7976931348623157e+308", "9007199254740993": "9007199254740992",
		"-123.456": "-123.456", "1E3": "1000", "4.35": "4.35", "1e-6": "0.000001",
	}
	for in, want := range cases {
		mutated := strings.Replace(base, `"default": 1,`, `"default": `+in+`,`, 1)
		out, err := description.Format([]byte(mutated))
		if err != nil {
			t.Errorf("%s: %v", in, err)
			continue
		}
		if !bytes.Contains(out, []byte(`"default": `+want+",\n")) {
			t.Errorf("%s spelled %s", in, out)
		}
		_, err = description.Read([]byte(mutated))
		if (in == want) != (err == nil) {
			t.Errorf("%s: Read error %v", in, err)
		}
	}
	over := strings.Replace(base, `"default": 1,`, `"default": 1e400,`, 1)
	if _, err := description.Read([]byte(over)); err == nil || diagOf(t, err).Rule != "json-syntax" {
		t.Errorf("1e400: %v, want json-syntax", err)
	}
}

// TestStructureRules covers structure faults whose rule is easy to confuse
// with a neighbor's: each mutation gives the minimal description a method
// result, and is refused with its rule at the first byte of the offending
// value.
func TestStructureRules(t *testing.T) {
	base := string(mustRead(t, canonicalDir+"/accept/minimal.interface.json"))
	const params = `"params": []`
	if !strings.Contains(base, params) {
		t.Fatalf("the minimal description does not contain %q", params)
	}
	cases := []struct {
		name, result string
		rule         string
		line, col    int
	}{
		// "$ref" is recognized by its key, so a number there is a value of
		// the wrong JSON type, not a malformed type.
		{"reference not a string", "{\n        \"$ref\": 5\n      }", description.RuleMemberType, 8, 17},
		// A map's "additionalProperties" is a type; true is not one, and it
		// does not make the map a struct.
		{"map of true", "{\n        \"additionalProperties\": true,\n        \"type\": \"object\"\n      }", description.RuleTypeShape, 8, 33},
		// "properties" still marks a struct written in place, whatever
		// "additionalProperties" holds.
		{"struct in place, additionalProperties true", "{\n        \"additionalProperties\": true,\n        \"properties\": {},\n        \"type\": \"object\"\n      }", description.RuleInlineNamed, 7, 17},
		{"struct in place, additionalProperties false", "{\n        \"additionalProperties\": false,\n        \"properties\": {},\n        \"type\": \"object\"\n      }", description.RuleInlineNamed, 7, 17},
		// Only a struct says "additionalProperties": false, so that marker is
		// enough even when "type" is absent or is not "object".
		{"closed marker, no type", "{\n        \"additionalProperties\": false\n      }", description.RuleInlineNamed, 7, 17},
		{"closed marker, type string", "{\n        \"additionalProperties\": false,\n        \"type\": \"string\"\n      }", description.RuleInlineNamed, 7, 17},
		{"closed marker, type nullable object", "{\n        \"additionalProperties\": false,\n        \"type\": [\n          \"object\",\n          \"null\"\n        ]\n      }", description.RuleInlineNamed, 7, 17},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			mutated := strings.Replace(base, params, "\"params\": [],\n      \"result\": "+c.result, 1)
			_, err := description.Read([]byte(mutated))
			if err == nil {
				t.Fatalf("Read accepted the mutation")
			}
			d := diagOf(t, err)
			if d.Rule != c.rule || d.Line != c.line || d.Column != c.col {
				t.Fatalf("got %s %d:%d; want %s %d:%d (%v)", d.Rule, d.Line, d.Column, c.rule, c.line, c.col, err)
			}
		})
	}
}

// TestEnumValuesNotAList: an enum's "enum" member is always a list, so a
// string there is a value of the wrong JSON type, as "properties" that is
// not an object is for a struct.
func TestEnumValuesNotAList(t *testing.T) {
	base := string(mustRead(t, canonicalDir+"/accept/minimal.interface.json"))
	const top = "{\n  \"format\""
	if !strings.HasPrefix(base, top) {
		t.Fatalf("the minimal description does not start with %q", top)
	}
	defs := "{\n  \"$defs\": {\n    \"Genre\": {\n      \"enum\": \"fiction\",\n      \"type\": \"string\"\n    }\n  },\n  \"format\""
	_, err := description.Read([]byte(strings.Replace(base, top, defs, 1)))
	if err == nil {
		t.Fatalf("Read accepted the mutation")
	}
	if d := diagOf(t, err); d.Rule != description.RuleMemberType || d.Line != 4 || d.Column != 15 {
		t.Fatalf("got %s %d:%d; want %s 4:15 (%v)", d.Rule, d.Line, d.Column, description.RuleMemberType, err)
	}
}

// TestNamedTypeIdentified: a "$defs" entry that identifies neither a struct
// nor an enum is named-type-shape; once it identifies one, an absent member
// is missing-member. Each mutation gives the minimal description one entry,
// and the fault is reported at the entry's opening brace.
func TestNamedTypeIdentified(t *testing.T) {
	base := string(mustRead(t, canonicalDir+"/accept/minimal.interface.json"))
	const top = "{\n  \"format\""
	if !strings.HasPrefix(base, top) {
		t.Fatalf("the minimal description does not start with %q", top)
	}
	cases := []struct {
		name, entry, rule string
	}{
		{"empty object", "{}", description.RuleNamedTypeShape},
		{"reference only", "{\n      \"$ref\": \"#/$defs/Genre\"\n    }", description.RuleNamedTypeShape},
		{"reference that is not a string", "{\n      \"$ref\": 5\n    }", description.RuleNamedTypeShape},
		{"enum missing its values", "{\n      \"type\": \"string\"\n    }", description.RuleMissingMember},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			defs := "{\n  \"$defs\": {\n    \"Genre\": " + c.entry + "\n  },\n  \"format\""
			_, err := description.Read([]byte(strings.Replace(base, top, defs, 1)))
			if err == nil {
				t.Fatalf("Read accepted the mutation")
			}
			if d := diagOf(t, err); d.Rule != c.rule || d.Line != 3 || d.Column != 14 {
				t.Fatalf("got %s %d:%d; want %s 3:14 (%v)", d.Rule, d.Line, d.Column, c.rule, err)
			}
		})
	}
}
