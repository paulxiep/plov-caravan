package composefile

import (
	"slices"
	"testing"
)

func readOne(t *testing.T, text string) *File {
	t.Helper()
	f, found, _ := Read("", []byte(text))
	if f == nil {
		t.Fatalf("%s%s", text, found.Text())
	}
	return f
}

func TestShape(t *testing.T) {
	for text, want := range map[string]struct {
		services int
		part     Part
	}{
		"include: [o.yaml]\n":            {0, Part{}},
		"services:\n":                    {0, Part{There: true}},
		"services: {}\n":                 {0, Part{There: true, Map: true}},
		"services: &s {a: {image: x}}\n": {1, Part{There: true, Map: true, Shared: true}},
		"x-s: &s {a: {}, b: {}}\nservices: {<<: *s , c: null}\n": {3, Part{There: true, Map: true}},
	} {
		f := readOne(t, text)
		if f.ServiceCount() != want.services || len(f.Services()) != want.services || f.ServicesPart() != want.part {
			t.Errorf("%s%d services in %+v", text, f.ServiceCount(), f.ServicesPart())
		}
	}
	s, _ := readOne(t, "services: {a: {ports: ['80', '81-83', '${P}'], expose: [80]}}\n").Service("a")
	if each := slices.Collect(s.EachPort()); len(each) != 4 || !slices.Equal(each, s.Ports()) || s.PortCount() != len(each) {
		t.Errorf("%d ports, %+v", s.PortCount(), each)
	}
	if s := (Service{}); s.Part("") != (Part{}) || s.PortCount() != 0 || slices.Collect(s.EachPort()) != nil {
		t.Error("a service that is not there has something")
	}
}

func TestParts(t *testing.T) {
	there, aMap, aList := Part{There: true}, Part{There: true, Map: true}, Part{There: true, List: true}
	reset := Part{There: true, Reset: true}
	shared := func(p Part) Part { p.Shared = true; return p }
	const before = "x: [&n 2, &l [80], &d {replicas: 2}, &m {deploy: {mode: global}, expose: [80]}]\nservices: {a: "
	for _, c := range []struct {
		service, name string
		want          Part
	}{
		{"null", "", there},
		{"{}", "", aMap},
		{"{}", "deploy", Part{}},
		{"&a {scale: 1}", "", shared(aMap)},
		{"&a {scale: 1}", "scale", shared(there)},
		{"{deploy: }", "deploy", there},
		{"{deploy: {}}", "deploy", aMap},
		{"{deploy: !reset {mode: global}}", "deploy", reset},
		{"{deploy: !reset {mode: global}}", "deploy.mode", Part{}},
		{"{deploy: {mode: !reset global}}", "deploy.mode", reset},
		{"{scale: !reset 2}", "scale", reset},
		{"{ports: !reset [80]}", "ports", reset},
		{"{ports: [80]}", "ports", aList},
		{"{expose: !reset &e [80]}", "expose", shared(reset)},
		{"{expose: !override &e [80]}", "expose", shared(aList)},
		{"{expose: !override [80]}", "expose", aList},
		{"{deploy: *d }", "deploy", shared(aMap)},
		{"{deploy: *d }", "deploy.replicas", shared(there)},
		{"{deploy: {replicas: *n }}", "deploy", aMap},
		{"{deploy: {replicas: *n }}", "deploy.replicas", shared(there)},
		{"{deploy: {mode: &g global}}", "deploy.mode", shared(there)},
		{"{deploy: {<<: *d }}", "deploy", aMap},
		{"{deploy: {<<: *d }}", "deploy.replicas", shared(there)},
		{"{<<: *m }", "", aMap},
		{"{<<: *m }", "deploy.mode", shared(there)},
		{"{<<: *m , expose: [81]}", "expose", aList},
		{"{<<: *m }", "expose", shared(aList)},
		{"{expose: *l }", "expose", shared(aList)},
		{"{expose: [*n ]}", "expose", aList},
		{"{expose: null}", "expose", there},
		{"{image: x}", "image", Part{}},
	} {
		s, _ := readOne(t, before+c.service+"}\n").Service("a")
		if got := s.Part(c.name); got != c.want {
			t.Errorf("%s: at %q %+v, not %+v", c.service, c.name, got, c.want)
		}
	}
}

func TestPartAt(t *testing.T) {
	const text = "x: [&n 2, &m {deploy: {mode: global}}]\nservices: {a: {<<: *m , scale: *n , image: &i x}, b/c: &b {scale: 1}, d: }\n"
	for pointer, want := range map[string]bool{
		"": false, "/services": false, "/services/new": false, "/services/new/scale": false, "/other": false,
		"/services/a": false, "/services/a/expose": false, "/services/a/scale": true, "/services/a/deploy": true, "/services/a/deploy/replicas": true, "/services/a/deploy/mode": true,
		"/services/b~1c": true, "/services/b~1c/expose": true, "/services/d": false, "/services/d/expose": false,
	} {
		if got := readOne(t, text).PartAt(pointer); got.Shared != want || got.Reset {
			t.Errorf("%s: %+v", pointer, got)
		}
	}
	for text, want := range map[string]bool{"include: [o.yaml]\n": false, "&r {include: [o.yaml]}\n": true, "services: &s {}\n": true, "services: &s\n": true, "services:\n": false} {
		if got := readOne(t, text).PartAt("/services/new"); got.Shared != want || got.Reset {
			t.Errorf("%sa new service: %+v", text, got)
		}
	}
}

// A part that is reset is found where a change would be made, and counts for nothing else.
func TestResetParts(t *testing.T) {
	reset, shared := Part{There: true, Reset: true}, Part{There: true, Reset: true, Shared: true}
	f := readOne(t, "services: {a: !reset {image: x}, b: !reset &b {image: x}, c: *b , d: {image: x, expose: !reset [80], ports: !reset ['81'], scale: !reset 2, deploy: {mode: !reset global, replicas: !reset 2}}}\n")
	for pointer, want := range map[string]Part{
		"/services/a": reset, "/services/a/expose": reset, "/services/b": shared, "/services/c/deploy/mode": shared,
		"/services/d": {There: true, Map: true}, "/services/d/expose": reset, "/services/d/ports": reset, "/services/d/scale": reset, "/services/d/deploy": {There: true, Map: true}, "/services/d/deploy/mode": reset, "/services/d/deploy/replicas": reset,
		"/services/e": {There: true, Map: true},
	} {
		if got := f.PartAt(pointer); got != want {
			t.Errorf("%s: %+v, not %+v", pointer, got, want)
		}
	}
	d, ok := f.Service("d")
	if f.ServiceCount() != 1 || !ok || d.PortCount() != 0 || d.Mode().Stated || d.DeployReplicas().Stated || d.Scale().Stated {
		t.Errorf("%d services, %+v", f.ServiceCount(), d)
	}
	if _, there := f.Service("a"); there {
		t.Error("a service that is reset is there")
	}
	f = readOne(t, "include: [o.yaml]\nservices: !reset {a: {image: x}}\n")
	if f.ServiceCount() != 0 || f.PartAt("/services/a") != reset || f.PartAt("/services") != reset {
		t.Errorf("%d services in %+v", f.ServiceCount(), f.ServicesPart())
	}
}

// Where a merge key brings in what !reset has made room for, the service has the merged
// value, and a change there would still meet the tag.
func TestResetBesideAMerge(t *testing.T) {
	const text = "x-d: &d {scale: 3, expose: [83], deploy: {mode: global}}\nx-s: &s {b: {image: x}}\n" +
		"services: {a: {<<: *d , scale: !reset 1, expose: !reset [81], deploy: !reset {mode: replicated}, build: {<<: {target: t}, target: !reset u}, environment: {<<: {K: v}, K: !reset w}}, <<: *s , b: !reset {image: y}}\n"
	f := readOne(t, text)
	a, _ := f.Service("a")
	if a.Scale().Value != 3 || !a.Scale().Shared || a.Mode().Text != "global" || !a.Shows(83) || a.PortCount() != 1 || a.Build().Target.Text != "t" || a.Environment()[0].Text.Reveal() != "v" {
		t.Errorf("%+v", a)
	}
	reset := Part{There: true, Reset: true}
	for _, name := range []string{"scale", "expose", "deploy"} {
		if got := a.Part(name); got != reset {
			t.Errorf("%s: %+v", name, got)
		}
	}
	if b, ok := f.Service("b"); !ok || b.Image().Text != "x" || f.ServiceCount() != 2 {
		t.Errorf("the merged service: %+v", b)
	}
	for _, pointer := range []string{"/services/a/scale", "/services/a/deploy", "/services/a/deploy/mode", "/services/a/deploy/replicas", "/services/b", "/services/b/scale"} {
		if got := f.PartAt(pointer); got != reset {
			t.Errorf("%s: %+v", pointer, got)
		}
	}
	f = readOne(t, "<<: {services: {a: {image: x}}}\nservices: !reset {b: {image: x}}\n")
	if _, ok := f.Service("a"); !ok || f.ServiceCount() != 1 || f.PartAt("/services/a") != reset || f.ServicesPart() != reset {
		t.Errorf("merged services: %d, %+v", f.ServiceCount(), f.ServicesPart())
	}
}

// A tag inside a part with !override is a finding at each place that is looked at, and
// nowhere else.
func TestTagsInsideOverride(t *testing.T) {
	const x = "x: [&r !reset 1, &d {scale: !reset 1}, &o !override {replicas: !reset 1}]\nservices: "
	for text, pointer := range map[string]string{
		"{a: !override {image: !reset x}}":                                                "/services/a/image",
		"{a: !override {image: !override x}}":                                             "/services/a/image",
		"{a: !override {image: !other x}}":                                                "/services/a/image",
		"{a: !override {healthcheck: !reset {}}}":                                         "/services/a",
		"{a: !override {scale: *r }}":                                                     "/services/a/scale",
		"{a: !override {<<: *d }}":                                                        "/services/a/scale",
		"{a: !override {<<: [*d , {scale: 1}]}}":                                          "/services/a/scale",
		"{a: {deploy: *o }}":                                                              "/services/a/deploy/replicas",
		"{a: {deploy: !override {mode: !reset global}}}":                                  "/services/a/deploy/mode",
		"{a: {expose: !override [80, !reset 81]}}":                                        "/services/a/expose/1",
		"{a: {ports: !override [{target: !reset 80}]}}":                                   "/services/a/ports/0/target",
		"{a: {env_file: !override [!reset a]}}":                                           "/services/a/env_file/0",
		"{a: {environment: !override {A: !reset b}}}":                                     "/services/a/environment",
		"{a: {environment: !override [!reset A=b]}}":                                      "/services/a/environment",
		"{a: {build: !override {context: !reset x}}}":                                     "/services/a/build/context",
		"{a: {build: {args: !override {A: !reset b}}}}":                                   "/services/a/build/args",
		"!override {a: !reset {image: x}}":                                                "/services/a",
		"{a: !override {image: x, healthcheck: {test: !reset x}, build: {no: !reset x}}}": "",
		"{a: {image: !override x, scale: !reset 1}}":                                      "",
	} {
		f, found, _ := Read("", []byte(x+text+"\n"))
		if pointer == "" {
			if f == nil {
				t.Errorf("%s: %s", text, found.Text())
			}
			continue
		}
		if f != nil || len(found) != 1 || found[0].Pointer != pointer || found[0].Message != words[tagInOverride].message {
			t.Errorf("%s: %s", text, found.Text())
		}
	}
}
