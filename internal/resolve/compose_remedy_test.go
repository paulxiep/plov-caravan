package resolve

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/paulxiep/caravan/definition"
	"github.com/paulxiep/caravan/internal/composefile"
	"github.com/paulxiep/caravan/internal/display"
	"github.com/paulxiep/caravan/internal/edit"
	"github.com/paulxiep/caravan/internal/load"
)

// edited makes edits in the text of a compose file as an author does: what they do not
// name stays as it is written, and a value that is replaced keeps its tag. Where the
// author chooses, a service gets an image, and a list of ports 80.
func edited(text string, edits []edit.Edit) (string, error) {
	var document yaml.Node
	if err := yaml.Unmarshal([]byte(text), &document); err != nil {
		return "", err
	}
	root := document.Content[0]
	for _, e := range edits {
		switch {
		case !e.Choose:
		case e.Action == edit.Add:
			e = e.With(json.Number("80"))
		default:
			e = e.With(map[string]any{"image": "x"})
		}
		written, err := json.Marshal(e.Value)
		if err != nil {
			return "", err
		}
		var made yaml.Node
		if err := yaml.Unmarshal(written, &made); err != nil {
			return "", err
		}
		value := made.Content[0]
		names := strings.Split(e.Pointer, "/")[1:]
		at := root
		for i, name := range names {
			if at = target(at); at.Kind != yaml.MappingNode {
				return "", fmt.Errorf("it cannot be made: no map holds %s of %s", name, e.Pointer)
			}
			next, _ := memberOf(at, name)
			switch last := i == len(names)-1; {
			case last && e.Action == edit.Set && next == nil:
				at.Content = append(at.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: name}, value)
			case next == nil:
				return "", fmt.Errorf("it cannot be made: there is no %s of %s", name, e.Pointer)
			case last && e.Action == edit.Set:
				if tag := next.Tag; strings.HasPrefix(tag, "!") && !strings.HasPrefix(tag, "!!") {
					value.Tag = tag
				}
				*next = *value
			}
			at = next
		}
		if e.Action == edit.Add {
			if at = target(at); at.Kind != yaml.SequenceNode {
				return "", fmt.Errorf("it cannot be made: %s is no list", e.Pointer)
			}
			at.Content = append(at.Content, value)
		}
	}
	plainMerges(root)
	data, err := yaml.Marshal(root)
	return string(data), err
}

// target returns what a node stands for.
func target(n *yaml.Node) *yaml.Node {
	if n.Kind == yaml.AliasNode {
		return n.Alias
	}
	return n
}

// memberOf returns the value that a map has under a name, and whether a merge key brings
// it in.
func memberOf(n *yaml.Node, name string) (value *yaml.Node, merged bool) {
	for i := 0; n.Kind == yaml.MappingNode && i < len(n.Content); i += 2 {
		if n.Content[i].Value == name {
			return n.Content[i+1], false
		}
	}
	for i := 0; n.Kind == yaml.MappingNode && i < len(n.Content); i += 2 {
		if n.Content[i].Value == "<<" {
			if value, _ := memberOf(target(n.Content[i+1]), name); value != nil {
				return value, true
			}
		}
	}
	return nil, false
}

// plainMerges takes the tag off each merge key, which the library would write out.
func plainMerges(n *yaml.Node) {
	if n.Tag == "!!merge" {
		n.Tag = ""
	}
	for _, inside := range n.Content {
		plainMerges(inside)
	}
}

// plainly writes a compose file with a text of its own at each place, without the parts
// that are reset and without tags. All else that it states stays.
func plainly(text string) (string, error) {
	var document yaml.Node
	if err := yaml.Unmarshal([]byte(text), &document); err != nil {
		return "", err
	}
	read, err := plainOf(document.Content[0])
	if err != nil {
		return "", err
	}
	data, err := json.Marshal(read)
	return string(data), err
}

// plainOf returns what a node says, in the order that Docker Compose has: what has the
// tag !reset is taken out first, and then a merge key brings in what a map has not. A key
// of a map itself goes before a merged one, and of two merged maps the earlier. No tag is
// applied inside a part with !override, and none of the files here has one there. A scalar
// with !override is a text, whatever it looks like.
func plainOf(n *yaml.Node) (any, error) {
	n = target(n)
	gone := func(value *yaml.Node) bool { return target(value).Tag == "!reset" }
	switch n.Kind {
	case yaml.MappingNode:
		read := map[string]any{}
		var merges []*yaml.Node
		for i := 0; i < len(n.Content); i += 2 {
			name, value := n.Content[i].Value, n.Content[i+1]
			if gone(value) {
				continue
			}
			if name == "<<" {
				if merges = []*yaml.Node{value}; target(value).Kind == yaml.SequenceNode {
					merges = target(value).Content
				}
				continue
			}
			inside, err := plainOf(value)
			if err != nil {
				return nil, err
			}
			read[name] = inside
		}
		for _, merge := range merges {
			merged, err := plainOf(merge)
			if err != nil {
				return nil, err
			}
			brought, ok := merged.(map[string]any)
			if !ok {
				return nil, errors.New("a merge key whose value is no map")
			}
			for name, value := range brought {
				if _, stated := read[name]; !stated {
					read[name] = value
				}
			}
		}
		return read, nil
	case yaml.SequenceNode:
		read := []any{}
		for _, item := range n.Content {
			if gone(item) {
				continue
			}
			inside, err := plainOf(item)
			if err != nil {
				return nil, err
			}
			read = append(read, inside)
		}
		return read, nil
	}
	if n.Tag == "!override" {
		return n.Value, nil
	}
	var read any
	err := n.Decode(&read)
	return read, err
}

// A file whose merge key has no map is a failure to report, and none of the replay.
func TestPlainlyOfAMergeOfNoMap(t *testing.T) {
	for _, value := range []string{"5", "null", "[{scale: 1}, x]", "[[{scale: 1}]]", "!override x"} {
		text := "services: {a: {image: x, <<: " + value + "}}\n"
		if plain, err := plainly(text); err == nil {
			t.Errorf("%sgives %s", text, plain)
		}
	}
}

// settlesItself says what is wrong with a service that was changed to run once, where it
// has "extends" or the file includes another. Docker Compose refuses it, or runs more,
// unless the service itself states the mode and both counts, as the files in
// ../composefile/testdata/resolved.txt show.
func settlesItself(text string, remedy []edit.Edit) error {
	plain, err := plainly(text)
	if err != nil {
		return err
	}
	var file struct {
		Include  any
		Services map[string]json.RawMessage
	}
	if err := json.Unmarshal([]byte(plain), &file); err != nil {
		return err
	}
	service := file.Services[strings.Split(remedy[len(remedy)-1].Pointer, "/")[2]]
	var extends struct{ Extends any }
	if err := json.Unmarshal(service, &extends); err != nil || extends.Extends == nil && file.Include == nil {
		return err
	}
	var s struct {
		Scale  *json.Number
		Deploy struct {
			Mode     string
			Replicas *json.Number
		}
	}
	if err := json.Unmarshal(service, &s); err != nil {
		return err
	}
	one := func(n *json.Number) bool { return n != nil && (*n == "0" || *n == "1") }
	if one(s.Scale) && one(s.Deploy.Replicas) && *s.Scale == *s.Deploy.Replicas && s.Deploy.Mode == "replicated" {
		return nil
	}
	return errors.New("the service does not state the mode and both counts itself")
}

// remedied does what a hint says to do in the compose file, and checks again. The
// finding must be gone. It returns the findings that were not there before.
func remedied(d *definition.Definition, c inputCase, about Finding) ([]Finding, error) {
	exact := func(f Finding) string { return identity(f) + " " + f.Pointer }
	before := map[string]bool{}
	for _, f := range Check(d, c.inputs(), EveryTarget()).Findings {
		before[exact(f)] = true
	}
	if !before[exact(about)] {
		return nil, errors.New("the finding was not there before")
	}
	// The edits hold for the tree of the file as well as for its text.
	var read any
	if err := yaml.Unmarshal([]byte(c.compose), &read); err != nil {
		return nil, err
	}
	treeEdits := slices.Clone(about.remedy)
	for i, e := range treeEdits {
		if e.Choose {
			treeEdits[i] = e.With(map[string]any{})
		}
	}
	if _, fault := edit.Apply(treeOf(read), treeEdits...); fault != nil {
		return nil, fmt.Errorf("it cannot be made: %+v", *fault)
	}
	next, err := edited(c.compose, about.remedy)
	if err != nil {
		return nil, err
	}
	c.compose = next
	var fresh []Finding
	for _, f := range Check(d, c.inputs(), EveryTarget()).Findings {
		if exact(f) == exact(about) {
			return nil, fmt.Errorf("the finding is still there: %s", f.Diagnostic.Text())
		}
		if !before[exact(f)] {
			fresh = append(fresh, f)
		}
	}
	if about.Code.String() == "compose.replicas" {
		if err := settlesItself(next, about.remedy); err != nil {
			return nil, err
		}
	}
	return fresh, nil
}

// What a hint says to do in the compose file mends the finding, and its words are these.
// A finding that this brings is told in the case.
func TestRemediesInTheComposeFile(t *testing.T) {
	const single, port, stated = "singleton: true", "triggers: [{http: {}}]", "triggers: [{http: {port: 9}}]"
	const declare, expose = "declare a service of that id in the compose file", `state the port the code listens on under "expose" of the service, in the compose file`
	const this = `add the port that the trigger states to "expose" of the service, in the compose file`
	const onItself = `in the compose file, state "scale" as 1, "deploy.replicas" as 1 and "deploy.mode" as "replicated" on the service itself`
	const inThisFile = `declare the service in this file, with "scale" as 1, "deploy.replicas" as 1 and "deploy.mode" as "replicated"`
	beside := func(s string) string { return "include: [o.yaml]\nservices: {a: {image: x, " + s + "}}\n" }
	service := func(s string) string { return "services: {b: {image: x}, a: {image: x, " + s + "}}\n" }
	for _, c := range []struct {
		entry, compose, hint string
		brings               []string
	}{
		// A count above one, with whatever else is open.
		{single, service("scale: 2"), `in the compose file, state one replica in "scale"`, nil},
		{single, service("deploy: {replicas: 2}"), `in the compose file, state one replica in "deploy.replicas"`, nil},
		{single, service("extends: b, deploy: {replicas: 2}"), onItself, nil},
		{single, service("extends: b, scale: 2"), onItself, nil},
		{single, service("extends: b, deploy: {mode: replicated, replicas: 2}"), `in the compose file, state "scale" as 1 and "deploy.replicas" as 1 on the service itself`, nil},
		{single, service("extends: b, deploy: {mode: global, replicas: 2}"), onItself, nil},
		{single, service("extends: b, scale: 0"), `in the compose file, state "deploy.replicas" as 0 and "deploy.mode" as "replicated" on the service itself`, nil},
		{single, service("deploy: {mode: global, replicas: 2}"), `in the compose file, state one replica in "deploy.replicas", and state "deploy.mode" as "replicated"`, nil},
		{single, service("deploy: {mode: '${M}', replicas: 2}"), `in the compose file, state one replica in "deploy.replicas", and write "replicated" in place of the variable in "deploy.mode"`, nil},
		{single, service("scale: 2, deploy: {replicas: '${N}'}"), `in the compose file, write the number 1 in place of the variable in "deploy.replicas", and state one replica in "scale"`, nil},
		{single, service("scale: '${N}', deploy: {replicas: 2}"), `in the compose file, state one replica in "deploy.replicas", and write the number 1 in place of the variable in "scale"`, nil},
		{single, service("scale: 2, deploy: {replicas: 2}"), `in the compose file, state one replica in "deploy.replicas", and state one replica in "scale"`, nil},
		// A number that is text of another place too, and stays.
		{single, "x-n: &n 1\nservices: {a: {image: x, scale: *n , deploy: {replicas: '${N}'}}}\n",
			`in the compose file, write the same number as the other in place of the variable in "deploy.replicas"`, nil},
		// A service that is not in the file, or could be in another.
		{single, beside(""), onItself, nil},
		{single, beside("scale: 2"), onItself, nil},
		{single, beside("scale: 0"), `in the compose file, state "deploy.replicas" as 0 and "deploy.mode" as "replicated" on the service itself`, nil},
		{single, beside("scale: 1, deploy: {mode: replicated}"), `in the compose file, state "deploy.replicas" as 1 on the service itself`, nil},
		{single, beside("deploy: {mode: replicated, replicas: 1}"), `in the compose file, state "scale" as 1 on the service itself`, nil},
		{single, "include: [o.yaml]\nservices: {b: {image: x}}\n", inThisFile, nil},
		{single, "include: [o.yaml]\n", inThisFile, nil},
		{single + ", " + port, "include: [o.yaml]\n", inThisFile, []string{"compose.undecided /entries/a/triggers/0/http@t"}},
		{"", "services: {b: {image: x}}\n", declare, nil},
		{"", "services: {}\n", declare, nil},
		{port, "services: {b: {image: x}}\n", declare, []string{"compose.port /entries/a/triggers/0/http@t"}},
		// Ports.
		{port, "services: {a: }\n", expose, nil},
		{port, "services: {a: null}\n", expose, nil},
		{port, "services: {a: {}}\n", expose, nil},
		{stated, "services: {a: }\n", this, nil},
		{stated, service("expose: null, ports: null"), this, nil},
		{port, service(""), expose, nil},
		{port, service("expose: []"), expose, nil},
		{port, service("expose: "), expose, nil},
		{stated, service(""), this, nil},
		{stated, service("ports: ['80']"), `write 80, or ` + this, nil},
		{stated, service("expose: [80, 81]"), `write 80 or 81, or ` + this, nil},
		{stated, service("expose: ['80-91']"), this, nil},
		{stated, "x-p: &p 80\nservices: {a: {image: x, expose: [*p ]}}\n", this, nil},
	} {
		t.Run(c.entry+" "+c.compose, func(t *testing.T) {
			in := inputCase{compose: c.compose}
			d := loaded(t, head+"entries: {a: {"+c.entry+"}}\ntargets: {t: {runtime: docker-compose}}\n")
			found := Check(d, in.inputs(), EveryTarget()).Findings
			if len(found) != 1 || len(found[0].remedy) == 0 {
				t.Fatalf("got %d findings: %v", len(found), told(found))
			}
			if got := found[0].Diagnostic.Hint; got != c.hint {
				t.Errorf("got  %s\nwant %s", got, c.hint)
			}
			brought, err := remedied(d, in, found[0])
			if err != nil {
				t.Errorf("%s\nthe edits %+v: %v", c.hint, found[0].remedy, err)
			}
			same(t, told(brought), c.brings)
		})
	}
}

// The test above fails for a remedy that leaves something open.
func TestRemedyThatIsNotWhole(t *testing.T) {
	in := inputCase{compose: "services: {b: {image: x}, a: {image: x, extends: b, deploy: {replicas: 2}}}\n"}
	d := loaded(t, head+"entries: {a: {singleton: true}}\n"+local)
	f := Check(d, in.inputs(), EveryTarget()).Findings[0]
	f.remedy = []edit.Edit{{Action: edit.Set, Pointer: "/services/a/deploy/replicas", Value: json.Number("1")}}
	if _, err := remedied(d, in, f); err == nil || !strings.Contains(err.Error(), "still there") {
		t.Errorf("one replica alone: %v", err)
	}
	// b can have a scale.
	f.remedy = append(f.remedy, edit.Edit{Action: edit.Set, Pointer: "/services/a/deploy/mode", Value: "replicated"})
	if _, err := remedied(d, in, f); err == nil || !strings.Contains(err.Error(), "still there") {
		t.Errorf("the mode and one count: %v", err)
	}
	// The replay has a look of its own at what a remedy makes, beside what the reader says.
	for text, whole := range map[string]bool{
		"services: {a: {extends: b, deploy: {mode: replicated, replicas: 1}}}\n":                  false,
		"services: {a: {extends: !override null, scale: 1}}\n":                                    false,
		"include: [o.yaml]\nservices: {a: {scale: 1}}\n":                                          false,
		"include: [o.yaml]\nservices: {a: {scale: 1, deploy: {mode: replicated, replicas: 1}}}\n": true,
		"services: {a: {scale: 1}}\n":                                                             true,
	} {
		if err := settlesItself(text, f.remedy); (err == nil) != whole {
			t.Errorf("%s%v", text, err)
		}
	}
}

// Every way to state the mode and the counts, with extends, with include and with neither:
// the remedy leaves a service that is shown to run no more than one replica, and keeps the
// rest of "deploy".
func TestEveryReplicaRemedy(t *testing.T) {
	d := loaded(t, head+"entries: {a: {singleton: true}}\n"+local)
	counts := []string{"", "0", "1", "2", "'${N}'"}
	made := 0
	for _, mode := range []string{"", "replicated", "global", "global-job", "other", "'${M}'"} {
		for _, replicas := range counts {
			for _, scale := range counts {
				for _, source := range []string{"", "extends", "include"} {
					include, extends := "", ""
					switch source {
					case "extends":
						extends = "b"
					case "include":
						include = "include: [o.yaml]\n"
					}
					for _, rest := range []string{"", "{limits: {cpus: '1'}}", "null"} {
						deploy := members("mode", mode, "replicas", replicas, "resources", rest)
						if deploy == "{}" {
							deploy = ""
						} else if rest == "null" && mode+replicas == "" {
							deploy = "null"
						}
						in := inputCase{compose: include + "services: {b: {image: x}, a: " + members("image", "x", "extends", extends, "scale", scale, "deploy", deploy) + "}\n"}
						for _, f := range Check(d, in.inputs(), EveryTarget()).Findings {
							if f.Code.String() != "compose.replicas" {
								continue // two numbers that differ
							}
							made++
							brought, err := remedied(d, in, f)
							if err != nil || len(brought) > 0 {
								t.Errorf("%s%s: %v %v", in.compose, f.Diagnostic.Hint, err, told(brought))
							}
							if next, err := edited(in.compose, f.remedy); err != nil || strings.Contains(next, "cpus") != strings.Contains(in.compose, "cpus") {
								t.Errorf("%s%s: the rest of the service is not kept: %s", in.compose, f.Diagnostic.Hint, next)
							}
						}
					}
				}
			}
		}
	}
	t.Logf("%d remedies made", made)
	if made < 300 {
		t.Error("too few for a test")
	}
}

// Where a hint does not say what to do in the compose file, there is no remedy.
func TestNoRemedyThatIsNotTold(t *testing.T) {
	for _, c := range []struct{ entries, compose string }{
		{"entries: {a: &a {}, b: *a }\n", "services: {b: {image: x}}\n"},                                                                                                                   // the entry has an anchor
		{"entries: {a: {triggers: [{http: {}}]}}\n", "services: {a: {image: x, expose: [80, 81]}}\n"},                                                                                      // which one is for the definition to say
		{"entries: {a: {triggers: [{http: {}}]}}\n", "services: {a: {image: x, expose: ['${P}']}}\n"},                                                                                      // the rule alone
		{"entries: {a: {}}\n", "include: [o.yaml]\nservices: {b: {image: x}}\n"},                                                                                                           // the same
		{"entries: {a: {triggers: [{http: {port: &p 9}}, {queue: {from: q}}]}}\nresources: {q: {type: queue}, d: {type: queue, max_message_bytes: *p }}\n", "services: {a: {image: x}}\n"}, // the port has an anchor
	} {
		d, found := load.Definition("caravan.yaml", []byte(head+c.entries+local))
		if d.Definition == nil {
			t.Fatal(found.Text())
		}
		r := Check(d.Definition, inputCase{compose: c.compose}.inputs(), EveryTarget())
		if strings.Contains(c.entries, "max_message_bytes") {
			r = whatElse(t, r, "target.resource-property /resources/d/max_message_bytes@local")
		}
		if len(r.Findings) != 1 || r.Findings[0].remedy != nil {
			t.Errorf("%s%s: %s", c.entries, c.compose, r.Diagnostics.Text())
		}
	}
}

// remedyKind says what a remedy does, for a count of the kinds.
func remedyKind(f Finding) string {
	kind := "in a service"
	switch {
	case f.Code.String() == "compose.port" && len(f.remedy) > 1:
		kind = "in a new list"
	case f.Code.String() == "compose.port":
		kind = "in the list"
	case slices.ContainsFunc(f.remedy, func(e edit.Edit) bool { return e.Choose }):
		kind = "a new service"
	}
	return f.Code.String() + " " + kind
}

// reachesInFile ends a hint that offers no change of the compose file, since the text
// there is read in another place too.
const reachesInFile = "; in the compose file, " + display.EditReachesFurther

// At text of the compose file that is read in more than one place, a hint has the rule and
// the reason, and there is no remedy. The findings and their messages are the same.
func TestNoRemedyAtSharedText(t *testing.T) {
	const once = "two instances of an entry that is a singleton or uses a volume never run at once"
	const port = `"port" is a container port that the service has under "ports" or "expose", and can be left out where the service has one alone`
	const single, nine = "entries: {a: {singleton: true}}\n", "entries: {a: {triggers: [{http: {port: 9}}]}}\n"
	for _, c := range []struct{ entries, compose, hint string }{
		{single, "services: {a: &s {image: x, scale: 2}, b: *s }\n", once + reachesInFile},
		{single, "services: {b: &s {image: x, scale: 2}, a: *s }\n", once + reachesInFile},
		{single, "x-m: &m {deploy: {replicas: 2}}\nservices: {a: {<<: *m , image: x}}\n", once + reachesInFile},
		{single, "x-m: &m {deploy: {mode: global}}\nservices: {a: {<<: *m , image: x}}\n", once + reachesInFile},
		{single, "x-d: &d {replicas: 2}\nservices: {a: {image: x, deploy: *d }}\n", once + reachesInFile},
		{single, "x-n: &n 2\nservices: {a: {image: x, scale: *n }}\n", once + reachesInFile},
		{single, "services: {a: {image: x, scale: &n 2, deploy: {replicas: *n }}}\n", once + reachesInFile},
		{single, "x-g: &g global\nservices: {a: {image: x, deploy: {mode: *g }}}\n", once + reachesInFile},
		{single, "include: [o.yaml]\nservices: &s {b: {image: x}}\n", once + reachesInFile},
		{"entries: {a: {}}\n", "services: &s {b: {image: x}}\n", serviceRule + reachesInFile},
		{nine, "services: {a: &s {image: x, expose: ['80-91']}, b: *s }\n", port + reachesInFile},
		{nine, "services: {a: &s {image: x}, b: *s }\n", port + reachesInFile},
		{nine, "x-e: &e ['80-91']\nservices: {a: {image: x, expose: *e }}\n", port + reachesInFile},
		{nine, "x-m: &m {expose: ['80-91']}\nservices: {a: {<<: *m , image: x}}\n", port + reachesInFile},
		// The port that the trigger states can still change.
		{nine, "services: {a: {image: x, ports: ['80'], expose: &e []}}\n", "write 80"},
	} {
		in := inputCase{compose: c.compose}
		r := Check(loaded(t, head+c.entries+local), in.inputs(), EveryTarget())
		if len(r.Findings) != 1 || r.Findings[0].remedy != nil || r.Diagnostics[0].Hint != c.hint {
			t.Errorf("%s%s\nwant %s", c.compose, r.Diagnostics.Text(), c.hint)
			continue
		}
		plain, err := plainly(c.compose)
		if err != nil {
			t.Fatal(err)
		}
		if again := Check(loaded(t, head+c.entries+local), inputCase{compose: plain}.inputs(), EveryTarget()); len(again.Findings) != 1 || again.Findings[0].remedy == nil {
			t.Errorf("%swith a text of its own at each place: %s", c.compose, again.Diagnostics.Text())
		}
	}
	// Shared text beside the change is no reason.
	for _, compose := range []string{
		"x-m: &m {environment: {A: b}}\nservices: {a: {<<: *m , image: &i x, scale: 2}, b: {image: *i }}\n",
		"x-n: &n 1\nservices: {a: {image: x, scale: *n , deploy: {replicas: '${N}'}}}\n",
	} {
		if r := Check(loaded(t, head+single+local), inputCase{compose: compose}.inputs(), EveryTarget()); len(r.Findings) != 1 || r.Findings[0].remedy == nil {
			t.Errorf("%s%s", compose, r.Diagnostics.Text())
		}
	}
}

// onTheWay says what is on the way to a pointer of a compose file, as far as the pointer
// leads. A change of text with an anchor, or behind an alias or a merge key, changes what
// is read in another place too. A change at or inside a part with !reset has no effect. It
// goes through the text itself.
func onTheWay(t *testing.T, text, pointer string) (shared, reset bool) {
	var document yaml.Node
	if err := yaml.Unmarshal([]byte(text), &document); err != nil {
		t.Error(err)
		return false, false
	}
	enter := func(n *yaml.Node) *yaml.Node {
		shared = shared || n.Anchor != "" || n.Kind == yaml.AliasNode
		n = target(n)
		reset = reset || n.Tag == "!reset"
		return n
	}
	at := enter(document.Content[0])
	for _, name := range strings.Split(pointer, "/")[1:] {
		value, merged := memberOf(at, name)
		if value == nil || reset {
			break
		}
		shared = shared || merged
		at = enter(value)
	}
	return shared, reset
}

// readElsewhere says whether one of some edits changes text that is read in another place
// too, and takenAway whether one writes at a part that is reset.
func readElsewhere(t *testing.T, text string, edits []edit.Edit) bool {
	return slices.ContainsFunc(edits, func(e edit.Edit) bool { shared, _ := onTheWay(t, text, e.Pointer); return shared })
}

func takenAway(t *testing.T, text string, edits []edit.Edit) bool {
	return slices.ContainsFunc(edits, func(e edit.Edit) bool { _, reset := onTheWay(t, text, e.Pointer); return reset })
}

// noEffectInFile ends a hint that offers no change of the compose file, since a tag takes
// away what is written there.
const noEffectInFile = "; in the compose file, the tag !reset is at or around this and takes away what is written here, so a change here has no effect while the tag stays"

// At a part of the compose file with !reset a hint has the rule and the reason, and there
// is no remedy. The findings are those of a file without the part.
func TestNoRemedyAtAPartThatIsReset(t *testing.T) {
	const once = "two instances of an entry that is a singleton or uses a volume never run at once"
	const port = `"port" is a container port that the service has under "ports" or "expose", and can be left out where the service has one alone`
	const single, nine, any = "entries: {a: {singleton: true}}\n", "entries: {a: {triggers: [{http: {port: 9}}]}}\n", "entries: {a: {triggers: [{http: {}}]}}\n"
	const andB = "entries: {a: {triggers: [{http: {port: 9}}]}, b: {triggers: [{http: {port: 80}}]}}\n"
	for _, c := range []struct {
		entries, compose string
		hints            []string
	}{
		{nine, "services: {a: {image: x, expose: !reset [80]}}\n", []string{port + noEffectInFile}},
		{nine, "services: {a: {image: x, expose: !reset null}}\n", []string{port + noEffectInFile}},
		{nine, "services: {a: {image: x, expose: !reset [80, 9]}}\n", []string{port + noEffectInFile}},
		{nine, "services: {a: {image: x, expose: !reset [9]}}\n", []string{port + noEffectInFile}},
		{any, "services: {a: {image: x, expose: !reset [80]}}\n", []string{port + noEffectInFile}},
		{nine, "services: {a: {image: x, ports: ['80'], expose: !reset [9]}}\n", []string{"write 80"}},
		{single, "services: {b: {image: x}, a: {image: x, extends: b, deploy: !reset {mode: global}}}\n", []string{once + noEffectInFile}},
		{single, "services: {b: {image: x}, a: {image: x, extends: b, deploy: !reset {mode: replicated, replicas: 1}}}\n", []string{once + noEffectInFile}},
		{single, "services: {b: {image: x}, a: {image: x, extends: b, deploy: {mode: !reset global, replicas: 1}}}\n", []string{once + noEffectInFile}},
		{single, "services: {a: {image: x, deploy: {mode: global, replicas: !reset 2}}}\n", []string{once + noEffectInFile}},
		{single, "services: {b: {image: x}, a: !reset {image: x}}\n", []string{serviceRule + noEffectInFile}},
		{single, "services: {b: {image: x}, a: !reset {image: y}}\n", []string{serviceRule + noEffectInFile}},
		{single, "services: !reset {a: {image: x}}\n", []string{serviceRule + noEffectInFile}},
		{single, "include: [o.yaml]\nservices: {a: !reset {image: x}}\n", []string{once + noEffectInFile}},
		// The part has an anchor too, or is an alias of one that is reset. No change there
		// would mend anything, so that is what is told.
		{andB, "services: {a: {image: x, expose: !reset &e [80]}, b: {image: x, expose: *e }}\n", []string{port + noEffectInFile, port + noEffectInFile}},
		{andB, "services: {a: {image: x, expose: !reset &e [80]}, b: {image: x, expose: [80]}, c: {image: x, expose: *e }}\n", []string{port + noEffectInFile}},
		{single, "services: {b: {image: x}, a: {image: x, extends: b, deploy: !reset &d {mode: global}}, c: {image: x, deploy: *d }}\n", []string{once + noEffectInFile}},
		// One edit is at shared text, and another at a part that is reset.
		{single, "x-n: &n 2\nservices: {b: {image: x}, a: {image: x, extends: b, scale: *n , deploy: !reset {}}}\n", []string{once + noEffectInFile}},
		// The remedy would write the scale too.
		{single, "services: {b: {image: x, scale: 2}, a: {image: x, extends: b, scale: !reset 1}}\n", []string{once + noEffectInFile}},
		// A merge key brings in what the tag has made room for.
		{single, "x-d: &d {scale: 3}\nservices: {a: {<<: *d , image: x, scale: !reset 1}}\n", []string{once + noEffectInFile}},
		{single, "x-d: &d {replicas: 3}\nservices: {a: {image: x, deploy: {replicas: !reset 1, <<: *d }}}\n", []string{once + noEffectInFile}},
		{single, "x-d: &d {deploy: {replicas: 3}}\nservices: {a: {image: x, deploy: !reset {}, <<: *d }}\n", []string{once + noEffectInFile}},
		{nine, "x-d: &d {expose: ['80-91', 80]}\nservices: {a: {image: x, expose: !reset [9], <<: *d }}\n", []string{port + noEffectInFile}},
		// With !override the value stays.
		{nine, "services: {a: {image: x, expose: !override &e ['80-91']}, b: {image: x, expose: *e }}\n", []string{port + reachesInFile}},
	} {
		in := inputCase{compose: c.compose}
		d := loaded(t, head+c.entries+local)
		r := Check(d, in.inputs(), EveryTarget())
		var hints []string
		for _, f := range r.Findings {
			hints = append(hints, f.Diagnostic.Hint)
			if f.remedy != nil {
				t.Errorf("%shas the remedy %+v", c.compose, f.remedy)
			}
		}
		if !slices.Equal(hints, c.hints) {
			t.Errorf("%s%s\nwant %q", c.compose, r.Diagnostics.Text(), c.hints)
		}
		plain, err := plainly(c.compose)
		if err != nil {
			t.Fatal(err)
		}
		same(t, told(Check(d, inputCase{compose: plain}.inputs(), EveryTarget()).Findings), told(r.Findings))
	}
	// Beside a part that is reset, and at one with !override, a change has its effect.
	for _, c := range []struct{ entries, compose, hint string }{
		{single, "services: {a: {image: x, scale: 2, deploy: !reset {replicas: 2}}}\n", `in the compose file, state one replica in "scale"`},
		{single, "services: {a: {image: x, scale: !reset 2, deploy: {mode: global}}}\n", `in the compose file, state "deploy.mode" as "replicated", with one replica`},
		{single, "services: {a: {image: x, scale: !override 2}}\n", `in the compose file, state one replica in "scale"`},
		{nine, "services: {a: {image: x, ports: !reset ['80']}}\n", `add the port that the trigger states to "expose" of the service, in the compose file`},
		{nine, "services: {a: {image: x, expose: !override ['80-91']}}\n", `add the port that the trigger states to "expose" of the service, in the compose file`},
		{nine, "services: {a: {image: x, expose: [!reset 80]}}\n", `add the port that the trigger states to "expose" of the service, in the compose file`},
		{single, "services: {b: !reset {image: x}}\n", "declare a service of that id in the compose file"},
	} {
		in := inputCase{compose: c.compose}
		d := loaded(t, head+c.entries+local)
		r := Check(d, in.inputs(), EveryTarget())
		if len(r.Findings) != 1 || r.Diagnostics[0].Hint != c.hint {
			t.Errorf("%s%s\nwant %s", c.compose, r.Diagnostics.Text(), c.hint)
			continue
		}
		if brought, err := remedied(d, in, r.Findings[0]); err != nil || len(brought) > 0 {
			t.Errorf("%s%v %v", c.compose, err, told(brought))
		}
	}
}

// The replay sees that a change at a part that is reset has no effect.
func TestReplayKeepsTheTag(t *testing.T) {
	in := inputCase{compose: "services: {a: {image: x, expose: !reset [80]}}\n"}
	d := loaded(t, head+"entries: {a: {triggers: [{http: {port: 9}}]}}\n"+local)
	f := Check(d, in.inputs(), EveryTarget()).Findings[0]
	f.remedy = []edit.Edit{{Action: edit.Add, Pointer: "/services/a/expose", Value: json.Number("9")}}
	if _, err := remedied(d, in, f); err == nil || !strings.Contains(err.Error(), "still there") {
		t.Errorf("a port that is taken away: %v", err)
	}
}

// wideCompose writes a compose file as compose does, whose services can also have no
// value, keys with none, and parts that are aliases, have anchors or are merged in.
// None has a tag inside a part with !override, since such a file is not read.
func (m making) wideCompose() string {
	service := func(id string) string {
		if m.IntN(100) < 12 {
			return m.one("null", "", "{}", "*whole ", "!reset {image: x}", "!reset &"+id+" {image: x}", "!override {image: x, scale: 2}", "*gone ")
		}
		return m.sometimes(6, "&"+id+" ") + members("image", "x", "<<", m.sometimes(12, m.one("*counts ", "*ports ")), "extends", m.sometimes(20, "other"),
			"ports", m.one("", "", "", "null", "['8000:80']", "!reset ['80']", "!override ['80']"),
			"expose", m.one("", "", "null", "[]", "[80]", "[80, 81]", "['80-82']", "['80-91']", "!reset [80]", "!reset &l"+id+" [80]", "!reset null", "!override ['80-91']", "!override [80]", "!override &l"+id+" [80]", "*nolist ", "[!reset 80, 81]", "*list ", "&l"+id+" [80]", "[*port ]", "[80, *port ]", "['${P}']", "[80, 81, '${P}']"),
			"scale", m.one("", "", "", "null", "0", "1", "2", "'${N}'", "*two ", "!reset 2", "!override 2"),
			"deploy", m.one("", "", "null", "{}", "{resources: {limits: {cpus: '1'}}}", "{mode: global}", "{mode: '${M}'}", "{mode: *mode }", "{mode: replicated, replicas: 1}", "{replicas: 2}", "{replicas: *two }", "!reset {mode: global}", "!reset &d"+id+" {replicas: 1}", "!override {mode: global}", "!override &d"+id+" {replicas: 2}", "{mode: !reset global}", "{mode: !override global}", "{mode: global, replicas: !reset 2}", "*deploy ", "{<<: *deploy }", "{<<: *deploy , replicas: !reset 1}"))
	}
	// A key with no value at all needs a line of its own.
	line := func(id string, percent int) string {
		if m.IntN(100) >= percent {
			return ""
		}
		return "  " + id + ": " + service(id) + "\n"
	}
	services := m.one("", "", "", "", "", "", "", "", "", "", "", "", "", "", "", "", "", "&services", "&services", "!reset", "!override")
	lines := line("api", 85) + line("jobs", 85) + line("web", 85) + line("first", 20) + line("redis", 20)
	if services == "!override" {
		lines = strings.NewReplacer("!reset ", "", "!override ", "", "*gone ", "{image: x}", "*nolist ", "[80]").Replace(lines)
	}
	return "x-parts:\n- &two 2\n- &mode global\n- &port 4444\n- &list [80, 82]\n- &deploy {mode: global, replicas: 2}\n- &counts {scale: 2}\n- &ports {expose: ['80-91']}\n- &whole {image: x, scale: 2}\n- &gone !reset {image: x}\n- &nolist !reset [80]\n" +
		m.sometimes(20, "include: [more.yaml]\n") + "services: " + services + "\n  other: {image: x}\n" + lines
}

// lineOf returns the line of the file that has the service of a remedy.
func lineOf(text string, remedy []edit.Edit) string {
	names := strings.Split(remedy[len(remedy)-1].Pointer, "/")
	for line := range strings.Lines(text) {
		if strings.HasPrefix(line, "  "+names[2]+": ") {
			return line
		}
	}
	return ""
}

// filled returns the parts of a service that are there with no value, and that a remedy
// gives one.
func filled(text string, f Finding) []string {
	file, _, _ := composefile.Read("", []byte(text))
	var out []string
	for _, e := range f.remedy {
		keys := strings.Split(e.Pointer, "/")[2:]
		if len(keys) == 0 {
			continue
		}
		service, _ := file.Service(keys[0])
		name := strings.Join(keys[1:], ".")
		if p := service.Part(name); e.Action == edit.Set && p.There && !p.Map && !p.List && name != "scale" && !strings.Contains(name, ".") {
			if name == "" {
				name = "the service"
			}
			out = append(out, name)
		}
	}
	return out
}

// TestEveryRemedyOfAnyFile makes definitions and compose files at random, and does what
// every hint says to do in the compose file.
func TestEveryRemedyOfAnyFile(t *testing.T) {
	const files, shards = 4000, 8
	// A service that is there now has ports, and takes a name. A port that is there now
	// can be the second one for a trigger that states none.
	brings := map[string][]string{
		"compose.service-missing": {"compose.port", "definition.name-collision"},
		"compose.replicas":        {"compose.port", "compose.undecided", "definition.name-collision"},
		"compose.port":            {"compose.port"},
	}
	kinds, refused, brought, failed := map[string]int{}, map[string]int{}, map[string]int{}, map[string]bool{}
	empty, without, beside := map[string]int{}, map[string]int{}, map[string]int{}
	var mu sync.Mutex
	var wait sync.WaitGroup
	one := func(seed uint64) {
		m := making{rand.New(rand.NewPCG(seed, 2))}
		c := inputCase{text: m.definition(), compose: m.wideCompose()}
		got, found := load.Definition("caravan.yaml", []byte(c.text))
		if got.Definition == nil {
			t.Errorf("the schema refuses seed %d: %s\n%s", seed, found.Text(), c.text)
			return
		}
		for _, f := range Check(got.Definition, c.inputs(), EveryTarget()).Findings {
			if f.remedy == nil {
				shared, reset := strings.HasSuffix(f.Diagnostic.Hint, reachesInFile), strings.HasSuffix(f.Diagnostic.Hint, noEffectInFile)
				if shared || reset {
					// Once each place has a text of its own, and nothing is written where it is
					// taken away, there is a remedy.
					plain := c
					plain.compose, _ = plainly(c.compose)
					again := Check(got.Definition, plain.inputs(), EveryTarget()).Findings
					i := slices.IndexFunc(again, func(g Finding) bool { return identity(g) == identity(f) && g.Pointer == f.Pointer })
					mu.Lock()
					if reset {
						without[f.Code.String()]++
					} else {
						refused[f.Code.String()]++
					}
					if i < 0 || again[i].remedy == nil || takenAway(t, c.compose, again[i].remedy) != reset || shared && !readElsewhere(t, c.compose, again[i].remedy) {
						t.Errorf("seed %d: %s\nand that is not so\n%s", seed, f.Diagnostic.Text(), c.compose)
					}
					mu.Unlock()
				}
				continue
			}
			fresh, err := remedied(got.Definition, c, f)
			if err == nil && (readElsewhere(t, c.compose, f.remedy) || takenAway(t, c.compose, f.remedy)) {
				err = errors.New("it changes text that is read elsewhere or taken away")
			}
			mu.Lock()
			kind := remedyKind(f)
			kinds[kind]++
			for _, tag := range []string{"!reset", "!override"} {
				if strings.Contains(lineOf(c.compose, f.remedy), tag) {
					beside[tag]++
				}
			}
			for _, part := range filled(c.compose, f) {
				empty[part]++
			}
			for _, g := range fresh {
				brought[f.Code.String()+" to "+g.Code.String()]++
				if err == nil && (!slices.Contains(brings[f.Code.String()], g.Code.String()) || kind == "compose.replicas in a service") {
					err = fmt.Errorf("it brings %s", g.Diagnostic.Text())
				}
			}
			// One example of each kind of failure is enough to read.
			if err != nil && !failed[kind+codeIn(err.Error())] {
				failed[kind+codeIn(err.Error())] = true
				t.Errorf("seed %d: %s\nthe remedy %+v: %v\n%s%s", seed, f.Diagnostic.Text(), f.remedy, err, c.text, c.compose)
			}
			mu.Unlock()
		}
	}
	for shard := range uint64(shards) {
		wait.Go(func() {
			for seed := shard; seed < files; seed += shards {
				one(seed)
			}
		})
	}
	wait.Wait()
	t.Logf("remedies of %d files: %v", files, kinds)
	t.Logf("what they bring: %v", brought)
	t.Logf("with a value in place of none: %v", empty)
	for _, part := range []string{"the service", "deploy", "expose"} {
		if empty[part] < 5 {
			t.Errorf("%s with no value: only %d", part, empty[part])
		}
	}
	t.Logf("none, for text that is read elsewhere: %v", refused)
	t.Logf("none, for a part that is reset: %v", without)
	t.Logf("in a service with a tag: %v", beside)
	for _, tag := range []string{"!reset", "!override"} {
		if beside[tag] < 20 {
			t.Errorf("in a service with %s: only %d", tag, beside[tag])
		}
	}
	for _, code := range []string{"compose.service-missing", "compose.replicas", "compose.port"} {
		if refused[code] < 20 || without[code] < 20 {
			t.Errorf("%s at such text: only %d and %d", code, refused[code], without[code])
		}
	}
	for _, kind := range []string{"compose.service-missing a new service", "compose.replicas a new service", "compose.replicas in a service", "compose.port in a new list", "compose.port in the list"} {
		if kinds[kind] < 20 {
			t.Errorf("%s: only %d", kind, kinds[kind])
		}
	}
}
