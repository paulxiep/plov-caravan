package resolve

// The expectations of the definition corpus: what must be found in each fixture,
// written down apart from the rules that find it. testdata/expectations/README.md
// describes the files.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
)

// expectationDirs are the folders an expectation refers to.
type expectationDirs struct {
	definition, expectations, compose, source string
}

var corpusExpectations = expectationDirs{
	definition:   "../../testdata/definition",
	expectations: "../../testdata/expectations",
	compose:      "../../testdata/compose",
	source:       "../../testdata/source",
}

// refusalArea is how the code of a refusal starts. The rules have no code in it.
const refusalArea = "target."

// expectedFinding is one finding as far as an expectation states it.
type expectedFinding struct {
	Code     string
	Pointer  string
	Severity string // "error" or "warning"
	Target   string // the target the finding is about; "" for the definition
}

// expectedContext is one setting a fixture is judged in, as its file states it.
type expectedContext struct {
	compose, source      string // "" for none
	reads                []string
	rules, withoutSource []expectedFinding
	// The refusals, kept apart from what the rules find.
	refusals, refusalsWithout []expectedFinding
}

// expectedCase is one run over a fixture and what it must give.
type expectedCase struct {
	Fixture    string // the path below testdata/definition
	Definition []byte
	// The names below testdata/compose and testdata/source, "" for none, and
	// what they hold, nil for none.
	ComposeName string
	Compose     []byte
	SourceName  string
	Source      fs.FS
	Reads       []string // the only paths that may be read in Source
	Findings    []expectedFinding
	Refusals    []expectedFinding
}

// judged returns every case of the corpus: each context of each fixture with its
// source tree, and again with none. A context without a source tree is one case.
func judged(t *testing.T) []expectedCase {
	t.Helper()
	cases, problems := expectedCases(corpusExpectations)
	for _, p := range problems {
		t.Error(p)
	}
	if len(problems) > 0 {
		t.FailNow()
	}
	return cases
}

// failer is the part of *testing.T that compareFindings uses, so that a test can
// show that a comparison fails.
type failer interface {
	Helper()
	Errorf(format string, args ...any)
}

// compareFindings fails unless got is want: the same findings, as often and in
// the same order.
func compareFindings(t failer, want, got []expectedFinding) {
	t.Helper()
	if !slices.Equal(want, got) {
		t.Errorf("findings differ:\nwant %+v\ngot  %+v", want, got)
	}
}

// expectedCases reads the expectations and pairs them with the fixtures. Each
// problem starts with the file it is about and then its kind. Cases are returned
// only when there is no problem.
func expectedCases(dirs expectationDirs) ([]expectedCase, []string) {
	var problems []string
	problemf := func(file, kind, format string, args ...any) {
		problems = append(problems, file+": "+kind+": "+fmt.Sprintf(format, args...))
	}

	fixtures, err := filesBelow(dirs.definition)
	if err != nil {
		return nil, []string{"definition: unreadable: " + err.Error()}
	}
	fixtures = slices.DeleteFunc(fixtures, func(name string) bool {
		return !strings.HasPrefix(name, "schema/accept/") && !strings.HasPrefix(name, "valid/")
	})
	fixtures = slices.DeleteFunc(fixtures, func(name string) bool { return !strings.EqualFold(path.Ext(name), ".json") })

	files, err := filesBelow(dirs.expectations)
	if err != nil {
		return nil, []string{"expectations: unreadable: " + err.Error()}
	}
	// Two files are for one fixture when their paths differ only in letter case
	// or in what follows the first dot of the name.
	claims := map[string][]string{}
	for _, name := range files {
		if name == "README.md" {
			continue
		}
		base, _, _ := strings.Cut(path.Base(name), ".")
		key := strings.ToLower(path.Join(path.Dir(name), base))
		claims[key] = append(claims[key], name)
	}

	var cases []expectedCase
	claimed := map[string]bool{}
	for _, key := range slices.Sorted(maps.Keys(claims)) {
		names := claims[key]
		if len(names) > 1 {
			problemf(names[0], "repeated", "%q are for one fixture", names)
			for _, name := range names {
				claimed[name] = true
			}
			continue
		}
		name := names[0]
		if !slices.Contains(fixtures, name) {
			problemf(name, "orphaned", "no fixture that takes an expectation has this path")
			continue
		}
		claimed[name] = true
		raw, err := os.ReadFile(filepath.Join(dirs.expectations, filepath.FromSlash(name)))
		if err != nil {
			problemf(name, "unreadable", "%v", err)
			continue
		}
		contexts, err := readContexts(raw)
		if errors.Is(err, errWrongList) {
			problemf(name, "area", "%v", err)
			continue
		}
		if err != nil {
			problemf(name, "unreadable", "%v", err)
			continue
		}
		if err := checkVerdict(name, contexts); err != nil {
			problemf(name, "verdict", "%v", err)
		}
		definition, err := os.ReadFile(filepath.Join(dirs.definition, filepath.FromSlash(name)))
		if err != nil {
			problemf(name, "unreadable", "the fixture: %v", err)
			continue
		}
		for _, c := range contexts {
			run := expectedCase{Fixture: name, Definition: definition, ComposeName: c.compose}
			if c.compose != "" {
				if !fs.ValidPath(c.compose) {
					problemf(name, "context", "%q is not a path below the compose folder", c.compose)
				} else if run.Compose, err = os.ReadFile(filepath.Join(dirs.compose, filepath.FromSlash(c.compose))); err != nil {
					problemf(name, "context", "no compose file %q", c.compose)
				}
			}
			if c.source != "" {
				dir := filepath.Join(dirs.source, filepath.FromSlash(c.source))
				if info, err := os.Stat(dir); !fs.ValidPath(c.source) || err != nil || !info.IsDir() {
					problemf(name, "context", "no source tree %q", c.source)
				}
				supplied := run
				supplied.SourceName, supplied.Source = c.source, os.DirFS(dir)
				supplied.Reads, supplied.Findings, supplied.Refusals = c.reads, c.rules, c.refusals
				cases = append(cases, supplied)
			}
			run.Findings, run.Refusals = c.withoutSource, c.refusalsWithout
			cases = append(cases, run)
		}
	}
	for _, name := range fixtures {
		if !claimed[name] {
			problemf(name, "missing", "the fixture has no expectation")
		}
	}
	if len(problems) > 0 {
		return nil, problems
	}
	return cases, nil
}

// filesBelow lists every file in dir, by its slash path below dir.
func filesBelow(dir string) ([]string, error) {
	var names []string
	err := fs.WalkDir(os.DirFS(dir), ".", func(name string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			names = append(names, name)
		}
		return err
	})
	return names, err
}

// checkVerdict checks the findings against what the folder of a fixture says of
// it, so that an expectation cannot quietly contradict its folder.
func checkVerdict(name string, contexts []expectedContext) error {
	var errs, warnings, refusals, both int
	for _, c := range contexts {
		for _, run := range [][2][]expectedFinding{{c.rules, c.refusals}, {c.withoutSource, c.refusalsWithout}} {
			failed := 0
			for _, f := range run[0] {
				if f.Severity == "error" {
					failed++
				} else {
					warnings++
				}
			}
			errs += failed
			refusals += len(run[1])
			if failed > 0 && len(run[1]) > 0 {
				both++
			}
		}
	}
	switch path.Dir(name) {
	case "schema/accept":
		if errs+warnings+refusals > 0 {
			return errors.New("a clean fixture expects no finding")
		}
	case "valid/accept/refused":
		if errs > 0 {
			return errors.New("a fixture that only a target refuses expects no error of the rules")
		}
		if refusals == 0 {
			return errors.New("a refused fixture expects a refusal")
		}
	case "valid/accept/warned":
		if errs > 0 || warnings == 0 || refusals > 0 {
			return errors.New("a warned fixture expects warnings, no error and no refusal")
		}
	case "valid/accept/rules":
		if errs == 0 || refusals > 0 {
			return errors.New("the fixture expects an error of the rules and no refusal")
		}
	case "valid/accept/mixed":
		if both == 0 {
			return errors.New("the fixture expects an error of the rules and a refusal together")
		}
	}
	return nil
}

var errWrongList = errors.New(`the code of a refusal starts with "` + refusalArea + `", and that of no rule finding does`)

// readContexts decodes an expectation file. It is strict: every member is
// required, and none may be unknown, repeated, in another letter case or of
// another type.
func readContexts(raw []byte) ([]expectedContext, error) {
	if !json.Valid(raw) {
		return nil, errors.New("not one JSON value")
	}
	top, err := membersExactly(raw, "contexts")
	if err != nil {
		return nil, err
	}
	items, err := listValue(top["contexts"])
	if err != nil {
		return nil, fmt.Errorf("contexts: %w", err)
	}
	if len(items) == 0 {
		return nil, errors.New("contexts: empty")
	}
	var contexts []expectedContext
	for i, item := range items {
		c, err := readContext(item)
		if err != nil {
			return nil, fmt.Errorf("context %d: %w", i, err)
		}
		if slices.ContainsFunc(contexts, func(o expectedContext) bool { return o.compose == c.compose && o.source == c.source }) {
			return nil, fmt.Errorf("context %d: its compose file and source tree are those of an earlier one", i)
		}
		contexts = append(contexts, c)
	}
	return contexts, nil
}

func readContext(raw json.RawMessage) (c expectedContext, err error) {
	m, err := membersExactly(raw, "compose", "source", "reads", "rules", "rules_without_source", "refusals", "refusals_without_source")
	if err != nil {
		return c, err
	}
	if c.compose, err = nameOrNull(m["compose"]); err != nil {
		return c, fmt.Errorf("compose: %w", err)
	}
	if c.source, err = nameOrNull(m["source"]); err != nil {
		return c, fmt.Errorf("source: %w", err)
	}
	reads, err := listValue(m["reads"])
	if err != nil {
		return c, fmt.Errorf("reads: %w", err)
	}
	for _, item := range reads {
		p, err := stringValue(item)
		if err != nil || !fs.ValidPath(p) || slices.Contains(c.reads, p) {
			return c, fmt.Errorf("reads: %s is not a path in the source tree, or is repeated", item)
		}
		c.reads = append(c.reads, p)
	}
	if c.source == "" && len(c.reads) > 0 {
		return c, errors.New("reads: there is no source tree to read")
	}
	if c.rules, c.withoutSource, err = listPair(m, "rules", c.source, false); err != nil {
		return c, err
	}
	c.refusals, c.refusalsWithout, err = listPair(m, "refusals", c.source, true)
	return c, err
}

// listPair reads the list of a context under the name, and the one without a
// source tree, which is stated only where it differs. Every code of the two is
// a refusal's, or none is.
func listPair(m map[string]json.RawMessage, name, source string, refusals bool) (with, without []expectedFinding, err error) {
	other := name + "_without_source"
	if with, err = findingList(m[name]); err != nil {
		return nil, nil, fmt.Errorf("%s: %w", name, err)
	}
	without = with
	if !isNull(m[other]) {
		if without, err = findingList(m[other]); err != nil {
			return nil, nil, fmt.Errorf("%s: %w", other, err)
		}
		if source == "" || slices.Equal(with, without) {
			return nil, nil, fmt.Errorf("%s: stated only where it differs from %s", other, name)
		}
	}
	for _, f := range slices.Concat(with, without) {
		if strings.HasPrefix(f.Code, refusalArea) != refusals {
			return nil, nil, fmt.Errorf("%s: %s: %w", name, f.Code, errWrongList)
		}
	}
	return with, without, nil
}

func findingList(raw json.RawMessage) ([]expectedFinding, error) {
	items, err := listValue(raw)
	if err != nil {
		return nil, err
	}
	var findings []expectedFinding
	for i, item := range items {
		m, err := membersExactly(item, "code", "pointer", "severity", "target")
		if err != nil {
			return nil, fmt.Errorf("finding %d: %w", i, err)
		}
		var f expectedFinding
		var codeErr, pointerErr, severityErr, targetErr error
		f.Code, codeErr = stringValue(m["code"])
		f.Pointer, pointerErr = stringValue(m["pointer"])
		f.Severity, severityErr = stringValue(m["severity"])
		f.Target, targetErr = nameOrNull(m["target"])
		if err := errors.Join(codeErr, pointerErr, severityErr, targetErr); err != nil {
			return nil, fmt.Errorf("finding %d: %w", i, err)
		}
		if f.Code == "" || f.Pointer != "" && !strings.HasPrefix(f.Pointer, "/") || f.Severity != "error" && f.Severity != "warning" {
			return nil, fmt.Errorf("finding %d: a code, a JSON Pointer and a severity of error or warning are needed", i)
		}
		findings = append(findings, f)
	}
	return findings, nil
}

// membersExactly returns the members of an object that has these and no others,
// each once.
func membersExactly(raw json.RawMessage, names ...string) (map[string]json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if open, err := dec.Token(); err != nil || open != json.Delim('{') {
		return nil, errors.New("not an object")
	}
	members := map[string]json.RawMessage{}
	for dec.More() {
		token, err := dec.Token()
		if err != nil {
			return nil, err
		}
		name, _ := token.(string)
		if _, ok := members[name]; ok || !slices.Contains(names, name) {
			return nil, fmt.Errorf("the member %q is unknown or repeated", name)
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return nil, err
		}
		members[name] = value
	}
	for _, name := range names {
		if _, ok := members[name]; !ok {
			return nil, fmt.Errorf("the member %q is missing", name)
		}
	}
	return members, nil
}

func isNull(raw json.RawMessage) bool { return string(bytes.TrimSpace(raw)) == "null" }

func stringValue(raw json.RawMessage) (string, error) {
	var s *string
	if err := json.Unmarshal(raw, &s); err != nil || s == nil {
		return "", fmt.Errorf("%s is not a string", raw)
	}
	return *s, nil
}

// nameOrNull reads a name that null leaves out; an empty name is no name.
func nameOrNull(raw json.RawMessage) (string, error) {
	if isNull(raw) {
		return "", nil
	}
	s, err := stringValue(raw)
	if err == nil && s == "" {
		err = errors.New("an empty name; write null for none")
	}
	return s, err
}

func listValue(raw json.RawMessage) ([]json.RawMessage, error) {
	var items []json.RawMessage
	if isNull(raw) || json.Unmarshal(raw, &items) != nil {
		return nil, fmt.Errorf("%s is not a list", raw)
	}
	return items, nil
}

func TestExpectations(t *testing.T) {
	cases := judged(t)
	fixtures := map[string]bool{}
	for _, c := range cases {
		fixtures[c.Fixture] = true
	}
	t.Logf("%d fixtures, %d cases", len(fixtures), len(cases))
}

// The clean fixtures and those that only a target refuses are judged with the
// three services and a source tree without a manifest. The clean ones whose
// target leaves the entry "worker" off are judged with "api" alone as well.
// The controls listed in ownContext are about a rule, and each is judged in the
// context its own expectation names.
func TestExpectationContexts(t *testing.T) {
	ownContext := []string{"ids-distinct", "references-resolved", "access-allowed", "triggers-of-two-queues", "cron-schedule-and-zone-accepted", "code-set-spellings", "code-set-parent-spellings", "caller-in-the-code-set-with-an-sdk", "peer-beside-local-engine", "engine-declared-by-the-compose-file", "function-beside-a-compose-service", "peer-of-no-caller", "language-stated-beside-no-manifest", "language-stated-go-beside-a-directory", "language-agrees", "language-java-beside-package-json", "language-java-beside-two-manifests", "language-javascript-beside-typescript", "language-settled-among-two-manifests", "language-without-sdk-and-no-wagon", "port-one-of-several", "singletons-shown-to-run-once", "ordinary-entries-with-unsettled-counts", "entry-in-a-file-with-include", "singleton-provider-left-off"}
	apiOnly := []string{
		"target-entries", "trigger-cron-timezone", "trigger-cron", "trigger-each-kind",
		"trigger-queue-batch-largest", "uses-both-forms", "uses-with-access",
	}
	with := map[string][]string{} // fixture to the compose files it is judged with
	for _, c := range judged(t) {
		dir := path.Dir(c.Fixture)
		if (dir == "schema/accept" || dir == "valid/accept/refused") && c.Source != nil && c.SourceName == "no-manifest" {
			with[c.Fixture] = append(with[c.Fixture], c.ComposeName)
		}
	}
	fixtures, err := filesBelow(corpusExpectations.definition)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range fixtures {
		dir := path.Dir(name)
		if dir != "schema/accept" && dir != "valid/accept/refused" {
			continue
		}
		if dir == "schema/accept" && slices.Contains(ownContext, strings.TrimSuffix(path.Base(name), ".json")) {
			continue
		}
		want := []string{"corpus-three-services.yaml"}
		if dir == "schema/accept" && slices.Contains(apiOnly, strings.TrimSuffix(path.Base(name), ".json")) {
			want = append(want, "corpus-api-only.yaml")
		}
		if !slices.Equal(with[name], want) {
			t.Errorf("%s is judged with %q, want %q", name, with[name], want)
		}
	}
}

const (
	sampleWarning = `{"code": "area.one", "pointer": "/entries/api", "severity": "warning", "target": null}`
	sampleError   = `{"code": "area.two", "pointer": "/entries/api", "severity": "error", "target": "local"}`
	sampleRefusal = `{"code": "target.one", "pointer": "/entries/api", "severity": "error", "target": "local"}`
)

// sampleExpectation is an expectation file with one context and no refusal.
func sampleExpectation(rules string) string { return sampleRefused(rules, "") }

// sampleRefused is an expectation file with one context.
func sampleRefused(rules, refusals string) string {
	return `{"contexts": [{"compose": "c.yaml", "source": "tree", "reads": ["."], "rules": [` + rules +
		`], "rules_without_source": null, "refusals": [` + refusals + `], "refusals_without_source": null}]}`
}

func writeFile(t *testing.T, root, name, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// sampleCorpus writes a small corpus that has no problem.
func sampleCorpus(t *testing.T) (string, expectationDirs) {
	t.Helper()
	root := t.TempDir()
	for name, content := range map[string]string{
		"definition/schema/accept/a.json":          "{}",
		"definition/schema/reject/r.json":          "{}",
		"definition/valid/accept/rules/b.json":     "{}",
		"definition/valid/accept/warned/c.json":    "{}",
		"definition/valid/accept/refused/e.json":   "{}",
		"definition/valid/accept/mixed/f.json":     "{}",
		"expectations/README.md":                   "words",
		"expectations/schema/accept/a.json":        sampleExpectation(""),
		"expectations/valid/accept/rules/b.json":   sampleExpectation(sampleError),
		"expectations/valid/accept/warned/c.json":  sampleExpectation(sampleWarning),
		"expectations/valid/accept/refused/e.json": sampleRefused(sampleWarning, sampleRefusal),
		"expectations/valid/accept/mixed/f.json":   sampleRefused(sampleError, sampleRefusal),
		"compose/c.yaml":                           "services: {}\n",
		"source/tree/README":                       "no manifest\n",
	} {
		writeFile(t, root, name, content)
	}
	return root, expectationDirs{
		definition:   filepath.Join(root, "definition"),
		expectations: filepath.Join(root, "expectations"),
		compose:      filepath.Join(root, "compose"),
		source:       filepath.Join(root, "source"),
	}
}

// Each fault, alone in a sound corpus, gives one problem, of its own kind.
func TestExpectationControls(t *testing.T) {
	const b = "expectations/valid/accept/rules/b.json"
	sound := sampleExpectation(sampleError)
	change := func(old, new string) func(*testing.T, string) {
		return func(t *testing.T, root string) {
			if !strings.Contains(sound, old) {
				t.Fatalf("the sample does not hold %q", old)
			}
			writeFile(t, root, b, strings.Replace(sound, old, new, 1))
		}
	}
	write := func(name, content string) func(*testing.T, string) {
		return func(t *testing.T, root string) { writeFile(t, root, "expectations/"+name, content) }
	}
	const (
		clean   = "schema/accept/a.json"
		ruled   = "valid/accept/rules/b.json"
		warned  = "valid/accept/warned/c.json"
		refused = "valid/accept/refused/e.json"
		mixed   = "valid/accept/mixed/f.json"
	)
	apart := strings.TrimSuffix(sampleRefused(sampleError, ""), `]}`) + `, ` +
		strings.TrimPrefix(strings.Replace(sampleRefused("", sampleRefusal), `"source": "tree"`, `"source": null`, 1), `{"contexts": [`)
	apart = strings.Replace(apart, `"source": null, "reads": ["."]`, `"source": null, "reads": []`, 1)
	for _, tc := range []struct {
		name  string
		fault func(t *testing.T, root string)
		want  []string // parts of the one problem
	}{
		{"a refusal of a clean fixture", write(clean, sampleRefused("", sampleRefusal)), []string{"a.json: verdict: "}},
		{"a refusal of a ruled fixture", write(ruled, sampleRefused(sampleError, sampleRefusal)), []string{"b.json: verdict: "}},
		{"a refusal of a warned fixture", write(warned, sampleRefused(sampleWarning, sampleRefusal)), []string{"c.json: verdict: "}},
		{"a refused fixture with no refusal", write(refused, sampleExpectation(sampleWarning)), []string{"e.json: verdict: "}},
		{"a refused fixture with an error of the rules", write(refused, sampleRefused(sampleError, sampleRefusal)), []string{"e.json: verdict: "}},
		{"a mixed fixture with no refusal", write(mixed, sampleExpectation(sampleError)), []string{"f.json: verdict: "}},
		{"a mixed fixture with no error of the rules", write(mixed, sampleRefused(sampleWarning, sampleRefusal)), []string{"f.json: verdict: "}},
		{"a mixed fixture whose two are in different contexts", write(mixed, apart), []string{"f.json: verdict: "}},
		{"a refusal among the rules", write(ruled, sampleExpectation(sampleError+", "+sampleRefusal)), []string{"b.json: area: context 0: rules: target.one: "}},
		{"a rule finding among the refusals", write(mixed, sampleRefused(sampleError, sampleError)), []string{"f.json: area: context 0: refusals: area.two: "}},
		{"a rule finding among the refusals without a source", change(`"refusals_without_source": null`, `"refusals_without_source": [`+sampleError+`]`),
			[]string{"b.json: area: ", "area.two"}},
		{"the refusals not yet judged", change(`"refusals": []`, `"refusals": "not yet judged"`), []string{"b.json: unreadable: ", "refusals: ", "is not a list"}},
		{"missing list of refusals without a source", change(`, "refusals_without_source": null`, ``), []string{"unreadable: ", `"refusals_without_source" is missing`}},
		{"refusals without a source that do not differ", change(`"refusals_without_source": null`, `"refusals_without_source": []`),
			[]string{"unreadable: ", "only where it differs"}},
		{"missing", func(t *testing.T, root string) {
			if err := os.Remove(filepath.Join(root, filepath.FromSlash(b))); err != nil {
				t.Fatal(err)
			}
		}, []string{"valid/accept/rules/b.json: missing: "}},
		{"orphaned", func(t *testing.T, root string) {
			writeFile(t, root, "expectations/valid/accept/rules/z.json", sound)
		}, []string{"valid/accept/rules/z.json: orphaned: "}},
		{"for a rejected file", func(t *testing.T, root string) {
			writeFile(t, root, "expectations/schema/reject/r.json", sound)
		}, []string{"schema/reject/r.json: orphaned: "}},
		{"repeated by a second extension", func(t *testing.T, root string) {
			writeFile(t, root, "expectations/valid/accept/rules/b.other.json", sound)
		}, []string{": repeated: ", "b.other.json", "b.json"}},
		{"repeated by another file type", func(t *testing.T, root string) {
			writeFile(t, root, b+".bak", sound)
		}, []string{": repeated: ", "b.json.bak"}},
		{"unreadable", func(t *testing.T, root string) {
			writeFile(t, root, b, sound[:len(sound)/2])
		}, []string{"b.json: unreadable: not one JSON value"}},
		{"text after the value", change(`}]}`, `}]} {}`), []string{"unreadable: not one JSON value"}},
		{"unknown member", change(`"reads"`, `"extra": 1, "reads"`), []string{"unreadable: ", `"extra" is unknown or repeated`}},
		{"repeated member", change(`"reads"`, `"source": "tree", "reads"`), []string{"unreadable: ", `"source" is unknown or repeated`}},
		{"missing member", change(`"reads": ["."], `, ``), []string{"unreadable: ", `"reads" is missing`}},
		{"missing target", change(`, "target": "local"`, ``), []string{"unreadable: ", `"target" is missing`}},
		{"wrong type", change(`["."]`, `"."`), []string{"unreadable: ", "is not a list"}},
		{"null list", change(`["."]`, `null`), []string{"unreadable: ", "is not a list"}},
		{"unknown severity", change(`"error"`, `"note"`), []string{"unreadable: ", "severity"}},
		{"nil-source list that does not differ", change(`"rules_without_source": null`, `"rules_without_source": [`+sampleError+`]`),
			[]string{"unreadable: ", "only where it differs"}},
		{"no such compose file", change(`c.yaml`, `d.yaml`), []string{`context: no compose file "d.yaml"`}},
		{"no such source tree", change(`"tree"`, `"bush"`), []string{`context: no source tree "bush"`}},
		{"against its folder", change(`"error"`, `"warning"`), []string{"b.json: verdict: "}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, dirs := sampleCorpus(t)
			if _, problems := expectedCases(dirs); len(problems) != 0 {
				t.Fatalf("the sample is not sound: %q", problems)
			}
			tc.fault(t, root)
			_, problems := expectedCases(dirs)
			if len(problems) != 1 {
				t.Fatalf("want one problem, got %q", problems)
			}
			for _, part := range tc.want {
				if !strings.Contains(problems[0], part) {
					t.Errorf("the problem %q does not say %q", problems[0], part)
				}
			}
		})
	}
}

// failures counts what compareFindings reports.
type failures int

func (f *failures) Helper()               {}
func (f *failures) Errorf(string, ...any) { *f++ }

// Two exchanged files leave every fixture paired, so what shows the exchange is
// that the findings of neither fixture compare any more.
func TestExchangedExpectations(t *testing.T) {
	const c, d = "valid/accept/warned/c.json", "valid/accept/warned/d.json"
	root, dirs := sampleCorpus(t)
	first := sampleExpectation(sampleWarning)
	second := sampleExpectation(strings.Replace(sampleWarning, "area.one", "area.three", 1))
	found := func(atC, atD string) map[string][]expectedFinding {
		writeFile(t, root, "expectations/"+c, atC)
		writeFile(t, root, "expectations/"+d, atD)
		cases, problems := expectedCases(dirs)
		if len(problems) != 0 {
			t.Fatalf("want no problem, got %q", problems)
		}
		m := map[string][]expectedFinding{}
		for _, run := range cases {
			if run.Source != nil {
				m[run.Fixture] = run.Findings
			}
		}
		return m
	}
	writeFile(t, root, "definition/"+d, "{}")
	// What the rules would give is what was expected before the exchange.
	got := found(first, second)
	exchanged := found(second, first)
	for _, name := range []string{c, d} {
		var count failures
		compareFindings(&count, exchanged[name], got[name])
		if count != 1 {
			t.Errorf("%s: %d failures after the exchange, want 1", name, count)
		}
	}
}

func TestCompareFindings(t *testing.T) {
	a := expectedFinding{Code: "area.one", Pointer: "/a", Severity: "error"}
	b := expectedFinding{Code: "area.two", Pointer: "/b", Severity: "warning", Target: "local"}
	want := []expectedFinding{a, b}
	for _, tc := range []struct {
		name string
		got  []expectedFinding
		fail failures
	}{
		{"the same", []expectedFinding{a, b}, 0},
		{"one more", []expectedFinding{a, b, {Code: "area.three"}}, 1},
		{"one fewer", []expectedFinding{a}, 1},
		{"one repeated", []expectedFinding{a, b, b}, 1},
		{"one for another", []expectedFinding{a, a}, 1},
		{"another order", []expectedFinding{b, a}, 1},
		{"another target", []expectedFinding{a, {Code: b.Code, Pointer: b.Pointer, Severity: b.Severity}}, 1},
	} {
		var count failures
		compareFindings(&count, want, tc.got)
		if count != tc.fail {
			t.Errorf("%s: %d failures, want %d", tc.name, count, tc.fail)
		}
	}
}

// codePair names, for one code, the fixtures that raise it and the controls
// beside them that do not, by their paths below testdata/definition without the
// ".json". except says in plain words what no file can show and why; a row with
// no fixtures must have it.
type codePair struct {
	raises, controls []string
	except           string
}

const (
	clean  = "schema/accept/"
	ruled  = "valid/accept/rules/"
	warned = "valid/accept/warned/"
)

var codePairs = map[diag.Code]codePair{
	diag.DefinitionDuplicateID:          {raises: []string{ruled + "duplicate-id-resource-and-entry", ruled + "duplicate-id-secret-and-entry", ruled + "duplicate-id-secret-and-resource"}, controls: []string{clean + "ids-distinct"}},
	diag.DefinitionUnknownReference:     {raises: []string{ruled + "unknown-reference-uses", ruled + "unknown-reference-queue-from", ruled + "unknown-reference-provider", ruled + "unknown-reference-caller", ruled + "unknown-reference-target-entry", ruled + "unknown-reference-target-seam", ruled + "unknown-reference-target-composition"}, controls: []string{clean + "references-resolved"}},
	diag.DefinitionAccessNotAllowed:     {raises: []string{ruled + "access-not-allowed-database", ruled + "access-not-allowed-queue"}, controls: []string{clean + "access-allowed"}},
	diag.DefinitionNotAQueue:            {raises: []string{ruled + "not-a-queue"}, controls: []string{clean + "trigger-queue"}},
	diag.DefinitionCronSchedule:         {raises: []string{ruled + "cron-schedule-no-such-day", ruled + "cron-schedule-two-day-fields-step", ruled + "cron-schedule-macro", ruled + "cron-schedule-six-fields"}, controls: []string{clean + "cron-schedule-and-zone-accepted"}},
	diag.DefinitionCronTimezone:         {raises: []string{ruled + "cron-timezone-letter-case", ruled + "cron-timezone-z"}, controls: []string{clean + "cron-schedule-and-zone-accepted"}},
	diag.DefinitionPlacementNotLegal:    {raises: []string{ruled + "placement-not-legal-function"}, controls: []string{clean + "seam-function-stage"}},
	diag.DefinitionTargetRequired:       {except: "it can only come from a call that names no target, so no file has it"},
	diag.DefinitionUnknownTarget:        {raises: []string{ruled + "unknown-default-target"}, controls: []string{clean + "default-target"}},
	diag.DefinitionProviderRequired:     {raises: []string{ruled + "provider-required"}, controls: []string{clean + "seam-provider"}},
	diag.DefinitionCallerOutsideCodeSet: {raises: []string{ruled + "caller-outside-code-set-sibling-path", ruled + "caller-outside-code-set-absent-path", ruled + "caller-outside-code-set-parent-path", ruled + "caller-outside-code-set-callers-omitted"}, controls: []string{clean + "code-set-spellings", clean + "code-set-parent-spellings"}},
	diag.DefinitionInterfaceRequired:    {raises: []string{ruled + "interface-required-caller-without-sdk"}, controls: []string{clean + "caller-in-the-code-set-with-an-sdk"}},
	diag.DefinitionVariantNotLegal:      {raises: []string{ruled + "variant-not-legal-resource", ruled + "variant-not-legal-managed-override"}, controls: []string{clean + "resource-queue-rabbitmq", clean + "override-mode-and-variant"}},
	diag.DefinitionKeyNotForType:        {raises: []string{ruled + "key-not-for-type"}, controls: []string{clean + "resource-database"}},
	diag.DefinitionPassthroughInvalid:   {raises: []string{ruled + "passthrough-invalid-nothing-managed", ruled + "passthrough-invalid-aws"}, controls: []string{clean + "creds-passthrough"}},
	diag.DefinitionRegionRequired:       {raises: []string{ruled + "region-required-aws", ruled + "region-required-backend"}, controls: []string{clean + "target-region"}},
	diag.DefinitionLanguageRequired:     {raises: []string{ruled + "language-required-no-manifest", ruled + "language-required-manifest-is-a-directory", ruled + "language-required-no-path"}, controls: []string{clean + "language-stated-beside-no-manifest"}},
	diag.DefinitionDuplicateItem:        {raises: []string{ruled + "duplicate-item-uses", ruled + "duplicate-item-callers"}, controls: []string{clean + "uses-ids", clean + "seam-callers"}},
	diag.DefinitionLanguageNoSDK:        {raises: []string{warned + "language-no-sdk-provider"}, controls: []string{clean + "language-without-sdk-and-no-wagon"}},
	diag.DefinitionDuplicateTrigger:     {raises: []string{ruled + "duplicate-trigger-http", ruled + "duplicate-trigger-queue"}, controls: []string{clean + "triggers-of-two-queues"}},
	diag.DefinitionKeyWithoutEffect: {
		raises:   []string{ruled + "key-without-effect-secret-id", ruled + "key-without-effect-function-stage"},
		controls: []string{clean + "secret-defaults", clean + "seam-function-stage"},
		except:   "a singleton stated false on an entry that uses a volume has no file: it needs a volume, which belongs to a folder that is not used yet",
	},
	diag.DefinitionNameCollision: {raises: []string{ruled + "name-collision-compose-service", ruled + "name-collision-local-engine", ruled + "name-collision-peer-of-no-caller", ruled + "name-collision-two-peers"}, controls: []string{clean + "peer-beside-local-engine", clean + "engine-declared-by-the-compose-file", clean + "function-beside-a-compose-service"}},
	diag.DefinitionFindingsCut:   {raises: []string{warned + "findings-cut-warnings", ruled + "findings-cut-error-after-warnings"}, controls: []string{warned + "language-no-sdk-provider"}},

	diag.SourcePathMissing:       {raises: []string{ruled + "path-missing"}, controls: []string{clean + "entry-path"}},
	diag.SourcePathUnreadable:    {raises: []string{ruled + "path-unreadable"}, controls: []string{clean + "entry-path"}},
	diag.SourceLanguageConflict:  {raises: []string{ruled + "language-conflict"}, controls: []string{clean + "language-agrees", clean + "language-java-beside-package-json"}},
	diag.SourceLanguageAmbiguous: {raises: []string{ruled + "language-ambiguous", ruled + "language-ambiguous-wagon-apart"}, controls: []string{clean + "language-settled-among-two-manifests", clean + "language-java-beside-two-manifests"}},

	diag.ComposeRequired:       {raises: []string{ruled + "compose-required"}, controls: []string{clean + "smallest"}},
	diag.ComposeSyntax:         {raises: []string{ruled + "compose-syntax-malformed", ruled + "compose-syntax-empty", ruled + "compose-syntax-two-counts"}, controls: []string{clean + "smallest"}},
	diag.ComposeServiceMissing: {raises: []string{ruled + "service-missing", ruled + "service-missing-singleton", ruled + "service-missing-include-empty", ruled + "service-missing-peer-of-no-caller", ruled + "service-missing-peer-callers-left-off"}, controls: []string{clean + "target-entries", clean + "peer-of-no-caller"}},
	diag.ComposePort:           {raises: []string{ruled + "port-not-among", ruled + "port-none-to-take", ruled + "port-several", ruled + "port-several-beside-a-variable"}, controls: []string{clean + "port-one-of-several"}},
	diag.ComposeReplicas:       {raises: []string{ruled + "replicas-singleton-two", ruled + "replicas-singleton-variable", ruled + "replicas-singleton-global", ruled + "replicas-singleton-extended", ruled + "replicas-singleton-possibly-included"}, controls: []string{clean + "singletons-shown-to-run-once", clean + "ordinary-entries-with-unsettled-counts", clean + "singleton-provider-left-off"}},
	diag.ComposeUndecided:      {raises: []string{warned + "undecided-port", warned + "undecided-service-possibly-included", warned + "undecided-peer-name"}, controls: []string{clean + "entry-in-a-file-with-include"}},

	diag.SettingsCollision: {
		raises:   []string{ruled + "settings-collision-secret-and-queue", ruled + "settings-collision-two-queues", ruled + "settings-collision-region", ruled + "settings-collision-reserved-name", ruled + "settings-collision-two-wagons", ruled + "settings-collision-local-buckets"},
		controls: []string{clean + "settings-secret-beside-queue", clean + "settings-one-name-for-each-entry", clean + "settings-one-region-of-two-buckets", clean + "settings-names-near-reserved-ones", clean + "wagons-with-the-same-words-apart", clean + "buckets-alike-one-managed"},
	},
	diag.SettingsUnknownDetail: {raises: []string{ruled + "settings-unknown-detail"}, controls: []string{clean + "settings-detail-not-delivered", clean + "resource-settings"}},
}

// ruleCodes returns the codes that need a row: those of the areas source, compose
// and settings, and the rule codes of definition, which the catalog lists together.
func ruleCodes(t *testing.T) []diag.Code {
	t.Helper()
	var codes []diag.Code
	rules := false
	for _, c := range diag.Codes() {
		if c == diag.DefinitionDuplicateID {
			rules = true
		}
		if !c.Reserved() && (rules && c.Area() == "definition" || c.Area() == "source" || c.Area() == "compose" || c.Area() == "settings") {
			codes = append(codes, c)
		}
		if c == diag.DefinitionFindingsCut {
			rules = false
		}
	}
	if len(codes) == 0 {
		t.Fatal("the catalog holds no rule code")
	}
	return codes
}

// checkCodePairs returns what is wrong with a table of pairs for the codes.
func checkCodePairs(codes []diag.Code, pairs map[diag.Code]codePair, dirs expectationDirs) []string {
	var problems []string
	problemf := func(code diag.Code, format string, args ...any) {
		problems = append(problems, code.String()+": "+fmt.Sprintf(format, args...))
	}
	// holds says whether the expectation of a fixture names the code.
	holds := func(code diag.Code, fixture string) (bool, error) {
		name := filepath.FromSlash(fixture + ".json")
		if _, err := os.Stat(filepath.Join(dirs.definition, name)); err != nil {
			return false, err
		}
		raw, err := os.ReadFile(filepath.Join(dirs.expectations, name))
		if err != nil {
			return false, err
		}
		contexts, err := readContexts(raw)
		for _, c := range contexts {
			for _, f := range slices.Concat(c.rules, c.withoutSource) {
				if f.Code == code.String() {
					return true, nil
				}
			}
		}
		return false, err
	}
	for _, code := range codes {
		pair, ok := pairs[code]
		if !ok {
			problemf(code, "the code has no row")
			continue
		}
		if (len(pair.raises) == 0 || len(pair.controls) == 0) && (len(pair.raises)+len(pair.controls) > 0 || pair.except == "") {
			problemf(code, "a row names a raising fixture and a control, or says why there is neither")
		}
		for _, fixture := range pair.raises {
			if found, err := holds(code, fixture); err != nil {
				problemf(code, "%v", err)
			} else if !found {
				problemf(code, "the raising fixture %s does not expect it", fixture)
			}
		}
		for _, fixture := range pair.controls {
			if found, err := holds(code, fixture); err != nil {
				problemf(code, "%v", err)
			} else if found {
				problemf(code, "the control %s expects it", fixture)
			}
		}
	}
	for code := range pairs {
		if !slices.Contains(codes, code) {
			problemf(code, "a row for a code that needs none")
		}
	}
	return problems
}

// Every rule code has a fixture that raises it and one beside it that does not.
func TestEveryCodeHasItsPair(t *testing.T) {
	for _, p := range checkCodePairs(ruleCodes(t), codePairs, corpusExpectations) {
		t.Error(p)
	}
}

func TestEveryCodeHasItsPairControls(t *testing.T) {
	code := diag.DefinitionNotAQueue
	raising, control := codePairs[code].raises[0], codePairs[code].controls[0]
	for _, tc := range []struct {
		name   string
		change func(map[diag.Code]codePair)
		want   []string
	}{
		{"a code left out", func(m map[diag.Code]codePair) { delete(m, code) },
			[]string{"definition.not-a-queue: the code has no row"}},
		{"raising and control swapped", func(m map[diag.Code]codePair) {
			m[code] = codePair{raises: []string{control}, controls: []string{raising}}
		}, []string{
			"definition.not-a-queue: the raising fixture " + control + " does not expect it",
			"definition.not-a-queue: the control " + raising + " expects it",
		}},
		{"a fixture that does not exist", func(m map[diag.Code]codePair) {
			m[code] = codePair{raises: []string{raising}, controls: []string{clean + "no-such-file"}}
		}, []string{"no-such-file.json"}},
		{"neither fixtures nor a reason", func(m map[diag.Code]codePair) { m[code] = codePair{} },
			[]string{"says why there is neither"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pairs := maps.Clone(codePairs)
			tc.change(pairs)
			got := checkCodePairs(ruleCodes(t), pairs, corpusExpectations)
			if !slices.EqualFunc(got, tc.want, strings.Contains) {
				t.Errorf("problems %q, want %q", got, tc.want)
			}
		})
	}
}
