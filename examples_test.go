package caravan_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/paulxiep/caravan"
)

// exampleFile reads a file of one of the examples.
func exampleFile(t *testing.T, dir, name string) caravan.Document {
	t.Helper()
	path := filepath.Join(dir, name)
	text, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return caravan.Document{Name: path, Bytes: text}
}

// The examples are what a new user copies first, so each has to pass on every target it has
// and start as it is: public images and nothing to build.
func TestExamplesAreValid(t *testing.T) {
	entries, err := os.ReadDir("examples")
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		checked++
		dir := filepath.Join("examples", entry.Name())
		t.Run(entry.Name(), func(t *testing.T) {
			d, found := caravan.LoadDefinition(exampleFile(t, dir, "caravan.yaml"))
			if d == nil || len(found) != 0 {
				t.Fatalf("loading:\n%s", found.Text())
			}
			compose := exampleFile(t, dir, "compose.yaml")
			for target := range d.Targets {
				found, err := caravan.Validate(context.Background(), caravan.Inputs{
					Definition: d, Target: target, Compose: &compose, Source: os.DirFS(dir),
				})
				if err != nil {
					t.Fatalf("target %q: %v", target, err)
				}
				if len(found) != 0 {
					t.Errorf("target %q:\n%s", target, found.Text())
				}
			}
			var file struct {
				Services map[string]struct {
					Image string `yaml:"image"`
					Build any    `yaml:"build"`
				} `yaml:"services"`
			}
			if err := yaml.Unmarshal(compose.Bytes, &file); err != nil {
				t.Fatal(err)
			}
			if len(file.Services) == 0 {
				t.Error("the compose file has no service")
			}
			for name, service := range file.Services {
				if service.Image == "" || service.Build != nil {
					t.Errorf("service %q has to state an image and no build", name)
				}
			}
		})
	}
	if checked == 0 {
		t.Fatal("there is no example")
	}
}

// A slip in a copied example has to be reported where it is, with what to write instead.
func TestExampleMistakesAreReported(t *testing.T) {
	dir := filepath.Join("examples", "db-and-queue")
	definition := exampleFile(t, dir, "caravan.yaml")
	compose := exampleFile(t, dir, "compose.yaml")

	t.Run("mistyped key", func(t *testing.T) {
		const right, wrong = "    uses: [db, jobs]", "    usess: [db, jobs]"
		before, after, ok := bytes.Cut(definition.Bytes, []byte(right))
		if !ok {
			t.Fatalf("the example has no line %q", right)
		}
		text := string(before) + wrong + string(after)
		_, found := caravan.LoadDefinition(caravan.Document{Name: definition.Name, Bytes: []byte(text)})
		if len(found) != 1 {
			t.Fatalf("want one finding, got:\n%s", found.Text())
		}
		got, line := found[0], bytes.Count(before, []byte("\n"))+1
		if got.Code != "definition.unknown-key" || got.Line != line || got.Column != 5 || got.Pointer != "/entries/api/usess" {
			t.Errorf("want definition.unknown-key at line %d, column 5, /entries/api/usess, got:\n%s (%s)", line, found.Text(), got.Pointer)
		}
		if !strings.Contains(got.Hint, `"uses"`) {
			t.Errorf("the hint does not name the key: %q", got.Hint)
		}
	})

	t.Run("missing service", func(t *testing.T) {
		d, found := caravan.LoadDefinition(definition)
		if d == nil {
			t.Fatalf("loading:\n%s", found.Text())
		}
		kept, _, ok := bytes.Cut(compose.Bytes, []byte("  worker:"))
		if !ok {
			t.Fatal("the compose file has no service of the worker")
		}
		found, err := caravan.Validate(context.Background(), caravan.Inputs{
			Definition: d,
			Compose:    &caravan.Document{Name: compose.Name, Bytes: kept},
			Source:     os.DirFS(dir),
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(found) != 1 {
			t.Fatalf("want one finding, got:\n%s", found.Text())
		}
		got := found[0]
		if got.Code != "compose.service-missing" || got.Pointer != "/entries/worker" {
			t.Errorf("want compose.service-missing at /entries/worker, got:\n%s (%s)", found.Text(), got.Pointer)
		}
		if !strings.Contains(got.Message, `it has "api"`) {
			t.Errorf("the message does not name the services that remain: %q", got.Message)
		}
	})
}
