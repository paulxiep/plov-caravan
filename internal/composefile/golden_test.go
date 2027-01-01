package composefile

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
)

// With -update the test writes the goldens and does not compare.
var update = flag.Bool("update", false, "write the goldens of testdata/compose")

const fixtureDir = "../../testdata/compose"

// fixtures returns the compose files under testdata/compose by name.
func fixtures(t testing.TB) map[string][]byte {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(fixtureDir, "*.yaml"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("no fixtures: %v", err)
	}
	files := map[string][]byte{}
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		files[strings.TrimSuffix(filepath.Base(path), ".yaml")] = data
	}
	return files
}

func names(files map[string][]byte) []string {
	var out []string
	for name := range files {
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}

// TestGoldens reads every file of the folder and compares what is read with its golden.
func TestGoldens(t *testing.T) {
	files := fixtures(t)
	for _, name := range names(files) {
		file, found, _ := Read(name+".yaml", files[name])
		if refused := strings.HasPrefix(name, "refused-"); refused == (len(found) == 0) {
			t.Errorf("%s: %d findings", name, len(found))
		}
		got := render(file, found)
		path := filepath.Join(fixtureDir, "golden", name+".txt")
		if *update {
			if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		want, err := os.ReadFile(path)
		if err != nil {
			t.Errorf("%v; run this test with -update to write it. It would hold:\n%s", err, got)
			continue
		}
		if got != string(want) {
			t.Errorf("%s differs from its golden. Read:\n%s\nWanted:\n%s", name, got, want)
		}
	}
	goldens, err := filepath.Glob(filepath.Join(fixtureDir, "golden", "*"))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range goldens {
		if files[strings.TrimSuffix(filepath.Base(path), ".txt")] == nil {
			t.Errorf("%s is the golden of no file", path)
		}
	}
}

// render writes what was read as lines. Of an environment entry it shows the name, the
// form and the kind, and never the text.
func render(f *File, found diag.Diagnostics) string {
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	for _, d := range found {
		line("%d:%d %s %q", d.Line, d.Column, d.Code, d.Pointer)
		line("  %s", d.Message)
		line("  hint: %s", d.Hint)
	}
	if f == nil {
		return b.String()
	}
	if at, ok := f.Include(); ok {
		line("include %s", place(at))
	}
	for _, s := range f.Services() {
		name := ""
		if s.NameShared() {
			name = " name shared"
		}
		line("service %q %s%s", s.Name(), place(s.At()), name)
		for _, k := range s.Keys() {
			line("  key %s %d:%d", k.Name, k.At.Line, k.At.Column)
		}
		if at, ok := s.Extends(); ok {
			line("  extends %s", place(at))
		}
		if image := s.Image(); image.Stated {
			line("  image %s", text(image))
		}
		if build := s.Build(); build.Form != BuildAbsent {
			line("  build %s %s", map[BuildForm]string{BuildContext: "context", BuildMap: "map"}[build.Form], place(build.At))
			for _, part := range []struct {
				name string
				is   Scalar
			}{{"context", build.Context}, {"dockerfile", build.Dockerfile}, {"target", build.Target}} {
				if part.is.Stated {
					line("    %s %s", part.name, text(part.is))
				}
			}
			for _, c := range build.AdditionalContexts {
				line("    additional context %q %s", c.Name, text(c.Value))
			}
			for _, a := range build.Args {
				line("    arg %q %d:%d", a.Name, a.At.Line, a.At.Column)
			}
		}
		for _, e := range s.EnvFiles() {
			line("  env_file %s required %s", text(e.Path), []string{"yes", "no", "not settled"}[e.Required])
		}
		for _, e := range s.Environment() {
			line("  environment %q %s %s %s %s", e.Name, e.Form, e.Operator, e.Kind, place(e.At))
		}
		for _, p := range s.Ports() {
			is := "not settled"
			if p.Settled {
				is = fmt.Sprintf("%d-%d/%s", p.From, p.To, p.Protocol)
			}
			line("  port %s from %s %s%s", is, []string{"ports", "expose"}[p.Source], place(p.At), shared(p.Shared))
		}
		if len(s.Ports()) > 0 {
			only, one := s.OnlyPort()
			reason, _, open := s.PortsOpen()
			line("    only %d %t, open %t %s", only, one, open, reasons[reason])
		}
		r := s.Replicas()
		line("  replicas %s %d %s %s%s", states[r.State], r.Count, reasons[r.Reason], place(r.At), shared(r.Shared))
	}
	return b.String()
}

var states = map[ReplicasState]string{
	ReplicasUnsettled: "unsettled", ReplicasOne: "one", ReplicasOther: "other", ReplicasNotStated: "not stated",
}

var reasons = map[Reason]string{
	ReasonNone: "-", ReasonVariable: "variable", ReasonGlobal: "global", ReasonMode: "mode",
	ReasonBothStated: "both stated", ReasonExtends: "extends", ReasonInclude: "include",
}

func place(p Place) string {
	if p.Key == p.Value {
		return fmt.Sprintf("%d:%d", p.Key.Line, p.Key.Column)
	}
	return fmt.Sprintf("%d:%d value %d:%d", p.Key.Line, p.Key.Column, p.Value.Line, p.Value.Column)
}

func text(s Scalar) string {
	return fmt.Sprintf("%q literal %t %s%s", s.Text, s.Literal, place(s.At), shared(s.Shared))
}

func shared(is bool) string {
	if is {
		return " shared"
	}
	return ""
}
