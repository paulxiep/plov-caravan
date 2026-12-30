package caravan_test

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan"
)

// The tests here hold the public call to the files of the format from before there was a
// version. The list beside each file has what became of its keys and values, and never the
// missing version, which the call reports as well.

const versionMissing = "definition.version-missing"

// listed reads the list beside a file of the old format, each finding as it stands there: a
// code, a tab and a pointer.
func listed(t *testing.T, name string) []string {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for line := range strings.Lines(string(data)) {
		if line = strings.TrimSuffix(line, "\n"); !strings.HasPrefix(line, "#") {
			out = append(out, line)
		}
	}
	return out
}

// asListed writes diagnostics in the form of a list.
func asListed(ds caravan.Diagnostics) []string {
	var out []string
	for _, d := range ds {
		out = append(out, d.Code+"\t"+d.Pointer)
	}
	return out
}

func sameLines(got, want []string) bool {
	return slices.Equal(slices.Sorted(slices.Values(got)), slices.Sorted(slices.Values(want)))
}

// givesItsList loads a file of the old format and requires its list and the missing
// version, each as many times as it is there, and no value. A longer answer is cut, and none
// of these files is near that: a cut one would have the notice, which no list has.
func givesItsList(t *testing.T, input, list string) {
	t.Helper()
	data, err := os.ReadFile(input)
	if err != nil {
		t.Fatal(err)
	}
	passed := bytes.Clone(data)
	d, ds := caravan.LoadDefinition(caravan.Document{Name: input, Bytes: passed})
	if d != nil {
		t.Errorf("%s: it gives a definition", input)
	}
	want := append(listed(t, list), versionMissing+"\t")
	if got := asListed(ds); !sameLines(got, want) {
		t.Errorf("%s: the call reports\n%s\nand the list is\n%s", input, strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if after, err := os.ReadFile(input); err != nil || !bytes.Equal(after, data) || !bytes.Equal(passed, data) {
		t.Errorf("%s: the file or its bytes were changed, %v", input, err)
	}
}

// formerFixtures returns the names of the files of the old format, without their endings.
func formerFixtures(t *testing.T) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(filepath.Join("testdata", "fate"), func(name string, e fs.DirEntry, err error) error {
		if stem, ok := strings.CutSuffix(name, ".yaml"); ok && err == nil {
			out = append(out, stem)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(out) < 216 {
		t.Fatalf("only %d files of the old format", len(out))
	}
	return out
}

func TestLoadFormerFixtures(t *testing.T) {
	for _, name := range formerFixtures(t) {
		givesItsList(t, name+".yaml", name+".expect")
	}
}

// TestLoadFormerDefinitions has the two whole definitions that the old format was used
// with, in both line ends.
func TestLoadFormerDefinitions(t *testing.T) {
	root := filepath.Join("internal", "resolve", "testdata", "unversioned")
	for _, name := range []string{"invoice-parse-bootstrap", "invoice-parse-two-seams"} {
		list := filepath.Join(root, name+".expect")
		if len(listed(t, list)) == 0 {
			t.Errorf("%s lists nothing", list)
		}
		givesItsList(t, filepath.Join(root, name+".yaml"), list)
		givesItsList(t, filepath.Join(root, "crlf", name+".yaml"), list)
	}
}

// TestLoadKeptKeys: keys that both formats have, and keys of 0.1 alone, in a file that
// states no version. Nothing is said of them, so the missing version is all there is.
func TestLoadKeptKeys(t *testing.T) {
	for _, name := range []string{"old-keys", "new-keys", "secret-with-name", "secret-with-id"} {
		data, err := os.ReadFile(filepath.Join("testdata", "fate", "kept", name+".yaml"))
		if err != nil {
			t.Fatal(err)
		}
		if d, ds := loadText(string(data)); d != nil || len(ds) != 1 || ds[0].Code != versionMissing || ds[0].Pointer != "" {
			t.Errorf("%s: a definition: %t, diagnostics %+v", name, d != nil, ds)
		}
	}
}

// TestLoadFargateMapOfOne: a fargate target whose map lists one of two entries. What is said
// of the profile depends on whether the target states one. The entry left out was never
// deployed and is not now, so nothing is said of it, though it uses a resource.
func TestLoadFargateMapOfOne(t *testing.T) {
	const text = "name: shop\nentries: { api: { uses: [ jobs ] }, worker: { uses: [ jobs ] } }\nresources: { jobs: { type: queue } }\n" +
		"targets: { prod: { runtime: fargate, region: r, backend: { bucket: b, lock_table: l }, PROFILE entries: { api: container } } }\n"
	const missing, renamed = versionMissing + "\t", "fate.value-renamed\t/targets/prod/runtime"
	for _, c := range []struct{ profile, finding, says string }{
		{"", "fate.default-changed\t/targets/prod", "caravan-poc"},
		{"aws_profile: '',", "fate.default-changed\t/targets/prod", "caravan-poc"},
		{"aws_profile: dev,", "fate.dropped\t/targets/prod/aws_profile", "AWS_PROFILE"},
	} {
		d, ds := loadText(strings.Replace(text, "PROFILE", c.profile, 1))
		want := []string{missing, renamed, c.finding}
		if c.profile == "aws_profile: ''," { // the key goes as well, though it holds nothing
			want = append(want, "fate.dropped\t/targets/prod/aws_profile")
		}
		if got := asListed(ds); d != nil || !sameLines(got, want) {
			t.Errorf("%q: a definition: %t, diagnostics %q, want %q", c.profile, d != nil, got, want)
		}
		for _, f := range ds {
			if strings.Contains(f.Message+f.Hint, "worker") {
				t.Errorf("%q: the entry left out is spoken of in %+v", c.profile, f)
			}
			if f.Code+"\t"+f.Pointer == c.finding && !strings.Contains(f.Message+f.Hint, c.says) {
				t.Errorf("%q: %+v does not say %q", c.profile, f, c.says)
			}
			if f.Code == "fate.value-renamed" && f.Hint != `write "aws"` {
				t.Errorf("%q: %+v", c.profile, f)
			}
		}
	}
}

// TestLoadFormerIsCut: resources that each have a "kind", around the most that one call
// returns. The missing version is never what is cut, and nor does a cut answer have a value.
func TestLoadFormerIsCut(t *testing.T) {
	const cut = "definition.findings-cut"
	for _, c := range []struct {
		resources, diagnostics int
		notice                 string
	}{
		{98, 99, ""}, {99, 100, ""}, {100, 100, "2 more findings are not shown"}, {101, 100, "3 more findings are not shown"},
	} {
		text := "resources:\n"
		for i := range c.resources {
			text += fmt.Sprintf("  r%03d: { type: cache, kind: redis }\n", i)
		}
		d, ds := loadText(text)
		count, notice := map[string]int{}, ""
		for _, f := range ds {
			if count[f.Code]++; f.Code == cut {
				notice = f.Message
			}
		}
		notices := 0
		if c.notice != "" {
			notices = 1
		}
		if d != nil || !ds.HasErrors() || len(ds) != c.diagnostics || notice != c.notice {
			t.Errorf("%d resources: a definition: %t, %d diagnostics with the notice %q, want %d with %q", c.resources, d != nil, len(ds), notice, c.diagnostics, c.notice)
		}
		if count[versionMissing] != 1 || count[cut] != notices || count["fate.renamed"] != c.diagnostics-1-notices {
			t.Errorf("%d resources: %v", c.resources, count)
		}
	}
}
