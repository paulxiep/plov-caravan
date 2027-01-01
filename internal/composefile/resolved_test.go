package composefile

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The file testdata/resolved.txt holds small compose files, each with what Docker Compose
// 5.8.1 made of it: the line that "docker compose config --format json" printed, or the
// mark that the command failed. It was recorded from Docker Compose once, so the test
// needs no Docker. Its header tells the format.

// resolvedCase is one case of the file.
type resolvedCase struct {
	name, yaml string // the first file alone, which is the one that Caravan is given
	refused    bool   // Docker Compose failed on it
	project    string // else what it printed
}

// composeService is what Docker Compose resolved of a service, as far as it is compared:
// how many run, which container ports it has, its image and its environment.
type composeService struct {
	Scale  *int `json:"scale"`
	Deploy *struct {
		Mode     string `json:"mode"`
		Replicas *int   `json:"replicas"`
	} `json:"deploy"`
	Image       string             `json:"image"`
	Environment map[string]*string `json:"environment"`
	Expose      []string           `json:"expose"`
	Ports       []struct {
		Target int `json:"target"`
	} `json:"ports"`
}

// count is scale where it is printed, else deploy.replicas, else one.
func (s composeService) count() int {
	switch {
	case s.Scale != nil:
		return *s.Scale
	case s.Deploy != nil && s.Deploy.Replicas != nil:
		return *s.Deploy.Replicas
	}
	return 1
}

// global says that a task runs on every node, whatever the count is.
func (s composeService) global() bool { return s.Deploy != nil && s.Deploy.Mode == "global" }

// containerPorts returns the set of container ports, sorted. An item of expose is a
// number or a range, with or without a protocol.
func (s composeService) containerPorts(t *testing.T) []int {
	t.Helper()
	set := map[int]bool{}
	for _, item := range s.Expose {
		numbers, _, _ := strings.Cut(item, "/")
		from, to, isRange := strings.Cut(numbers, "-")
		if !isRange {
			to = from
		}
		first, err1 := strconv.Atoi(from)
		last, err2 := strconv.Atoi(to)
		if item == "null" {
			continue // Docker Compose passes on a text that is no port
		}
		if err1 != nil || err2 != nil || first > last {
			t.Fatalf("an item of expose that the test cannot read: %q", item)
		}
		for port := first; port <= last; port++ {
			set[port] = true
		}
	}
	for _, p := range s.Ports {
		set[p.Target] = true
	}
	return slices.Sorted(maps.Keys(set))
}

func resolvedCases(t *testing.T) []resolvedCase {
	t.Helper()
	data, err := os.ReadFile("testdata/resolved.txt")
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for line := range strings.Lines(string(data)) {
		lines = append(lines, strings.TrimRight(line, "\r\n"))
	}
	var out []resolvedCase
	// What stands before the first case is the header.
	i := 0
	for i < len(lines) && !strings.HasPrefix(lines[i], "=== ") {
		i++
	}
	for i < len(lines) {
		name, ok := strings.CutPrefix(lines[i], "=== ")
		if !ok {
			t.Fatalf("line %d: a case begins with ===, not %q", i+1, lines[i])
		}
		// The name of the service that the command was given is a, which is the one compared.
		name, _, _ = strings.Cut(name, " :: ")
		c := resolvedCase{name: name}
		first := true
		for i++; i < len(lines) && !strings.HasPrefix(lines[i], "--- ") && !strings.HasPrefix(lines[i], "=== "); i++ {
			if strings.HasPrefix(lines[i], "+++ ") {
				first = false // a file that the first includes
			}
			if first {
				c.yaml += lines[i] + "\n"
			}
		}
		switch {
		case i < len(lines) && lines[i] == "--- refused":
			c.refused = true
			i++
		case i+1 < len(lines) && lines[i] == "--- read":
			c.project = lines[i+1]
			i += 2
		default:
			t.Fatalf("case %s has no result", name)
		}
		out = append(out, c)
	}
	return out
}

// mayBeRefused says whether a case has a tag inside a part that is tagged !override,
// which the reader may refuse rather than read.
func mayBeRefused(name string) bool {
	parts := strings.Split(name, ".")
	switch {
	case name == "override.scalar.expose-null-item":
		// The text null is no port. Docker Compose passes it on, and the reader refuses it as
		// it does any other such text.
		return true
	case parts[0] == "twice":
		return true
	case len(parts) != 4:
		return false
	case parts[1] != "reset" && parts[1] != "override" || parts[2] != "sealed":
		return false
	case slices.Contains([]string{"scale", "replicas", "deploy", "expose"}, parts[0]):
		return true
	}
	return slices.Contains([]string{
		"service.reset.sealed.local", "service.override.sealed.local",
		"item.reset.sealed.expose", "item.override.sealed.expose",
	}, name)
}

// caravanPorts returns the set of container ports that are shown, sorted. A port that is
// not settled has no number.
func caravanPorts(s Service) []int {
	set := map[int]bool{}
	for p := range s.EachPort() {
		if !p.Settled {
			continue
		}
		for port := p.From; port <= p.To; port++ {
			set[port] = true
		}
	}
	return slices.Sorted(maps.Keys(set))
}

// bare is what a name with no value has in the maps below. No text of the cases is this.
const bare = "(bare)"

func environmentOf(s Service) map[string]string {
	out := map[string]string{}
	for _, e := range s.Environment() {
		out[e.Name] = e.Text.Reveal()
		if e.Form == Bare {
			out[e.Name] = bare
		}
	}
	return out
}

// environment returns the entries that Docker Compose printed, null for a bare name.
func (s composeService) environment() map[string]string {
	out := map[string]string{}
	for name, value := range s.Environment {
		out[name] = bare
		if value != nil {
			out[name] = *value
		}
	}
	return out
}

// caravanRead tells what was read of the service a, for a failure message.
func caravanRead(f *File, found string) string {
	if f == nil {
		return "no file, findings:\n" + found
	}
	s, ok := f.Service("a")
	if !ok {
		return "a file with no service a"
	}
	r := s.Replicas()
	state := map[ReplicasState]string{
		ReplicasUnsettled: "unsettled", ReplicasOne: "one",
		ReplicasOther: "other", ReplicasNotStated: "not stated",
	}[r.State]
	reason, _, open := s.PortsOpen()
	return fmt.Sprintf("replicas %s, count %d, reason %d; container ports %v, open %t (reason %d)",
		state, r.Count, r.Reason, caravanPorts(s), open, reason)
}

// TestAsDockerComposeResolves: what is read of a compose file that combines !reset and
// !override with merge keys, aliases, extends and include never differs from what Docker
// Compose resolved. Of a service that extends another, and in a file that includes another,
// what is read may leave open more, and never shows what is not so.
// Every file is read but those that may be refused.
func TestAsDockerComposeResolves(t *testing.T) {
	t.Parallel()
	cases := resolvedCases(t)
	names, refused := map[string]bool{}, 0
	for _, c := range cases {
		if names[c.name] {
			t.Fatalf("two cases are called %s", c.name)
		}
		names[c.name] = true
		if c.refused {
			refused++
		}
	}
	if len(cases) < 283 || refused == 0 {
		t.Fatalf("%d cases, %d of them refused by Docker Compose", len(cases), refused)
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f, found, _ := Read("", []byte(c.yaml))
			// Read turns a crash into a finding, so it is looked for by its message.
			for _, d := range found {
				if d.Message == words[failed].message {
					t.Fatalf("case %s: the reader crashed\n%s", c.name, c.yaml)
				}
			}
			if c.refused {
				return
			}
			var project struct {
				Services map[string]composeService `json:"services"`
			}
			if err := json.Unmarshal([]byte(c.project), &project); err != nil {
				t.Fatalf("case %s: %v", c.name, err)
			}
			want, there := project.Services["a"]
			resolved := "no service a"
			if there {
				resolved = fmt.Sprintf("count %d, container ports %v", want.count(), want.containerPorts(t))
			}
			fail := func(what string) {
				t.Helper()
				t.Errorf("case %s: %s\n%sDocker Compose: %s\nCaravan: %s",
					c.name, what, c.yaml, resolved, caravanRead(f, found.Text()))
			}
			// What the service extends, or another file, can add to what is read.
			other := strings.Contains(c.yaml, "extends") || strings.Contains(c.yaml, "include")
			if f == nil {
				switch {
				case len(found) == 0:
					fail("neither a file nor a finding")
				case !mayBeRefused(c.name):
					fail("refused, and the file must be read")
				}
				return
			}
			if len(found) != 0 {
				fail("a file and findings at once")
			}
			s, has := f.Service("a")
			switch {
			case has && !there:
				fail("a service that Docker Compose does not have")
				return
			case !has && there:
				if _, includes := f.Include(); !includes {
					fail("a service of Docker Compose is missing")
				}
				return
			case !has:
				return
			}
			switch r := s.Replicas(); r.State {
			case ReplicasOne, ReplicasNotStated:
				if want.count() != 1 || want.global() {
					fail("read as one replica")
				}
			case ReplicasOther:
				if r.Count != want.count() {
					fail("a wrong count of replicas")
				}
			case ReplicasUnsettled:
				switch {
				case strings.Contains(c.yaml, "${"):
					// Docker Compose had a value for the variable, and the file has none.
					if r.Reason != ReasonVariable && r.Reason != ReasonBothStated {
						fail("the count is open, and not for its variable")
					}
				case !other && !want.global() && !mayBeRefused(c.name):
					fail("the count is not settled")
				}
			}
			ports, resolvedPorts := caravanPorts(s), want.containerPorts(t)
			_, _, open := s.PortsOpen()
			if other {
				if !open && !slices.Equal(ports, resolvedPorts) {
					fail("other container ports, and they are not called open")
				}
				for _, port := range ports {
					if !slices.Contains(resolvedPorts, port) {
						fail("a container port that Docker Compose does not have")
					}
				}
				return
			}
			if !slices.Equal(ports, resolvedPorts) {
				fail("other container ports")
			}
			if open {
				fail("the ports are called open")
			}
			if s.Image().Text != want.Image {
				fail(fmt.Sprintf("the image %q, and Docker Compose has %q", s.Image().Text, want.Image))
			}
			if got, wanted := environmentOf(s), want.environment(); !maps.Equal(got, wanted) {
				fail(fmt.Sprintf("the environment %q, and Docker Compose has %q", got, wanted))
			}
		})
	}
}
