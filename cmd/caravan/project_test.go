package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestThroughALink: where link leads to the directory sub/app/child, link/.. is sub/app. The
// compose file and the source tree are those of the definition that was read there, and not
// those beside the link, which are of another project and would pass.
func TestThroughALink(t *testing.T) {
	onLinux(t)
	const (
		through = "link/../caravan.yaml" // filepath.Join would shorten it
		plain   = "sub/app/caravan.yaml"
		other   = "services: {worker: {image: x}}\n"
	)
	stating := func(compose string) string {
		return strings.Replace(shop, "name: shop\n", "name: shop\ncompose: "+compose+"\n", 1)
	}
	inSource := func(definition string) string { return strings.Replace(definition, "path: .", "path: src", 1) }
	for _, c := range []struct {
		name, definition string
		wrong, right     map[string]string // below sub/app
		beside           map[string]string // beside the link
		code             string
	}{
		{"a compose file that is found", shop,
			map[string]string{"compose.yaml": other}, map[string]string{"compose.yaml": composeOfShop},
			map[string]string{"compose.yaml": composeOfShop}, "compose.service-missing"},
		{"a compose file that is stated", stating("deploy.yaml"),
			map[string]string{"deploy.yaml": other}, map[string]string{"deploy.yaml": composeOfShop},
			map[string]string{"deploy.yaml": composeOfShop}, "compose.service-missing"},
		{"a compose file that is stated through a link", stating("inner/../deploy.yaml"),
			map[string]string{"far/deploy.yaml": other}, map[string]string{"far/deploy.yaml": composeOfShop},
			map[string]string{"deploy.yaml": composeOfShop, "sub/app/deploy.yaml": composeOfShop}, "compose.service-missing"},
		{"a source tree", inSource(shop),
			map[string]string{"compose.yaml": composeOfShop}, map[string]string{"src/go.mod": "module web\n"},
			map[string]string{"compose.yaml": composeOfShop, "src/go.mod": "module web\n"}, "source.path-missing"},
		{"a file called infra", shop,
			map[string]string{"infra": "a file", "compose.yaml": other}, map[string]string{"compose.yaml": composeOfShop},
			map[string]string{"infra/other": "", "compose.yaml": composeOfShop}, "compose.service-missing"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			put := func(below string, files map[string]string) {
				for name, text := range files {
					write(t, filepath.Join(dir, below), name, text)
				}
			}
			for _, d := range []string{"sub/app/child", "sub/app/far/child"} {
				if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			link(t, "sub/app/child", filepath.Join(dir, "link"))
			link(t, "far/child", filepath.Join(dir, "sub/app/inner"))
			put("", c.beside)
			put("sub/app", c.wrong)
			write(t, dir, plain, c.definition)
			t.Chdir(dir)
			for _, config := range []string{plain, through} {
				if found := judgedBy(t, config); len(found) != 1 || found[0].Code != c.code {
					t.Errorf("%s: got %+v, want %s", config, found, c.code)
				}
				if got := called(runSpec, "--config", config); got.stdout != "" || got.code != 1 || !strings.Contains(got.stderr, c.code) {
					t.Errorf("%s: spec gives %+v", config, got)
				}
			}
			put("sub/app", c.right)
			if got, want := specIn(t, through), specIn(t, plain); got != want {
				t.Errorf("through the link spec prints\n%s\nand else\n%s", got, want)
			}
			for _, config := range []string{plain, through} {
				if found := judgedBy(t, config); len(found) > 0 {
					t.Errorf("%s, put right: %+v", config, found)
				}
			}
		})
	}
}

// A regular file cannot be opened as a directory, however the definition is named.
func TestComposePathEndingInDirectory(t *testing.T) {
	onLinux(t)
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.Mkdir("sub", 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "compose.yaml", composeOfShop)
	for _, suffix := range []string{"/", "/.", ""} {
		write(t, dir, "caravan.yaml", shop+"compose: compose.yaml"+suffix+"\n")
		for _, config := range []string{"caravan.yaml", "sub/../caravan.yaml"} {
			found := judgedBy(t, config)
			if suffix == "" {
				if len(found) != 0 {
					t.Errorf("%s: got %+v", config, found)
				}
				specIn(t, config)
				continue
			}
			if len(found) != 1 || found[0].Code != "cli.file-unreadable" || found[0].Pointer != "/compose" || found[0].Severity != "error" {
				t.Errorf("%s, suffix %q: got %+v", config, suffix, found)
			}
			if got := called(runSpec, "--config", config); got.code != 1 || got.stdout != "" || !strings.Contains(got.stderr, "cli.file-unreadable") {
				t.Errorf("%s, suffix %q: spec gives %+v", config, suffix, got)
			}
		}
	}
}

// TestNamedPipe: a named pipe in the place of a file is a finding. To open one waits for a
// writer, so each command is a process that is ended when it waits.
func TestNamedPipe(t *testing.T) {
	onLinux(t)
	stated := strings.Replace(shop, "name: shop\n", "name: shop\ncompose: deploy.yaml\n", 1)
	for _, c := range []struct{ name, pipe, definition string }{
		{"found beside the definition", "infra/docker-compose.yaml", shop},
		{"stated by the definition", "deploy.yaml", stated},
		{"the definition", "caravan.yaml", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			write(t, dir, "compose.yaml", composeOfShop) // never reached
			if c.definition != "" {
				write(t, dir, "caravan.yaml", c.definition)
			}
			pipe := filepath.Join(dir, c.pipe)
			if err := os.MkdirAll(filepath.Dir(pipe), 0o755); err != nil {
				t.Fatal(err)
			}
			if out, err := exec.Command("mkfifo", pipe).CombinedOutput(); err != nil {
				t.Fatalf("mkfifo: %v: %s", err, out)
			}
			for _, command := range []string{"validate", "check", "spec"} {
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, os.Args[0], command)
				cmd.Dir = dir
				cmd.Env = append(os.Environ(), "CARAVAN_TEST_RUN_MAIN=1", "GORACE=atexit_sleep_ms=0")
				var out, errs bytes.Buffer
				cmd.Stdout, cmd.Stderr = &out, &errs
				_ = cmd.Run() // the exit status says it
				if ctx.Err() != nil {
					t.Fatalf("%s waits for the pipe", command)
				}
				said := errs.String()
				if code := cmd.ProcessState.ExitCode(); code != 1 || out.Len() > 0 ||
					strings.Count(said, "cli.file-unreadable") != 1 || !strings.Contains(said, c.pipe+`" is a named pipe`) {
					t.Errorf("%s: exit %d, %q, %q", command, code, out.String(), said)
				}
			}
		})
	}
}
