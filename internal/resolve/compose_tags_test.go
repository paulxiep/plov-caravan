package resolve

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/paulxiep/caravan/internal/composefile"
)

// onceForReasons are entries that may run once only, by what says so.
var onceForReasons = map[string]string{
	"stated":   "entries: {a: {singleton: true}}\n",
	"a volume": "entries: {a: {uses: [v]}}\nresources: {v: {type: volume, size_gib: 1}}\n",
}

// refusedBeside is what else is refused of each of them.
var refusedBeside = map[string][]string{"a volume": {"target.volume /resources/v/type@local"}}

// The tags and the merge keys of a compose file never hide that a singleton runs more than
// once. Docker Compose runs three replicas of each service here but the last two, which
// have a tag it does not apply.
func TestTagsHideNoReplicas(t *testing.T) {
	const three, sealed = "compose.replicas", "compose.syntax"
	for text, code := range map[string]string{
		"x-d: &d {scale: 3}\nservices: {a: {image: x, <<: *d , scale: !reset 1}}\n":                             three,
		"x-d: &d {scale: 3}\nservices: {a: {image: x, scale: !reset 1, <<: *d }}\n":                             three,
		"services: {a: {image: x, <<: {scale: 3}, scale: !reset 1}}\n":                                          three,
		"x-n: &n !reset 1\nx-d: &d {scale: 3}\nservices: {a: {image: x, <<: *d , scale: *n }}\n":                three,
		"x-d: &d {scale: !reset 1}\nx-e: &e {scale: 3}\nservices: {a: {image: x, <<: [*d , *e ]}}\n":            three,
		"x-d: &d {replicas: 3}\nservices: {a: {image: x, deploy: {<<: *d , replicas: !reset 1}}}\n":             three,
		"x-d: &d {deploy: {replicas: 3}}\nservices: {a: {image: x, deploy: !reset {replicas: 1}, <<: *d }}\n":   three,
		"x-s: &s {a: {image: x, scale: 3}}\nservices: {<<: *s , a: !reset {image: x}}\n":                        three,
		"services: {a: {image: x, deploy: !override {replicas: !reset 3}}}\n":                                   sealed,
		"x-o: &o !override {replicas: !reset 3}\nservices: {a: {image: x, deploy: *o }}\n":                      sealed,
		"services: {a: !override {image: x, scale: !reset 3}}\n":                                                sealed,
		"services: {a: !override {image: x, scale: !override 1}}\n":                                             sealed,
		"x-d: &d {scale: 3}\nservices: {a: !override {image: x, <<: {scale: !reset 1}, deploy: {replicas: 1}}}": sealed,
	} {
		for why, entries := range onceForReasons {
			in := inputCase{compose: text}
			r := whatElse(t, Check(loaded(t, head+entries+local), in.inputs(), EveryTarget()), refusedBeside[why]...)
			if len(r.Findings) != 1 || r.Findings[0].Code.String() != code {
				t.Errorf("%s, %s%s", why, text, r.Diagnostics.Text())
			}
			file, _, _ := composefile.Read("", []byte(text))
			if (file == nil) != (code == sealed) {
				t.Errorf("%sa file %t", text, file != nil)
			} else if file != nil {
				a, _ := file.Service("a")
				if got := a.Replicas(); got.State != composefile.ReplicasOther || got.Count != 3 {
					t.Errorf("%sreplicas %+v", text, got)
				}
			}
		}
	}
}

// A number under deploy.replicas beside a scale that is a variable is not the count, since
// Docker Compose takes the scale: of the first two files here it runs one replica and four.
// The singleton has its finding, and the finding names no number of replicas.
func TestNoCountBesideAScaleThatIsAVariable(t *testing.T) {
	for _, text := range []string{
		"services: {a: {image: x, profiles: [p], scale: '${N:-1}', deploy: {mode: replicated, replicas: 3}}}\n",
		"services: {a: {image: x, profiles: [p], scale: '${N:-4}', deploy: {mode: replicated, replicas: 3}}}\n",
		"services: {a: {image: x, scale: '${N}', deploy: {replicas: 3}}}\n",
	} {
		for why, entries := range onceForReasons {
			r := whatElse(t, Check(loaded(t, head+entries+local), inputCase{compose: text}.inputs(), EveryTarget()), refusedBeside[why]...)
			if len(r.Findings) != 1 || r.Findings[0].Code.String() != "compose.replicas" || strings.Contains(r.Diagnostics.Text(), "runs 3") {
				t.Errorf("%s, %s%s", why, text, r.Diagnostics.Text())
			}
		}
	}
	// The controls: a number that is the count is named.
	for _, text := range []string{
		"services: {a: {image: x, scale: 3, deploy: {replicas: '${N}'}}}\n",
		"services: {a: {image: x, deploy: {replicas: 3}}}\n",
	} {
		for why, entries := range onceForReasons {
			r := whatElse(t, Check(loaded(t, head+entries+local), inputCase{compose: text}.inputs(), EveryTarget()), refusedBeside[why]...)
			if len(r.Findings) != 1 || !strings.Contains(r.Diagnostics.Text(), "runs 3 replicas") {
				t.Errorf("%s, %s%s", why, text, r.Diagnostics.Text())
			}
		}
	}
}

// What the tags leave at one replica, or at none stated, has no finding.
func TestTagsThatLeaveOneReplica(t *testing.T) {
	for _, text := range []string{
		"services: {a: {image: x, expose: [80], scale: !reset 3}}\n",
		"services: {a: {image: x, expose: [80], deploy: !override {replicas: 1}}}\n",
		"services: {a: {image: x, expose: [80], deploy: {replicas: !override 1}}}\n",
		"x-d: &d {scale: 3}\nservices: {a: {image: x, expose: [80], <<: *d , scale: 1}}\n",
		"x-d: &d {scale: !reset 3}\nservices: {a: {image: x, expose: [80], <<: *d }}\n",
		"services: {a: {image: x, expose: [!reset 90, 80]}}\n",
		// What a merge key brings in beside the tag is stated by the service itself.
		"services: {base: {image: x, scale: 2}, a: {extends: base, expose: [80], <<: {scale: 1}, scale: !reset 5, deploy: {mode: replicated, replicas: 1}}}\n",
	} {
		for why, entries := range onceForReasons {
			// The port is stated, so that extends leaves nothing open about it.
			entries = strings.Replace(entries, "a: {", "a: {triggers: [{http: {port: 80}}], ", 1)
			r := whatElse(t, Check(loaded(t, head+entries+local), inputCase{compose: text}.inputs(), EveryTarget()), refusedBeside[why]...)
			if len(r.Findings) != 0 {
				t.Errorf("%s, %s%s", why, text, r.Diagnostics.Text())
			}
		}
	}
}

// recorded is a compose file with what Docker Compose made of it.
type recorded struct {
	text     string // the file that was given, and the one that Caravan is given
	included string // one that the first includes, or empty
	refused  bool
	project  string
}

// recordedFiles reads ../composefile/testdata/resolved.txt, whose header tells its form.
func recordedFiles(t *testing.T) map[string]recorded {
	t.Helper()
	data, err := os.ReadFile("../composefile/testdata/resolved.txt")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]recorded{}
	for _, part := range strings.Split(string(data), "\n=== ")[1:] {
		name, rest, _ := strings.Cut(part, "\n")
		name, _, _ = strings.Cut(name, " :: ") // the service that was asked for is a
		text, result, ok := strings.Cut(rest, "\n--- ")
		if !ok {
			t.Fatalf("%s has no result", name)
		}
		kind, project, _ := strings.Cut(result, "\n")
		text, included, _ := strings.Cut(text+"\n", "+++ o.yaml\n")
		out[name] = recorded{text, included, kind == "refused", project}
	}
	if len(out) < 283 {
		t.Fatalf("only %d files", len(out))
	}
	return out
}

// replicasOf returns how many replicas of the service a a project states. Without a number
// it is one.
func replicasOf(t *testing.T, project string) int {
	t.Helper()
	var read struct {
		Services map[string]struct {
			Scale  *json.Number
			Deploy struct{ Replicas *json.Number }
		}
	}
	if err := json.Unmarshal([]byte(project), &read); err != nil {
		t.Fatal(err)
	}
	a := read.Services["a"]
	for _, count := range []*json.Number{a.Scale, a.Deploy.Replicas} {
		if count == nil {
			continue
		}
		n, err := count.Int64()
		if err != nil {
			t.Fatal(err)
		}
		return int(n)
	}
	return 1
}

// What a hint says to do where a service has another source leaves a file that Docker
// Compose has read, with one replica or with none where none was stated.
func TestRemediesBesideAnotherSourceAsDockerComposeReads(t *testing.T) {
	files := recordedFiles(t)
	tree := func(text string) any {
		var read any
		if err := yaml.Unmarshal([]byte(text), &read); err != nil {
			t.Fatal(err)
		}
		return read
	}
	d := loaded(t, head+"entries: {a: {singleton: true}}\n"+local)
	for start, want := range map[string]string{
		"extends.scale.start":                "extends.scale.both-counts",
		"extends.scale.scale-alone":          "extends.scale.both-counts",
		"extends.replicas.start":             "extends.replicas.both-counts",
		"extends.replicas.scale-alone":       "extends.replicas.both-counts",
		"extends.global.start":               "extends.global.both-counts",
		"extends.zero.scale-alone":           "extends.zero.both-counts",
		"extends.zero.against-replicas":      "extends.zero.against-replicas-both-counts",
		"extends.override.deploy":            "extends.override.deploy-both-counts",
		"include.count.one-stated":           "include.count.all-stated",
		"include.absent.start":               "include.absent.all-stated",
		"include.absent.scale-alone":         "include.absent.all-stated",
		"profile.extends.one-count":          "profile.extends.all-stated",
		"include.count.scale-in-included":    "include.count.scale-in-included-all-stated",
		"include.count.replicas-in-included": "include.count.replicas-in-included-all-stated",
		"profile.include.one-count":          "profile.include.all-stated",
		"profile.extends.zero":               "profile.extends.zero-all-stated",
		"profile.extends.base-profile":       "profile.extends.base-profile-all-stated",
	} {
		in, result := inputCase{compose: files[start].text}, files[want]
		if in.compose == "" || result.text == "" || result.refused || replicasOf(t, result.project) > 1 || files[start].included != result.included {
			t.Fatalf("%s to %s: not in the file, or no result to reach", start, want)
		}
		found := Check(d, in.inputs(), EveryTarget()).Findings
		if len(found) != 1 || found[0].remedy == nil {
			t.Errorf("%s: %v", start, told(found))
			continue
		}
		// The recorded files leave out all else that an author would write of a service.
		remedy := slices.Clone(found[0].remedy)
		for i, e := range remedy {
			if e.Choose {
				remedy[i] = e.With(map[string]any{})
			}
		}
		next, err := edited(in.compose, remedy)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(tree(next), tree(result.text)) {
			t.Errorf("%s: %s\nmakes %s\nand not %s", start, found[0].Diagnostic.Hint, next, result.text)
		}
		if after := Check(d, inputCase{compose: next}.inputs(), EveryTarget()).Findings; len(after) != 0 {
			t.Errorf("%s: after the change %v", start, told(after))
		}
	}
	// The controls: one count, where the other count comes from another source.
	for _, name := range []string{"extends.scale.deploy-alone", "include.count.one-stated", "include.absent.scale-alone"} {
		if !files[name].refused {
			t.Errorf("%s: Docker Compose reads two counts that differ", name)
		}
	}
}

// The replay of these tests takes the tags and the merge keys as Docker Compose does. It
// does not go into a part with !override that has a tag inside, nor give a variable a value,
// nor follow extends or include.
func TestPlainlyAsDockerCompose(t *testing.T) {
	compared := 0
	for name, file := range recordedFiles(t) {
		if file.refused || strings.Contains(file.text, "${") || strings.Contains(file.text, "extends") || strings.Contains(file.text, "include") || strings.HasPrefix(name, "twice.") || strings.Contains(name, ".sealed.") && !strings.Contains(name, ".plain.") {
			continue
		}
		plain, err := plainly(file.text)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		compared++
		if got, want := replicasOf(t, plain), replicasOf(t, file.project); got != want {
			t.Errorf("%s: %d replicas, and Docker Compose has %d\n%s", name, got, want, file.text)
		}
		// The text of a list differs in its quotes alone.
		ports := func(text string) []string {
			var read struct {
				Services map[string]struct{ Expose []any }
			}
			if err := json.Unmarshal([]byte(text), &read); err != nil {
				t.Fatal(err)
			}
			a, there := read.Services["a"]
			out := []string{"there"}
			if !there {
				out = nil
			}
			for _, p := range a.Expose {
				out = append(out, fmt.Sprint(p))
			}
			return out
		}
		if got, want := ports(plain), ports(file.project); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: ports %v, and Docker Compose has %v", name, got, want)
		}
	}
	if compared < 130 {
		t.Errorf("only %d files were compared", compared)
	}
}

// What a service extends and what a file includes never hide that a singleton runs more
// than once. Docker Compose has read each of these files, and the service has a scale of 3,
// which the file does not show.
func TestAnotherSourceHidesNoReplicas(t *testing.T) {
	files := recordedFiles(t)
	for name, reason := range map[string]composefile.Reason{
		"include.count.scale-in-included":    composefile.ReasonInclude,
		"include.count.replicas-in-included": composefile.ReasonInclude,
		"profile.include.one-count":          composefile.ReasonInclude,
		"profile.extends.one-count":          composefile.ReasonExtends,
		"profile.extends.zero":               composefile.ReasonExtends,
		"profile.extends.base-profile":       composefile.ReasonExtends,
		"override.scalar.extends-null":       composefile.ReasonExtends,
		"override.scalar.extends-null-alias": composefile.ReasonExtends,
	} {
		file := files[name]
		if file.text == "" || file.refused || replicasOf(t, file.project) != 3 {
			t.Fatalf("%s: not in the file, or not three replicas", name)
		}
		for why, entries := range onceForReasons {
			in := inputCase{compose: file.text}
			d := loaded(t, head+entries+local)
			found := whatElse(t, Check(d, in.inputs(), EveryTarget()), refusedBeside[why]...).Findings
			if len(found) != 1 || found[0].Code.String() != "compose.replicas" || !strings.HasSuffix(found[0].Diagnostic.Message, reasons[reason]) {
				t.Errorf("%s, %s: %v\n%s", why, name, told(found), file.text)
				continue
			}
			if brought, err := remedied(d, in, found[0]); err != nil || len(brought) > 0 {
				t.Errorf("%s, %s: %s: %v %v", why, name, found[0].Diagnostic.Hint, err, told(brought))
			}
		}
	}
}

// A service that states the mode and both counts itself runs once whatever else there is,
// and one count is enough where there is no other source.
func TestAnotherSourceBesideAllThree(t *testing.T) {
	files := recordedFiles(t)
	for _, name := range []string{
		"include.count.all-stated", "include.count.all-stated-over-global", "include.absent.all-stated",
		"profile.extends.all-stated", "extends.scale.both-counts", "profile.plain.one-count",
	} {
		file := files[name]
		if file.text == "" || file.refused || replicasOf(t, file.project) != 1 {
			t.Fatalf("%s: not in the file, or not one replica", name)
		}
		for why, entries := range onceForReasons {
			if r := whatElse(t, Check(loaded(t, head+entries+local), inputCase{compose: file.text}.inputs(), EveryTarget()), refusedBeside[why]...); len(r.Findings) != 0 {
				t.Errorf("%s, %s: %s\n%s", why, name, r.Diagnostics.Text(), file.text)
			}
		}
	}
}

// Nor do they hide a container port, so which one a trigger means is open, and so is
// whether the service has another that the trigger states.
func TestAnotherSourceHidesNoPorts(t *testing.T) {
	files := recordedFiles(t)
	const included = "the file includes another, which could give the service more ports"
	const extended = `the service has "extends", which can bring in more ports`
	null := "services: {\"null\": {image: x, expose: [81]}, a: {image: x, expose: [80], extends: !override null}}\n"
	for _, c := range []struct{ compose, why string }{
		{files["include.ports.other-file"].text, included},
		{files["include.count.scale-in-included"].text, included},
		{null, extended},
	} {
		for http, pointer := range map[string]string{"{}": "", "{port: 81}": "/port", "{port: 80}": "none"} {
			r := Check(loaded(t, head+"entries: {a: {triggers: [{http: "+http+"}]}}\n"+local), inputCase{compose: c.compose}.inputs(), EveryTarget())
			if pointer == "none" {
				same(t, told(r.Findings), nil)
				continue
			}
			same(t, told(r.Findings), []string{"compose.undecided /entries/a/triggers/0/http" + pointer + "@local"})
			if !strings.Contains(r.Diagnostics.Text(), c.why) {
				t.Errorf("%s%s\nwant %s", c.compose, r.Diagnostics.Text(), c.why)
			}
		}
	}
}
