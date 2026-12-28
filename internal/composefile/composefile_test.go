package composefile

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"log/slog"
	"maps"
	"math"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/load"
)

func mustRead(t *testing.T, text string) *File {
	t.Helper()
	f, found, _ := Read("", []byte(text))
	if f == nil {
		t.Fatalf("%.200q is refused: %v", text, found)
	}
	return f
}

// TestEntryTexts: the text and the parts of a placeholder are kept as written, which the
// goldens do not show.
func TestEntryTexts(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		item, name, text   string
		form               Form
		operator           Operator
		variable, argument string
	}{
		{"PORT=8080", "PORT", "8080", Literal, "", "", ""},
		{"PORT=${PORT}", "PORT", "${PORT}", Placeholder, Braced, "PORT", ""},
		{"PORT=$PORT", "PORT", "$PORT", Placeholder, Unbraced, "PORT", ""},
		{"PORT", "PORT", "", Bare, "", "", ""},
		{"A=${N:-x=y}", "A", "${N:-x=y}", Placeholder, DefaultIfEmpty, "N", "x=y"},
		{"A=${N-:x}", "A", "${N-:x}", Placeholder, DefaultIfUnset, "N", ":x"},
		{"A=${N:?x}", "A", "${N:?x}", Placeholder, RequiredNotEmpty, "N", "x"},
		{"A=${N?x}", "A", "${N?x}", Placeholder, RequiredSet, "N", "x"},
		{"A=${N:+x}", "A", "${N:+x}", Placeholder, AlternativeFilled, "N", "x"},
		{"A=${N+x}", "A", "${N+x}", Placeholder, AlternativeSet, "N", "x"},
		{"A=${N:-}", "A", "${N:-}", Placeholder, DefaultIfEmpty, "N", ""},
		{"A=$N-x", "A", "$N-x", Mixed, "", "", ""},
		{"A=${N:-${M}}", "A", "${N:-${M}}", Mixed, "", "", ""},
		{"A=$$N", "A", "$$N", Mixed, "", "", ""},
		{"A=${N", "A", "${N", Mixed, "", "", ""},
		{"A=${1N}", "A", "${1N}", Mixed, "", "", ""},
		{"${N}=x", "", "${N}=x", Mixed, "", "", ""},
		{"${N:-A=x}", "", "${N:-A=x}", Mixed, "", "", ""},
	} {
		f := mustRead(t, "services: { api: { environment: ['"+tc.item+"'] } }")
		api, _ := f.Service("api")
		e := api.Environment()[0]
		if e.Name != tc.name || e.Text.Reveal() != tc.text || e.Form != tc.form || e.Operator != tc.operator ||
			e.Variable.Reveal() != tc.variable || e.Argument.Reveal() != tc.argument {
			t.Errorf("%s: %q %q %s %s %q %q", tc.item, e.Name, e.Text.Reveal(), e.Form, e.Operator, e.Variable.Reveal(), e.Argument.Reveal())
		}
	}
	// The kind of a text without quotes, and the text beside it.
	for text, kind := range map[string]Kind{
		"0x1F": KindInteger, "010": KindInteger, "True": KindBool, "2001-01-01": KindDate, "1.50": KindFloat, "yes": KindText,
		"!override 0x1F": KindText, "!override yes": KindText,
	} {
		api, _ := mustRead(t, "services: { api: { environment: { A: "+text+" } } }").Service("api")
		e := api.Environment()[0]
		if e.Kind != kind || e.Text.Reveal() != strings.TrimPrefix(text, "!override ") {
			t.Errorf("%s: %s %q", text, e.Kind, e.Text.Reveal())
		}
	}
}

// printed is every way a value is commonly turned into text.
func printed(v any) string {
	var b strings.Builder
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%d"} {
		fmt.Fprintf(&b, verb+"\n", v)
	}
	written, _ := json.Marshal(v)
	b.Write(written)
	slog.New(slog.NewTextHandler(&b, nil)).Info("x", "v", v)
	slog.New(slog.NewJSONHandler(&b, nil)).Info("x", "v", v)
	return b.String()
}

func TestTextIsHidden(t *testing.T) {
	t.Parallel()
	const secret = "MARKERTEXT"
	hex := fmt.Sprintf("%x", secret)
	api, _ := mustRead(t, "services: { api: { environment: { A: '${"+secret+":-"+secret+"}', B: "+secret+" } } }").Service("api")
	entries := api.Environment()
	if entries[1].Text.Reveal() != secret || entries[0].Variable.Reveal() != secret {
		t.Fatal("the text is not kept")
	}
	inside := struct{ entry Entry }{entries[0]} // where fmt cannot call a method
	for i, v := range []any{entries[1].Text, &entries[1].Text, entries, entries[0], &entries[0], api, *api.s, inside, fmt.Errorf("%w: %v", os.ErrInvalid, entries[1].Text)} {
		if got := printed(v); strings.Contains(got, secret) || strings.Contains(got, hex) {
			t.Errorf("value %d shows the text: %s", i, got)
		}
	}
	// The control: the same check finds a text of an ordinary type.
	if !strings.Contains(printed(struct{ text string }{secret}), secret) {
		t.Error("the check finds nothing")
	}
}

const marker = "MARKERTEXT"

// markerTexts puts the marker into each place a value can stand. Some are read and some
// refused, as stated.
var markerTexts = []struct {
	name, text string
	refused    bool
}{
	{"an entry's value", "services: { api: { environment: { A: MARKERTEXT } } }", false},
	{"an entry's value in a list", "services: { api: { environment: [A=MARKERTEXT] } }", false},
	{"an entry's variable", "services: { api: { environment: { A: '${MARKERTEXT}' } } }", false},
	{"an entry's default", "services: { api: { environment: { A: '${N:-MARKERTEXT}' } } }", false},
	{"an entry's name with a variable", "services: { api: { environment: ['${N}=MARKERTEXT'] } }", false},
	{"an entry that is a list", "services: { api: { environment: { A: [MARKERTEXT] } } }", true},
	{"an entry that is a map", "services: { api: { environment: { MARKERTEXT: { MARKERTEXT: MARKERTEXT } } } }", true},
	{"an item without a name", "services: { api: { environment: ['=MARKERTEXT'] } }", true},
	{"an item that is a map", "services: { api: { environment: [MARKERTEXT: MARKERTEXT] } }", true},
	{"an environment that is a text", "services: { api: { environment: MARKERTEXT } }", true},
	{"a repeated key of an environment", "services: { api: { environment: { MARKERTEXT: a, MARKERTEXT: b } } }", true},
	{"a key of an environment with a tag", "services: { api: { environment: { !!str MARKERTEXT: a } } }", true},
	{"a key of an environment that is a list", "services: { api: { environment: { [MARKERTEXT]: a } } }", true},
	{"a tag", "services: { api: { environment: { A: !MARKERTEXT b } } }", true},
	{"a tag on a list", "services: { api: { ports: !MARKERTEXT [80] } }", true},
	{"a tag inside a part with !override", "services: { api: { environment: !override { A: !MARKERTEXT b } } }", true},
	{"a key with a tag inside a part with !override", "services: { api: !override { MARKERTEXT: !reset b } }", true},
	{"an argument's value", "services: { api: { build: { args: { A: MARKERTEXT } } } }", false},
	{"a repeated argument", "services: { api: { build: { args: { MARKERTEXT: a, MARKERTEXT: b } } } }", true},
	{"an argument that is a map", "services: { api: { build: { args: [{ MARKERTEXT: a }] } } }", true},
	{"an argument without a name", "services: { api: { build: { args: ['=MARKERTEXT'] } } }", true},
	{"an unknown alias", "services: { api: { environment: { A: *MARKERTEXT } } }", true},
	{"an alias inside its value", "services: { api: { environment: &MARKERTEXT { <<: *MARKERTEXT } } }", true},
	{"an alias of a service inside it", "services: &MARKERTEXT { api: *MARKERTEXT }", true},
	{"an anchored value as a service", "x: &a MARKERTEXT\nservices: { *a : { ports: [0] } }", true},
	{"a service's name used as a value", "services: { &a MARKERTEXT: { ports: [0], environment: { A: *a } } }", true},
	{"a merge of a text", "services: { api: { environment: { <<: MARKERTEXT } } }", true},
	{"a merge with a tag", "services: { api: { environment: { <<: !MARKERTEXT { a: b } } } }", true},
	{"a repeated key of the root", "MARKERTEXT: a\nMARKERTEXT: b\n", true},
	{"a repeated key of a service", "services: { api: { MARKERTEXT: a, MARKERTEXT: b } }", true},
	{"a repeated service", "services: { MARKERTEXT: {}, MARKERTEXT: {} }", true},
	{"the root", "MARKERTEXT", true},
	{"the root as a list", "[MARKERTEXT]", true},
	{"the root with a tag", "!MARKERTEXT { services: {} }", true},
	{"a service", "services: { api: MARKERTEXT }", true},
	{"the services", "services: MARKERTEXT", true},
	{"a port", "services: { api: { ports: [MARKERTEXT] } }", true},
	{"a target", "services: { api: { ports: [{ target: MARKERTEXT }] } }", true},
	{"a protocol", "services: { api: { ports: [{ target: 80, protocol: MARKERTEXT }] } }", true},
	{"what stands before a port", "services: { api: { ports: ['MARKERTEXT:80'] } }", true},
	{"a key of a merge used as a service", "x: &x { MARKERTEXT: 5 }\nservices: { <<: *x }", true},
	{"a key inside an anchor used as a service", "x: &x { MARKERTEXT: 5 }\nservices: *x", true},
	{"an exposed port", "services: { api: { expose: [MARKERTEXT] } }", true},
	{"replicas", "services: { api: { deploy: { replicas: MARKERTEXT } } }", true},
	{"a scale", "services: { api: { scale: MARKERTEXT } }", true},
	{"a mode", "services: { api: { deploy: { mode: [MARKERTEXT] } } }", true},
	{"an image", "services: { api: { image: [MARKERTEXT] } }", true},
	{"a build", "services: { api: { build: [MARKERTEXT] } }", true},
	{"a build's context", "services: { api: { build: { context: [MARKERTEXT] } } }", true},
	{"an additional context", "services: { api: { build: { additional_contexts: [MARKERTEXT] } } }", true},
	{"an environment file", "services: { api: { env_file: { path: MARKERTEXT } } }", true},
	{"whether a file is required", "services: { api: { env_file: [{ path: a, required: MARKERTEXT }] } }", true},
	{"a second document", "services: {}\n---\nMARKERTEXT: a\n", true},
	{"a text with no end", "services: { api: { environment: { A: \"MARKERTEXT } } }", true},
	{"a wrong escape", `services: { api: { environment: { A: "MARKERTEXT\q" } } }`, true},
	{"a directive", "%YAML MARKERTEXT\n---\nservices: {}\n", true},
	{"text after an object", `{"services": {}} MARKERTEXT`, true},
}

// shown is all that a caller, a user or a log can see of the findings.
func shown(found diag.Diagnostics) string { return printed(found) + printed([]diag.Diagnostic(found)) }

// TestMarker is not parallel: it looks at what goes to the logs.
func TestMarker(t *testing.T) {
	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)
	for _, tc := range markerTexts {
		if !strings.Contains(tc.text, marker) {
			t.Fatalf("%s: no marker", tc.name)
		}
		file, found, _ := Read("compose.yaml", []byte(tc.text))
		if (file == nil) != tc.refused || (len(found) > 0) != tc.refused {
			t.Errorf("%s: read %t, findings %v", tc.name, file != nil, found)
		}
		if strings.Contains(shown(found), marker) {
			t.Errorf("%s is shown: %v", tc.name, found)
		}
		if file != nil && strings.Contains(printed(file)+printed(file.Services()), marker) {
			t.Errorf("%s is shown by the file", tc.name)
		}
	}
	// A failure of the code itself, and one of the YAML library as the layer below gives
	// it. What was raised holds the marker.
	defer func(before func([]byte, load.WrittenTag) (*load.Written, load.WrittenPart, bool)) {
		readWritten = before
	}(readWritten)
	readWritten = func(data []byte, _ load.WrittenTag) (*load.Written, load.WrittenPart, bool) {
		panic("failed at " + string(data))
	}
	file, found, _ := Read("compose.yaml", []byte(marker))
	if file != nil || len(found) != 1 || found[0].Code != "compose.syntax" || found[0].Message != words[failed].message || found[0].File != "compose.yaml" {
		t.Errorf("a failure: %v", found)
	}
	if strings.Contains(shown(found), marker) {
		t.Errorf("a failure shows the text: %v", found)
	}
	if strings.Contains(logged.String(), marker) {
		t.Errorf("a log shows the text: %s", &logged)
	}
	// The control: a finding that repeats the text is noticed.
	if !strings.Contains(shown(diag.Diagnostics{{Pointer: "/" + marker}}), marker) {
		t.Error("the check finds nothing")
	}
}

// TestWords: every problem has its words, and every fault of the layer below a problem.
func TestWords(t *testing.T) {
	t.Parallel()
	for p := badYAML; p <= noPath; p++ {
		if words[p].message == "" || words[p].hint == "" {
			t.Errorf("problem %d has no words", p)
		}
	}
	for k := load.FaultText; k <= load.FaultLibraryFailure; k++ {
		if _, ok := faults[k]; !ok {
			t.Errorf("fault %d has no problem", k)
		}
	}
}

func TestPorts(t *testing.T) {
	t.Parallel()
	api, _ := mustRead(t, `services: { api: { ports: ["${PORT:-8080}:80", "[::1]:6001:6001", "3000-3005"] } }`).Service("api")
	for port, want := range map[int]bool{80: true, 6001: true, 3000: true, 3003: true, 3005: true, 8080: false, 2999: false, 3006: false, 1: false, 0: false} {
		if api.Shows(port) != want {
			t.Errorf("port %d: %t", port, !want)
		}
	}
	for text, want := range map[string]struct {
		port   int
		one    bool
		reason Reason
	}{
		"{}":                                 {0, false, ReasonNone},
		"{ ports: ['80:80'] }":               {80, true, ReasonNone},
		"{ ports: ['80:80'], expose: [80] }": {80, true, ReasonNone},
		"{ ports: ['80:80'], expose: [81] }": {0, false, ReasonNone},
		"{ ports: ['80-81'] }":               {0, false, ReasonNone},
		"{ ports: ['80:80', '$P'] }":         {80, true, ReasonVariable},
		"{ extends: base, expose: [80] }":    {80, true, ReasonExtends},
	} {
		s, _ := mustRead(t, "services: { api: "+text+" }").Service("api")
		port, one := s.OnlyPort()
		reason, at, open := s.PortsOpen()
		if port != want.port || one != want.one || reason != want.reason || open != (reason != ReasonNone) || open != (at != Place{}) {
			t.Errorf("%s: %d %t %d %t", text, port, one, reason, open)
		}
	}
}

// TestAbsent: what is not there has zero answers and no failure.
func TestAbsent(t *testing.T) {
	t.Parallel()
	f := mustRead(t, "services: { api: { healthcheck: {} } }")
	s, ok := f.Service("web")
	if ok || s.Name() != "" || s.Ports() != nil || s.Keys() != nil || s.Environment() != nil {
		t.Error("a service that is not there")
	}
	api, ok := f.Service("api")
	if _, has := api.Key("healthcheck"); !ok || !has {
		t.Error("a key that is not kept does not show")
	}
	if _, has := api.Key("image"); has {
		t.Error("a key that is absent shows")
	}
	if _, has := f.Include(); has {
		t.Error("there is no include")
	}
}

// TestUnchanged: nothing a caller does with an answer reaches the file, and neither does
// a later change of the bytes.
func TestUnchanged(t *testing.T) {
	t.Parallel()
	data := fixtures(t)["build"]
	data = append(slices.Clone(data), "  more: { ports: [80], environment: [A=b], env_file: [a] }\n"...)
	f, found, _ := Read("", data)
	if f == nil {
		t.Fatal(found)
	}
	before := render(f, nil)
	clear(data)
	for _, s := range f.Services() {
		b := s.Build()
		clear(b.AdditionalContexts)
		clear(b.Args)
		clear(s.Keys())
		clear(s.Ports())
		clear(s.Environment())
		clear(s.EnvFiles())
	}
	clear(f.Names())
	clear(f.Services())
	if after := render(f, nil); after != before {
		t.Errorf("the file changed:\n%s", after)
	}
}

func TestLimits(t *testing.T) {
	t.Parallel()
	// Each use of the alias brings one member of the services and 100 of a service.
	used := func(times int) string {
		var b strings.Builder
		b.WriteString("x: &x\n")
		for i := range 100 {
			fmt.Fprintf(&b, "  k%d: 1\n", i)
		}
		b.WriteString("services:\n")
		for i := range times {
			fmt.Fprintf(&b, "  s%d: *x\n", i)
		}
		return b.String()
	}
	// 100 merges of a map of 98 members are 100 * 99 steps.
	merged := func(times int) string {
		var b strings.Builder
		b.WriteString("x: &x {")
		for i := range 98 {
			fmt.Fprintf(&b, "k%d: 1, ", i)
		}
		b.WriteString("}\nservices: { api: { <<: [" + strings.Repeat("*x, ", times) + "] } }")
		return b.String()
	}
	comment := func(size int) string {
		const text = "services: {}\n#"
		return text + strings.Repeat("a", size-len(text))
	}
	chain := func(depth int) string {
		return "x: " + strings.Repeat("[", depth) + strings.Repeat("]", depth) + "\nservices: {}"
	}
	for _, tc := range []struct {
		name, text string
		refused    bool
	}{
		{"4 MiB", comment(4 << 20), false},
		{"4 MiB and a byte", comment(4<<20 + 1), true},
		{"values below the limit", used(989), false},
		{"values past the limit", used(991), true},
		{"steps below the limit", merged(1010), false},
		{"steps past the limit", merged(1011), true},
		{"levels in what is not looked at", chain(1000), false},
	} {
		file, found, stopped := Read("", []byte(tc.text))
		if !tc.refused {
			if file == nil {
				t.Errorf("%s: %v", tc.name, found)
			}
			continue
		}
		if file != nil || stopped || len(found) != 1 || found[0].Message != words[tooLarge].message {
			t.Errorf("%s: %v", tc.name, found)
		}
	}
	for _, n := range []int{99, 100, 101, 5000} {
		_, found, stopped := Read("", []byte("services: { api: { ports: ["+strings.Repeat("0, ", n)+"] } }"))
		if len(found) != min(n, maxFindings) || stopped != (n > maxFindings) {
			t.Errorf("%d faults give %d findings, stopped %t", n, len(found), stopped)
		}
		_, found, stopped = Read("", []byte("services: { api: { "+strings.Repeat("a: 1, ", n+1)+"} }"))
		if len(found) != min(n, maxFindings) || stopped != (n > maxFindings) {
			t.Errorf("%d repeated keys give %d findings, stopped %t", n, len(found), stopped)
		}
	}
}

// TestLevels: the layer below lets a caller look into 64 levels. No key that this reader
// keeps lies that deep, so it is asked here directly.
func TestLevels(t *testing.T) {
	t.Parallel()
	for _, depth := range []int{64, 65} {
		w, part, ok := load.ReadWritten([]byte(strings.Repeat("[", depth)+strings.Repeat("]", depth)), load.TagNone)
		if !ok {
			t.Fatal("not read")
		}
		reached := 1
		for {
			items := part.Items()
			if len(items) == 0 {
				break
			}
			part, reached = items[0], reached+1
		}
		found := w.Faults()
		if reached != 64 && depth == 64 || w.Stopped() != (depth > 64) || (len(found) == 1 && found[0].Kind == load.FaultTooDeep) != (depth > 64) {
			t.Errorf("%d levels: reached %d, %v", depth, reached, found)
		}
	}
}

// TestReplicasOverflow: a number no replica count has is refused and not cut.
func TestReplicasOverflow(t *testing.T) {
	t.Parallel()
	if f := mustRead(t, fmt.Sprintf("services: { api: { scale: %d } }", math.MaxInt32)); f == nil {
		t.Error("refused")
	}
	if f, _, _ := Read("", fmt.Appendf(nil, "services: { api: { scale: %d } }", int64(math.MaxInt32)+1)); f != nil {
		t.Error("read")
	}
}

// TestByteForms: a byte-order mark and CR LF change nothing but columns of the first line,
// and bytes that are no text have their position.
func TestByteForms(t *testing.T) {
	t.Parallel()
	text := fixtures(t)["ports-short"]
	want := readAndRender(text)
	windows := bytes.ReplaceAll(text, []byte("\n"), []byte("\r\n"))
	if got := readAndRender(append([]byte("\ufeff"), windows...)); got != want {
		t.Errorf("read otherwise:\n%s", got)
	}
	for text, at := range map[string][2]int{
		"services: {}\n# \xff": {2, 3}, "services: {}\n# \x00": {2, 3}, "services: {}\r# a": {1, 13},
	} {
		if _, found, _ := Read("", []byte(text)); len(found) != 1 || ([2]int{found[0].Line, found[0].Column}) != at {
			t.Errorf("%q: %v", text, found)
		}
	}
}

// check reads a text twice and requires what holds for every text.
func check(t *testing.T, data []byte) {
	t.Helper()
	file, found, stopped := Read("compose.yaml", data)
	again, foundAgain, stoppedAgain := Read("compose.yaml", data)
	if !reflect.DeepEqual(file, again) || !reflect.DeepEqual(found, foundAgain) || stopped != stoppedAgain {
		t.Fatal("two readings differ")
	}
	if (file == nil) == (len(found) == 0) || len(found) > maxFindings || stopped && file != nil {
		t.Fatalf("a file %t and %d findings", file != nil, len(found))
	}
	lines := bytes.Split(data, []byte("\n"))
	for _, d := range found {
		if d.Code != diag.ComposeSyntax.String() || d.File != "compose.yaml" {
			t.Fatalf("%+v", d)
		}
		fixed := false
		for p, w := range words {
			fixed = fixed || w.message == d.Message && w.hint == d.Hint && p != failed
		}
		if !fixed {
			t.Fatalf("a finding in other words: %+v", d)
		}
		if d.Line < 0 || d.Line > len(lines) || d.Line > 0 && (d.Column < 1 || d.Column > len(lines[d.Line-1])+1) {
			t.Fatalf("a finding outside the text: %+v", d)
		}
		tokens := strings.Split(d.Pointer, "/")
		for i, token := range tokens {
			if i != 2 && i > 0 && !tokenOfFormat(token) { // the name of a service is the author's
				t.Fatalf("a pointer with %q: %+v", token, d)
			}
		}
	}
	if file == nil {
		return
	}
	for _, s := range file.Services() {
		if same, ok := file.Service(s.Name()); !ok || same != s {
			t.Fatal("a service is not found by its name")
		}
		r := s.Replicas()
		if (r.State == ReplicasUnsettled) != (r.Reason != ReasonNone) || (r.State == ReplicasOne) != (r.Count == 1) {
			t.Fatalf("replicas %+v", r)
		}
		for _, p := range s.Ports() {
			if p.Settled != (p.From > 0) || p.From > p.To || p.To > 65535 || p.Settled && !s.Shows(p.From) {
				t.Fatalf("port %+v", p)
			}
		}
		for _, e := range s.Environment() {
			if (e.Form == Placeholder) != (e.Operator != "") || (e.Form == Literal) != (e.Form != Bare && !strings.Contains(e.Text.Reveal(), "$")) {
				t.Fatalf("entry %+v", e)
			}
		}
	}
}

func tokenOfFormat(token string) bool {
	if strings.Trim(token, "0123456789") == "" {
		return true
	}
	return slices.Contains([]string{"services", "include", "build", "context", "dockerfile", "target", "additional_contexts", "args",
		"image", "env_file", "path", "required", "environment", "ports", "protocol", "expose", "deploy", "mode", "replicas", "scale", "extends"}, token)
}

func FuzzCompose(f *testing.F) {
	files := fixtures(f)
	for _, name := range names(files) {
		f.Add(files[name])
	}
	for _, tc := range markerTexts {
		f.Add([]byte(tc.text))
	}
	f.Fuzz(func(t *testing.T, data []byte) { check(t, data) })
}

func readAndRender(data []byte) string {
	file, found, _ := Read("", data)
	return render(file, found)
}

// TestStopped: whether there was more to find is told where the count alone does not tell.
func TestStopped(t *testing.T) {
	t.Parallel()
	ports := func(n int, after string) string {
		return "services: { api: { ports: [" + strings.Repeat("0, ", n) + "] }" + after + " }"
	}
	// Each service repeats a key of 400,000 bytes, which is looked at each time.
	key := strings.Repeat("k", 400_000)
	long := "x: &x\n  ? " + key + "\n  : 1\n  ? " + key + "\n  : 2\nservices:\n"
	for i := range 99 {
		long += fmt.Sprintf("  s%d: *x\n", i)
	}
	for _, tc := range []struct {
		name, text string
		least      int
		most       int
		stopped    bool
	}{
		{"100 faults and much that is right after them", ports(100, ", web: { image: shop, ports: [80] }"), 100, 100, false},
		{"100 faults and one in another service", ports(100, ", web: { image: 7 }"), 100, 100, true},
		{"100 faults and a repeated key after them", ports(100, ", web: { a: 1, a: 2 }"), 100, 100, true},
		{"faults under a very long key, up to the limit of what is looked at", long, 2, 98, false},
		{"a second document", "a: 1\n---\nb: 1\n", 1, 1, false},
		{"no YAML", "services: [", 1, 1, false},
		{"nothing", "", 1, 1, false},
	} {
		file, found, stopped := Read("", []byte(tc.text))
		if file != nil || len(found) < tc.least || len(found) > tc.most || stopped != tc.stopped {
			t.Errorf("%s: a file %t, %d findings, stopped %t", tc.name, file != nil, len(found), stopped)
		}
	}
}

// TestJSON: a compose file in the form of JSON is read as YAML. The YAML library refuses
// two escapes that JSON has, so valid JSON with one of them is a finding in the escape.
func TestJSON(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, image string
		column      int // of the finding, and 0 for a text that is read
	}{
		{"no escape", `a/b`, 0},
		{"escapes that both have", `a\u002fb\n\"`, 0},
		{"an escaped slash", `a\/b`, 34},
		{"an escaped surrogate pair", `\ud83d\ude00`, 35},
	} {
		text := `{"services": {"api": {"image": "` + tc.image + `"}}}`
		if !json.Valid([]byte(text)) {
			t.Fatalf("%s: not JSON", tc.name)
		}
		file, found, _ := Read("", []byte(text))
		if tc.column == 0 {
			if file == nil {
				t.Errorf("%s: %v", tc.name, found)
			}
			continue
		}
		if file != nil || len(found) != 1 || found[0].Message != words[badYAML].message || found[0].Line != 1 || found[0].Column != tc.column {
			t.Errorf("%s: a file %t, %+v", tc.name, file != nil, found)
		}
	}
}

// TestShared: a text that is not its place's own is marked wherever a rule may put it
// into words, and one that is written here itself is not.
func TestShared(t *testing.T) {
	t.Parallel()
	const facts = "image: x, expose: [4444], ports: ['1:4444', { target: 4444 }], scale: 4444, deploy: { mode: m, replicas: 4444 }, " +
		"build: { context: c, dockerfile: d, target: t, additional_contexts: { n: v } }, env_file: [e, { path: e }]"
	const list = "build: { additional_contexts: [n=v] }"
	for _, tc := range []struct {
		name, text string
		shared     bool
	}{
		{"written here", "services: { a: { " + facts + " } }", false},
		{"a list written here", "services: { a: { " + list + " } }", false},
		{"written beside an anchor and an alias", "services: { a: { x-a: &a 1, x-b: *a, " + facts + " } }", false},
		{"written beside a merge", "x: &x { x-a: 1 }\nservices: { a: { <<: *x, " + facts + " } }", false},
		{"a merge", "x: &x { " + facts + " }\nservices: { a: { <<: *x } }", true},
		{"a merge of a list", "x: &x { " + list + " }\nservices: { a: { <<: *x } }", true},
		{"a merge written in place", "services: { a: { <<: { " + facts + " } } }", true},
		{"one of several merges", "x: &x { " + facts + " }\nservices: { a: { <<: [{ x-a: 1 }, *x] } }", true},
		{"an alias of the service", "x: &x { " + facts + " }\nservices: { a: *x }", true},
		{"an alias of all services", "x: &x { a: { " + facts + " } }\nservices: *x", true},
		{"inside an anchor", "services: { a: &a { " + facts + " } }", true},
		{"an alias of each", "x: [&p 4444, &s a, &q '1:4444']\nservices: { a: { image: *s, expose: [*p], ports: [*q, { target: *p }], scale: *p, " +
			"deploy: { mode: *s, replicas: *p }, build: { context: *s, dockerfile: *s, target: *s, additional_contexts: { n: *s } }, env_file: [*s, { path: *s }] } }", true},
		{"an anchor on each", "services: { a: { image: &a a, expose: [&b 4444], ports: [&c '1:4444', { target: &d 4444 }], scale: &e 4444, " +
			"deploy: { mode: &f a, replicas: &g 4444 }, build: { context: &h a, dockerfile: &i a, target: &j a, additional_contexts: { n: &k a } }, env_file: [&l a, { path: &m a }] } }", true},
	} {
		a, _ := mustRead(t, tc.text).Service("a")
		b := a.Build()
		marks := map[string]bool{}
		for name, s := range map[string]Scalar{"image": a.Image(), "mode": a.Mode(), "context": b.Context, "dockerfile": b.Dockerfile, "target": b.Target} {
			if s.Stated {
				marks[name] = s.Shared
			}
		}
		for i, c := range b.AdditionalContexts {
			marks[fmt.Sprint("additional context ", i)] = c.Value.Shared
		}
		for i, e := range a.EnvFiles() {
			marks[fmt.Sprint("env_file ", i)] = e.Path.Shared
		}
		for i, p := range a.Ports() {
			marks[fmt.Sprint("port ", i)] = p.Shared
		}
		if a.Scale().Stated {
			marks["scale"], marks["deploy.replicas"], marks["replicas"] = a.Scale().Shared, a.DeployReplicas().Shared, a.Replicas().Shared
		}
		if len(marks) != 14 && len(marks) != 1 {
			t.Errorf("%s: %d facts", tc.name, len(marks))
		}
		for name, is := range marks {
			if is != tc.shared {
				t.Errorf("%s: %s is shared: %t", tc.name, name, is)
			}
		}
	}

	// A mark is for one fact alone, and for the count when one of its numbers has it.
	a, _ := mustRead(t, "x: &x 4444\nservices: { a: { expose: [*x, 80, '$P', &v '$P'], scale: *x, deploy: { replicas: 4444 } } }").Service("a")
	for i, want := range []bool{true, false, false, true} {
		if a.Ports()[i].Shared != want {
			t.Errorf("port %d is shared: %t", i, !want)
		}
	}
	if a.DeployReplicas().Shared || !a.Scale().Shared || !a.Replicas().Shared {
		t.Error("a count of two numbers")
	}
	// Either part of a port written as a map marks it.
	a, _ = mustRead(t, "x: &x udp\nservices: { a: { ports: [{ target: 80, protocol: *x }] } }").Service("a")
	if !a.Ports()[0].Shared {
		t.Error("a protocol that is an alias")
	}
}

func TestInclude(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]bool{
		"[]": false, "": false, "!reset [o.yaml]": false, "!override []": false,
		"[o.yaml]": true, "o.yaml": true, "[{ path: o.yaml }]": true, "[7]": true, "{}": true,
	} {
		at, has := mustRead(t, "include: "+text+"\nservices: {}").Include()
		if has != want || (at != Place{}) != want {
			t.Errorf("include: %s: %t at %v", text, has, at)
		}
	}
	if _, has := mustRead(t, "x: &x []\ninclude: *x").Include(); has {
		t.Error("an alias of an empty list")
	}
}

// TestVariableOfReplicas: with ReasonVariable, the facts tell which one holds the variable.
func TestVariableOfReplicas(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]string{
		"deploy: { mode: $M }":               "deploy.mode",
		"deploy: { mode: $M, replicas: 1 }":  "deploy.mode",
		"deploy: { mode: $M, replicas: $N }": "deploy.mode",
		"deploy: { replicas: $N }":           "deploy.replicas",
		"scale: $N":                          "scale",
	} {
		s, _ := mustRead(t, "services: { a: { "+text+" } }").Service("a")
		got, at := "scale", s.Scale().At
		if mode := s.Mode(); mode.Stated && !mode.Literal {
			got, at = "deploy.mode", mode.At
		} else if s.DeployReplicas().Stated {
			got, at = "deploy.replicas", s.DeployReplicas().At
		}
		if r := s.Replicas(); r.Reason != ReasonVariable || got != want || r.At != at {
			t.Errorf("%s: %s, %+v", text, got, r)
		}
	}
}

// TestSharedNames: the name of a service follows the rule of every other text, and no
// pointer holds one that is not its place's own.
func TestSharedNames(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, text string // %s is the service's value
		shared     bool
	}{
		{"written here", "services: { a: %s }", false},
		{"beside a merge", "x: &x { b: }\nservices: { <<: *x, a: %s }", false},
		{"a value with an anchor", "services: { a: &a %s }", false},
		{"a merge", "x: &x { a: %s }\nservices: { <<: *x }", true},
		{"a merge written in place", "services: { <<: { a: %s } }", true},
		{"an alias of the services", "x: &x { a: %s }\nservices: *x", true},
		{"services with an anchor", "services: &x { a: %s }", true},
		{"a name with an anchor", "services: { &x a: %s }", true},
		{"a name that is an alias", "x: &x a\nservices: { *x : %s }", true},
	} {
		a, ok := mustRead(t, fmt.Sprintf(tc.text, "{ image: b }")).Service("a")
		if !ok || a.NameShared() != tc.shared {
			t.Errorf("%s: %t, shared %t", tc.name, ok, a.NameShared())
		}
		for value, below := range map[string]string{"5": "", "{ image: 5 }": "/image", "{ ports: [0] }": "/ports/0"} {
			want := "/services"
			if !tc.shared {
				want += "/a" + below
			}
			if _, found, _ := Read("", fmt.Appendf(nil, tc.text, value)); len(found) != 1 || found[0].Pointer != want {
				t.Errorf("%s: %s: %+v, want the pointer %s", tc.name, value, found, want)
			}
		}
	}
}

// looked reads a text and returns how many bytes of it were looked at.
func looked(text string) (*File, diag.Diagnostics, int) {
	r := &reader{}
	f := r.read([]byte(text))
	return f, r.found, r.written.Looked()
}

// TestLookedOnce: a long text is looked at a fixed number of times, however often it is
// used and wherever it stands.
func TestLookedOnce(t *testing.T) {
	t.Parallel()
	const size = 200_000
	long := strings.Repeat("$a", size/2)
	for _, tc := range []struct {
		name, long, use string // the use is repeated
		in              string // %s is the uses
	}{
		{"environment items", long, "*v, ", "services: { a: { environment: [%s] } }"},
		{"environment items with a name", "A=" + long, "*v, ", "services: { a: { environment: [%s] } }"},
		{"environment values", long, "k#: *v, ", "services: { a: { environment: { %s } } }"},
		{"arguments", long, "*v, ", "services: { a: { build: { args: [%s] } } }"},
		{"additional contexts", long, "*v, ", "services: { a: { build: { additional_contexts: [%s] } } }"},
		{"additional contexts by name", long, "k#: *v, ", "services: { a: { build: { additional_contexts: { %s } } } }"},
		{"ports", long, "*v, ", "services: { a: { ports: [%s] } }"},
		{"exposed ports", long, "*v, ", "services: { a: { expose: [%s] } }"},
		{"targets", long, "{ target: *v }, ", "services: { a: { ports: [%s] } }"},
		{"protocols", long, "{ target: 80, protocol: *v }, ", "services: { a: { ports: [%s] } }"},
		{"environment files", long, "*v, ", "services: { a: { env_file: [%s] } }"},
		{"required files", long, "{ path: a, required: *v }, ", "services: { a: { env_file: [%s] } }"},
		{"images", long, "k#: { image: *v }, ", "services: { %s }"},
		{"replicas", long, "k#: { deploy: { replicas: *v } }, ", "services: { %s }"},
		{"modes", long, "k#: { deploy: { mode: *v } }, ", "services: { %s }"},
	} {
		const uses = 2000
		var b strings.Builder
		for i := range uses {
			b.WriteString(strings.ReplaceAll(tc.use, "#", fmt.Sprint(i)))
		}
		f, found, bytes := looked(fmt.Sprintf("x: &v \"%s\"\n", tc.long) + fmt.Sprintf(tc.in, b.String()))
		if f == nil || len(found) > 0 {
			t.Errorf("%s: %v", tc.name, found)
		}
		// The kind of the text, at most three things made of it, and the short rest.
		if bytes < size || bytes > 5*size {
			t.Errorf("%s: %d bytes looked at for a text of %d", tc.name, bytes, size)
		}
	}
}

// TestLookedLimit: the keys of a map are looked at for each use of it, and that has a limit.
func TestLookedLimit(t *testing.T) {
	t.Parallel()
	const limit = 32 << 20
	const size = 40_000
	used := func(times int) string {
		var b strings.Builder
		b.WriteString("x: &x\n  ? " + strings.Repeat("k", size) + "\n  : 1\nservices:\n")
		for i := range times {
			fmt.Fprintf(&b, "  s%d: *x\n", i)
		}
		return b.String()
	}
	under := limit/size - 1
	if f, found, bytes := looked(used(under)); f == nil || len(found) > 0 || bytes > limit || bytes < under*size {
		t.Errorf("under the limit: %d bytes, %v", bytes, found)
	}
	// However many uses there are, reading ends with the one that passes the limit.
	for _, times := range []int{under + 2, 50_000} {
		_, found, bytes := looked(used(times))
		if len(found) != 1 || found[0].Message != words[tooLarge].message || bytes <= limit || bytes > limit+2*size {
			t.Errorf("%d uses: %d bytes, %v", times, bytes, found)
		}
	}
	if f, _, stopped := Read("", []byte(used(under+2))); f != nil || stopped {
		t.Errorf("a file %t, stopped %t", f != nil, stopped)
	}
	// A short text is used as often as the count of values lets it be.
	if f, found, bytes := looked("x: &v A=$a\nservices: { a: { environment: [" + strings.Repeat("*v, ", 90_000) + "] } }"); f == nil || bytes > 1000 {
		t.Errorf("a short text: %d bytes, %v", bytes, found)
	}
}

// TestPointerLimit: the name of a service can be as long as the file, and stands in the
// pointer of every finding below it.
func TestPointerLimit(t *testing.T) {
	t.Parallel()
	const limit = 32 << 20
	for _, tc := range []struct {
		name          string
		size, faults  int
		want          int
		stopped, tick bool
	}{
		{"a short name", 10, 90, 90, false, false},
		{"a long name below the limit", 3_900_000, 8, 8, false, false},
		{"a long name past the limit", 3_900_000, 200, 8, true, false},
		{"a name of characters that a pointer escapes", 3_900_000, 200, 4, true, true},
	} {
		name := strings.Repeat("a", tc.size)
		if tc.tick {
			name = strings.Repeat("~", tc.size)
		}
		f, found, stopped := Read("", []byte("services:\n  ? "+name+"\n  : { ports: ["+strings.Repeat("0, ", tc.faults)+"] }"))
		total := 0
		for _, d := range found {
			total += len(d.Pointer)
		}
		if f != nil || len(found) != tc.want || stopped != tc.stopped || total > limit {
			t.Errorf("%s: %d findings with pointers of %d bytes, stopped %t", tc.name, len(found), total, stopped)
		}
	}
}

func TestHostPart(t *testing.T) {
	t.Parallel()
	for port, want := range map[string]problem{
		"8080:80": -1, "0:80": -1, ":80": -1, "8080-8090:80": -1, "127.0.0.1:80:80": -1, "127.0.0.1::80": -1, "::80": -1,
		"[::1]:6001:6001": -1, "::1:6001:6001": -1, "[::1]::80": -1, "[]:80:80": -1, "0.0.0.0:80-81:80": -1,
		"${HOST}:80:80": -1, "$HOST:80": -1, "${HOST:-x y}:80": -1, "127.0.0.${N}:80:80": -1, "80${N}:80": -1, "127.0.0.1:${P}:80": -1,
		"${A}${B}:80": -1, "[${A}]:80:80": -1,
		"x y:80": badHost, " 80:80": badHost, "80 :80": badHost, "x:80": badHost, "80/tcp:80": badHost, "65536:80": badHost, "-:80": badHost, "80-:80": badHost,
		"localhost:80:80": badHost, "127.0.0.1:80": badHost, "300.0.0.1:80:80": badHost, "[::1:80:80": badHost, "[fe80::1%eth0]:1:80": badHost, "::1]:80:80": badHost,
		"1:2:3:80": badHost, "$HOST x:80:80": badHost, "x$HOST/:80": badHost, "$$:80": badHost, "$:80": badHost,
	} {
		f, found, _ := Read("", fmt.Appendf(nil, "services: { a: { ports: [%q] } }", port))
		if want < 0 {
			if f == nil {
				t.Errorf("%s: %v", port, found)
			} else if a, _ := f.Service("a"); !a.Ports()[0].Settled {
				t.Errorf("%s: %+v", port, a.Ports())
			}
			continue
		}
		if len(found) != 1 || found[0].Message != words[want].message {
			t.Errorf("%s: %v", port, found)
		}
	}
}

// TestOtherSource: what a service extends and what the file includes can state any key that
// the service does not, so nothing is shown but what the service states whatever they hold.
func TestOtherSource(t *testing.T) {
	t.Parallel()
	const one, all = "deploy: { mode: replicated, replicas: 1 }", "scale: 1, deploy: { mode: replicated, replicas: 1 }"
	for _, tc := range []struct {
		service string
		state   ReplicasState // where there is another source, and its reason goes with unsettled
		alone   ReplicasState // where there is none
	}{
		{"", ReplicasUnsettled, ReplicasNotStated},
		{"scale: 1", ReplicasUnsettled, ReplicasOne},
		{"scale: 0", ReplicasUnsettled, ReplicasOther},
		{"deploy: { mode: replicated }", ReplicasUnsettled, ReplicasNotStated},
		{one, ReplicasUnsettled, ReplicasOne},
		{"scale: 1, deploy: { mode: replicated }", ReplicasUnsettled, ReplicasOne},
		{"scale: 1, deploy: { replicas: 1 }", ReplicasUnsettled, ReplicasOne},
		{"scale: !reset 1, " + one, ReplicasUnsettled, ReplicasOne},
		{"scale: null, " + one, ReplicasUnsettled, ReplicasOne},
		{all, ReplicasOne, ReplicasOne},
		{"<<: { scale: 1 }, " + one, ReplicasOne, ReplicasOne},
		{"scale: 0, deploy: { mode: replicated, replicas: 0 }", ReplicasOther, ReplicasOther},
		{"scale: 2", ReplicasOther, ReplicasOther},
		{"deploy: { mode: replicated, replicas: 2 }", ReplicasUnsettled, ReplicasOther},
		{"scale: 2, deploy: { mode: global, replicas: 2 }", ReplicasOther, ReplicasOther},
	} {
		for _, source := range []struct {
			before, inside, after string
			reason                Reason
		}{
			{"", "", "", ReasonNone},
			{"include: []\n", "extends: null, ", "", ReasonNone},
			{"include: !reset [o.yaml]\n", "extends: !reset b, ", "", ReasonNone},
			{"", "extends: b, ", "", ReasonExtends},
			{"", "extends: !override null, ", "", ReasonExtends},
			{"", "<<: { extends: b }, ", "", ReasonExtends},
			{"include: [o.yaml]\n", "", "", ReasonInclude},
			{"", "", "include: [o.yaml]\n", ReasonInclude},
			{"include: [o.yaml]\n", "extends: b, ", "", ReasonExtends},
		} {
			if strings.HasPrefix(tc.service, "<<") && strings.HasPrefix(source.inside, "<<") {
				continue // one map has one merge key
			}
			text := source.before + "services: { a: { " + source.inside + "expose: [80], " + tc.service + " } }\n" + source.after
			a, _ := mustRead(t, text).Service("a")
			want := tc.state
			if source.reason == ReasonNone {
				want = tc.alone
			}
			r := a.Replicas()
			if r.State != want || want == ReplicasUnsettled && r.Reason != source.reason {
				t.Errorf("%sreplicas %s, %s", text, states[r.State], reasons[r.Reason])
			}
			reason, at, open := a.PortsOpen()
			if reason != source.reason || open != (reason != ReasonNone) || open != (at != Place{}) {
				t.Errorf("%sports open %t, %s at %v", text, open, reasons[reason], at)
			}
			if r.State == ReplicasUnsettled && r.At != at {
				t.Errorf("%sreplicas are open at %v, and ports at %v", text, r.At, at)
			}
		}
	}
}

// TestCountUnderReplicasBesideAScale: Docker Compose takes scale before deploy.replicas, so
// a number above one under deploy.replicas is the count only where no scale is stated.
func TestCountUnderReplicasBesideAScale(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		service string
		state   ReplicasState
		count   int
		reason  Reason
	}{
		{`scale: "${N}", deploy: { replicas: 3 }`, ReplicasUnsettled, 0, ReasonBothStated},
		{`profiles: [p], scale: "${N:-1}", deploy: { mode: replicated, replicas: 3 }`, ReplicasUnsettled, 0, ReasonBothStated},
		{`profiles: [p], scale: "${N:-4}", deploy: { mode: replicated, replicas: 3 }`, ReplicasUnsettled, 0, ReasonBothStated},
		{`scale: "${N}", deploy: { mode: global, replicas: 3 }`, ReplicasUnsettled, 0, ReasonGlobal},
		{`scale: 3, deploy: { replicas: "${N}" }`, ReplicasOther, 3, ReasonNone},
		{`profiles: [p], scale: 3, deploy: { mode: replicated, replicas: "${N:-1}" }`, ReplicasOther, 3, ReasonNone},
		{`scale: 3, deploy: { replicas: 3 }`, ReplicasOther, 3, ReasonNone},
		{`deploy: { replicas: 3 }`, ReplicasOther, 3, ReasonNone},
		{`scale: 3`, ReplicasOther, 3, ReasonNone},
	} {
		a, _ := mustRead(t, "services: { a: { "+tc.service+" } }\n").Service("a")
		if r := a.Replicas(); r.State != tc.state || r.Count != tc.count || r.Reason != tc.reason {
			t.Errorf("%s: replicas %s %d, %s", tc.service, states[r.State], r.Count, reasons[r.Reason])
		}
	}
}

// TestOverrideOfAScalar: a scalar with the tag !override is a text, and not what it looks
// like. So it states something also where it looks like nothing.
func TestOverrideOfAScalar(t *testing.T) {
	t.Parallel()
	f := mustRead(t, "x: &n !override null\nservices:\n  a:\n    extends: *n\n    image: !override 7\n    build: !override null\n"+
		"    env_file: [!override null, { path: !override true, required: !override false }]\n"+
		"    environment: { N: !override null, T: !override true, F: !override 1.0, D: !override 2020-01-01, E: !override , B: null }\n"+
		"    expose: [!override 80]\n    scale: !override 1\n    deploy: { mode: !override replicated, replicas: !override '1' }\n")
	a, _ := f.Service("a")
	if _, extends := a.Extends(); !extends {
		t.Error("it extends the service null")
	}
	if a.Image().Text != "7" || a.Build().Form != BuildContext || a.Build().Context.Text != "null" {
		t.Errorf("image %+v, build %+v", a.Image(), a.Build())
	}
	if files := a.EnvFiles(); len(files) != 2 || files[0].Path.Text != "null" || files[1].Path.Text != "true" || files[1].Required != RequiredNo {
		t.Errorf("env_file %+v", files)
	}
	want := map[string]string{"N": "null", "T": "true", "F": "1.0", "D": "2020-01-01", "E": "", "B": bare}
	if got := environmentOf(a); !maps.Equal(got, want) {
		t.Errorf("environment %q", got)
	}
	for _, e := range a.Environment() {
		if e.Name != "B" && (e.Kind != KindText || e.Form != Literal) {
			t.Errorf("%s: %s, %s", e.Name, e.Kind, e.Form)
		}
	}
	if !a.Shows(80) || a.Replicas().State != ReplicasOne {
		t.Errorf("ports %+v, replicas %+v", a.Ports(), a.Replicas())
	}
	// A text that is no number, no port and no map is refused as any other such text is.
	for text, pointer := range map[string]string{
		"scale: !override null":                             "/services/a/scale",
		"scale: !override 1.5":                              "/services/a/scale",
		"deploy: { replicas: !override ~ }":                 "/services/a/deploy/replicas",
		"deploy: { mode: !override }":                       "/services/a/deploy/mode",
		"deploy: !override null":                            "/services/a/deploy",
		"expose: !override null":                            "/services/a/expose",
		"expose: [!override null]":                          "/services/a/expose/0",
		"environment: !override null":                       "/services/a/environment",
		"env_file: [{ path: a, required: !override null }]": "/services/a/env_file/0/required",
	} {
		file, found, _ := Read("", []byte("services: { a: { "+text+" } }"))
		if file != nil || len(found) != 1 || found[0].Pointer != pointer {
			t.Errorf("%s: a file %t, %+v", text, file != nil, found)
		}
	}
	// A list or a map with the tag is what it was.
	a, _ = mustRead(t, "services: { a: !override { expose: [80] }, b: { expose: !override [81] } }").Service("a")
	if !a.Shows(80) || !a.Part("").Map {
		t.Errorf("a map: %+v", a)
	}
}

// TestTagFindingsShowNoText: a finding about a tag has no text of the author.
func TestTagFindingsShowNoText(t *testing.T) {
	t.Parallel()
	const s = "SECRETTEXT"
	for _, text := range []string{
		"services: {a: !override {image: x, " + s + ": !reset " + s + "}}\n",
		"services: {a: {environment: !override {" + s + ": !reset " + s + "}}}\n",
		"services: {a: {environment: !override [!reset " + s + "=" + s + "]}}\n",
		"services: {a: {build: !override {context: /x, args: {" + s + ": !reset " + s + "}}}}\n",
		"services: {a: {build: !override {context: !reset " + s + "}}}\n",
		"x-s: &s " + s + "\nservices: !override {*s : !reset {image: x}}\n",
		"x-s: &s {" + s + ": {deploy: {replicas: !reset 3}}}\nservices: !override {<<: *s }\n",
		"x-s: &s " + s + "\nservices: !override {a: {*s : !reset 3}}\n",
		"services: {a: {ports: !override [{target: 80, name: !reset " + s + "}, !reset " + s + "], deploy: !override {" + s + ": 1, mode: !reset " + s + "}}}\n",
		"services: {a: {scale: !override " + s + ", expose: !override " + s + "}}\n",
	} {
		_, found, _ := Read("", []byte(text))
		if len(found) == 0 || strings.Contains(found.Text(), s) {
			t.Errorf("%s%s", text, found.Text())
		}
	}
}
