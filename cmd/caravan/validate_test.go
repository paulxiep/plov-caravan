package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/resolve"
)

const (
	migratedProject  = "../../internal/resolve/testdata/migrated"
	unversionedFiles = "../../internal/resolve/testdata/unversioned"
)

// pinned reads a text that is written down. A checkout may have changed its line ends.
func pinned(t *testing.T, name ...string) string {
	t.Helper()
	return strings.ReplaceAll(string(contentOf(t, append([]string{"testdata"}, name...)...)), "\r\n", "\n")
}

// projectIn writes a project of a definition and, unless it is empty, a compose.yaml.
func projectIn(t *testing.T, definition, compose string) (config string) {
	t.Helper()
	dir := t.TempDir()
	write(t, dir, "caravan.yaml", definition)
	if compose != "" {
		write(t, dir, "compose.yaml", compose)
	}
	return filepath.Join(dir, "caravan.yaml")
}

// A definition with no fault, the same with a warning, and with an error, each beside
// composeOfShop.
const (
	shop = `caravan: "0.1"
name: shop
entries:
  web: {path: ., language: go}
targets:
  local: {runtime: docker-compose}
`
	warnedShop = `caravan: "0.1"
name: shop
entries:
  web: {path: ., language: kotlin}
seams:
  Billing: {callers: []}
targets:
  local: {runtime: docker-compose}
`
	failedShop = `caravan: "0.1"
name: shop
entries:
  web: {path: ., language: go}
  worker: {path: ., language: go}
targets:
  local: {runtime: docker-compose}
`
	composeOfShop = "services:\n  web: {image: example/web}\n  store: {image: example/store}\n"
)

// TestHelp pins the whole text of the help, and that it goes to standard output with exit 0.
func TestHelp(t *testing.T) {
	dir := t.TempDir()
	caravanHelp, validateHelp, specHelp := pinned(t, "help", "caravan.txt"), pinned(t, "help", "validate.txt"), pinned(t, "help", "spec.txt")
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"--help"}, caravanHelp},
		{[]string{"-h"}, caravanHelp},
		{[]string{"help"}, caravanHelp},
		{[]string{"validate", "--help"}, validateHelp},
		{[]string{"check", "-h"}, validateHelp},
		{[]string{"spec", "--help"}, specHelp},
	} {
		if got := runIn(t, dir, c.args...); got != (result{stdout: c.want}) {
			t.Errorf("%q: got %+v\nwant %s", c.args, got, c.want)
		}
	}
	oneLine := strings.Join(strings.Fields(specHelp), " ")
	for _, want := range []string{`The keys that "spec" printed in earlier releases are gone.`, "The output may change until the next version."} {
		if !strings.Contains(oneLine, want) {
			t.Errorf("the help of spec does not say %q", want)
		}
	}
}

// TestInvalidCommandLine: a command line that cannot be read gives exit 2, says what is wrong
// with it on standard error before the help, and opens no file: the directory is empty, and
// that is not what is said.
func TestInvalidCommandLine(t *testing.T) {
	dir := t.TempDir()
	caravanHelp := pinned(t, "help", "caravan.txt")
	for _, c := range []struct {
		args []string
		want string
	}{
		{nil, caravanHelp},
		{[]string{"validat"}, "caravan: unknown subcommand \"validat\"\n" + caravanHelp},
		{[]string{"validate", "--jsn"}, "caravan validate: flag provided but not defined: -jsn\n\n" + pinned(t, "help", "validate.txt")},
		{[]string{"spec", "shop.yaml"}, "caravan spec: unexpected argument \"shop.yaml\"; the definition is named with --config\n\n" + pinned(t, "help", "spec.txt")},
	} {
		if got := runIn(t, dir, c.args...); got != (result{stderr: c.want, code: 2}) {
			t.Errorf("%q: got %+v\nwant %s", c.args, got, c.want)
		}
	}

	t.Chdir(dir)
	for _, command := range []struct {
		name string
		run  func([]string, io.Writer, io.Writer) int
	}{{"validate", runValidate}, {"spec", runSpec}} {
		help := validateUsage
		if command.name == "spec" {
			help = specUsage
		}
		cases := []struct {
			says string
			args []string
		}{
			{"flag provided but not defined: -exclude", []string{"--exclude=x"}},
			{`unexpected argument "shop.yaml"; the definition is named with --config`, []string{"--target", "local", "shop.yaml"}},
			{`unexpected argument "shop.yaml"; the definition is named with --config`, []string{"shop.yaml", "--no-such-flag"}},
			{`unexpected argument ""; the definition is named with --config`, []string{""}},
			{`invalid value "" for flag -config: it names no file`, []string{"--config="}},
			{`invalid value "" for flag -config: it names no file`, []string{"--config", ""}},
			{`invalid value "" for flag -target: it names no target`, []string{"--target="}},
			{`invalid value "\xff" for flag -target: it is not UTF-8`, []string{"--target", "\xff"}},
			{"flag needs an argument: -target", []string{"--target"}},
			{"flag needs an argument: -config", []string{"--config"}},
		}
		if command.name == "spec" {
			cases = append(cases, struct {
				says string
				args []string
			}{"flag provided but not defined: -json", []string{"--json"}})
		}
		for _, c := range cases {
			want := result{stderr: "caravan " + command.name + ": " + c.says + "\n\n" + help, code: 2}
			if got := called(command.run, c.args...); got != want {
				t.Errorf("%s %q: got %+v\nwant %+v", command.name, c.args, got, want)
			}
		}
	}
}

// TestCheckIsValidate: the two names give the same bytes, as processes, for a project with no
// fault, one with a warning and one with an error, and what they give is right.
func TestCheckIsValidate(t *testing.T) {
	for _, c := range []struct {
		name, definition string
		text, asJSON     result
	}{
		{"clean", shop, result{stdout: "caravan.yaml is valid\n"}, result{stdout: `{"diagnostics":[]}` + "\n"}},
		{"warned", warnedShop,
			result{
				stdout: "caravan.yaml is valid\n",
				stderr: `caravan.yaml:4:18: warning: the entry "web" provides or calls a wagon, and Caravan has no SDK for the language "kotlin" [definition.language-no-sdk]` + "\n" +
					"  hint: " + noSDKHint + "\n",
			},
			result{stdout: `{"diagnostics":[{"code":"definition.language-no-sdk","column":18,"file":"caravan.yaml","hint":` + strconv.Quote(noSDKHint) + `,"line":4,` +
				`"message":"the entry \"web\" provides or calls a wagon, and Caravan has no SDK for the language \"kotlin\"","pointer":"/entries/web/language","severity":"warning"}]}` + "\n"}},
		{"failed", failedShop, result{code: 1}, result{code: 1}},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := filepath.Dir(projectIn(t, c.definition, composeOfShop))
			text, asJSON := runIn(t, dir, "validate"), runIn(t, dir, "validate", "--json")
			if other := runIn(t, dir, "check"); other != text {
				t.Errorf("check gives %+v\nand validate %+v", other, text)
			}
			if other := runIn(t, dir, "check", "--json"); other != asJSON {
				t.Errorf("check --json gives %+v\nand validate %+v", other, asJSON)
			}
			if c.name == "failed" {
				found := diagnosticsOf(t, asJSON)
				if len(found) != 1 || found[0].Code != "compose.service-missing" || text.stdout != "" || text.stderr != found[0].text() || text.code != 1 || asJSON.code != 1 {
					t.Errorf("got %+v\nand %+v", text, asJSON)
				}
				return
			}
			if text != c.text || asJSON != c.asJSON {
				t.Errorf("got %+v\nand %+v\nwant %+v\nand %+v", text, asJSON, c.text, c.asJSON)
			}
		})
	}
}

const noSDKHint = `the languages with an SDK are "python", "rust", "typescript", "javascript", "go", "java" and "scala"; code in another one serves and calls a wagon by the wagon's description`

// TestProcessGivesTheSame: what the tests call in their own process is what the command
// prints as a process of its own.
func TestProcessGivesTheSame(t *testing.T) {
	config, err := filepath.Abs(filepath.Join(migratedProject, "invoice-parse-two-seams.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for _, c := range []struct {
		name string
		run  func([]string, io.Writer, io.Writer) int
		args []string
	}{
		{"validate", runValidate, []string{"--config", config}},
		{"validate", runValidate, []string{"--config", config, "--json"}},
		{"spec", runSpec, []string{"--config", config, "--target", "dev-split-llm"}},
	} {
		if got, want := runIn(t, dir, append([]string{c.name}, c.args...)...), called(c.run, c.args...); got != want || want.code != 1 {
			t.Errorf("%s %q: the process gives %+v\nand the call %+v", c.name, c.args, got, want)
		}
	}
}

// missingFromFile is what is said of the entry of shop when the compose file has no service for
// it, up to the services that the file has.
const missingFromFile = `the entry "web" runs as a container on the target "local", and the compose file has no service of that id: it has %s`

// TestComposeFileIsFound: the compose file is looked for beside the definition and not in the
// current directory, under six names. Each name is taken before those after it.
func TestComposeFileIsFound(t *testing.T) {
	names := []string{"infra/docker-compose.yaml", "infra/docker-compose.yml", "docker-compose.yaml", "docker-compose.yml", "compose.yaml", "compose.yml"}
	elsewhere := t.TempDir()
	for _, name := range names {
		write(t, elsewhere, name, composeOfShop)
	}
	t.Chdir(elsewhere)
	for i, name := range names {
		dir := t.TempDir()
		write(t, dir, "caravan.yaml", shop)
		for j, later := range names[i:] {
			write(t, dir, later, fmt.Sprintf("services: {file-%d: {image: x}}\n", i+j))
		}
		found := judgedBy(t, filepath.Join(dir, "caravan.yaml"))
		if want := fmt.Sprintf(missingFromFile, fmt.Sprintf(`"file-%d"`, i)); len(found) != 1 || found[0].Code != "compose.service-missing" || found[0].Message != want {
			t.Errorf("%s: got %+v\nwant %q", name, found, want)
		}
		// What is wrong in the file is said of it by its path.
		write(t, dir, name, "services: [\n")
		found = judgedBy(t, filepath.Join(dir, "caravan.yaml"))
		if at := filepath.Join(dir, filepath.FromSlash(name)); len(found) != 1 || found[0].Code != "compose.syntax" || found[0].File != at {
			t.Errorf("%s: got %+v\nwant compose.syntax in %s", name, found, at)
		}
	}

	// None beside the definition is none, whatever the current directory has.
	found := judgedBy(t, projectIn(t, shop, ""))
	if len(found) != 1 || found[0].Code != "compose.required" {
		t.Errorf("with no compose file: %+v", found)
	}
	// A file where the directory infra belongs holds nothing.
	config := projectIn(t, shop, composeOfShop)
	write(t, filepath.Dir(config), "infra", "a file")
	if found := judgedBy(t, config); len(found) > 0 {
		t.Errorf("beside a file called infra: %+v", found)
	}
}

// TestFromAnotherDirectory: the process finds the project of a relative --config, and names
// its files from the current directory.
func TestFromAnotherDirectory(t *testing.T) {
	top := t.TempDir()
	write(t, top, "here/compose.yaml", "services: {other: {image: x}}\n")
	write(t, top, "app/caravan.yaml", shop)
	write(t, top, "app/infra/docker-compose.yaml", composeOfShop)
	config := filepath.Join("..", "app", "caravan.yaml")
	if got := runIn(t, filepath.Join(top, "here"), "validate", "--config", config); got != (result{stdout: config + " is valid\n"}) {
		t.Errorf("got %+v", got)
	}
}

// TestDeletedService: once the service of an entry is deleted, the services that remain are
// named.
func TestDeletedService(t *testing.T) {
	config := projectIn(t, shop, "services:\n  web: {image: a}\n  store: {image: b}\n  mail: {image: c}\n")
	if found := judgedBy(t, config); len(found) > 0 {
		t.Fatalf("before: %+v", found)
	}
	write(t, filepath.Dir(config), "compose.yaml", "services:\n  store: {image: b}\n  mail: {image: c}\n")
	found := judgedBy(t, config)
	want := printed{
		Code: "compose.service-missing", File: config, Line: 4, Column: 3, Pointer: "/entries/web", Severity: "error",
		Message: fmt.Sprintf(missingFromFile, `"store" and "mail"`),
		Hint:    "declare a service of that id in the compose file",
	}
	if len(found) != 1 || found[0] != want {
		t.Errorf("got %+v\nwant %+v", found, want)
	}
}

// TestStatedComposeFile: "compose" names the file from the directory of the definition, and no
// other is looked for. One that cannot be read is said at the key.
func TestStatedComposeFile(t *testing.T) {
	stated := strings.Replace(shop, "name: shop\n", "name: shop\ncompose: deploy/app.yaml\n", 1)
	t.Chdir(t.TempDir())
	config := projectIn(t, stated, "services: {other: {image: x}}\n")
	dir := filepath.Dir(config)
	at := filepath.Join(dir, "deploy", "app.yaml")
	unreadable := func(problem string) printed {
		return printed{
			Code: "cli.file-unreadable", File: config, Line: 3, Column: 1, Pointer: "/compose", Severity: "error",
			Message: fmt.Sprintf("the compose file %q %s", at, problem),
			Hint:    `"compose" is the path of the compose file from the directory of the definition`,
		}
	}
	look := func(what string, want ...printed) {
		t.Helper()
		if found := judgedBy(t, config); !slices.Equal(found, want) {
			t.Errorf("%s: got %+v\nwant %+v", what, found, want)
		}
		if got := called(runSpec, "--config", config); len(want) > 0 && (got.stdout != "" || got.stderr != want[0].text() || got.code != 1) {
			t.Errorf("%s: spec gives %+v", what, got)
		}
	}
	look("missing", unreadable("is not there"))
	if err := os.MkdirAll(at, 0o755); err != nil {
		t.Fatal(err)
	}
	look("a directory", unreadable("is a directory"))
	if err := os.Remove(at); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "deploy/app.yaml", composeOfShop)
	look("there")
	if err := os.RemoveAll(filepath.Join(dir, "deploy")); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "deploy", "a file")
	if found := judgedBy(t, config); len(found) != 1 || found[0].Code != "cli.file-unreadable" || found[0].Pointer != "/compose" {
		t.Errorf("below a file: %+v", found)
	}
}

// TestUnreadableFiles has links that lead to themselves, which not even the superuser can
// open.
func TestUnreadableFiles(t *testing.T) {
	onLinux(t)
	config := projectIn(t, shop, "")
	dir := filepath.Dir(config)
	link(t, "docker-compose.yml", filepath.Join(dir, "docker-compose.yml"))
	write(t, dir, "compose.yaml", composeOfShop) // never reached
	want := printed{
		Code: "cli.file-unreadable", Severity: "error",
		Message: fmt.Sprintf("the compose file %q cannot be read", filepath.Join(dir, "docker-compose.yml")),
		Hint:    `a compose file is looked for under this name; the key "compose" of the definition names another one`,
	}
	if found := judgedBy(t, config); len(found) != 1 || found[0] != want {
		t.Errorf("found beside the definition: %+v\nwant %+v", found, want)
	}

	write(t, dir, "caravan.yaml", strings.Replace(shop, "name: shop\n", "compose: docker-compose.yml\nname: shop\n", 1))
	want.File, want.Line, want.Column, want.Pointer = config, 2, 1, "/compose"
	want.Hint = `"compose" is the path of the compose file from the directory of the definition`
	if found := judgedBy(t, config); len(found) != 1 || found[0] != want {
		t.Errorf("stated: %+v\nwant %+v", found, want)
	}

	loop := filepath.Join(dir, "loop.yaml")
	link(t, "loop.yaml", loop)
	if found := judgedBy(t, loop); len(found) != 1 || found[0] != unreadableDefinition(loop, "cannot be read") {
		t.Errorf("the definition: %+v", found)
	}
}

func unreadableDefinition(config, problem string) printed {
	return printed{
		Code: "cli.file-unreadable", Severity: "error",
		Message: fmt.Sprintf("the definition %q %s", config, problem),
		Hint:    "run the command in the directory of caravan.yaml, or name the file with --config",
	}
}

// TestDefinitionFile: a definition that is not there, that is a directory, or that is over the
// limit of 4 MiB is a finding, and nothing else is said.
func TestDefinitionFile(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	if got, want := called(runValidate), (result{stderr: unreadableDefinition("caravan.yaml", "is not there").text(), code: 1}); got != want {
		t.Errorf("with no definition: got %+v\nwant %+v", got, want)
	}
	if found := judgedBy(t, dir); len(found) != 1 || found[0] != unreadableDefinition(dir, "is a directory") {
		t.Errorf("a directory: %+v", found)
	}
	write(t, dir, "compose.yaml", composeOfShop)
	const limit = 4 << 20
	comment := func(size int) string { return shop + "#" + strings.Repeat("x", size-len(shop)-2) + "\n" }
	for _, c := range []struct {
		size int
		want []string
	}{
		{limit, nil},
		{limit + 1, []string{"definition.too-large"}},
		{3 * limit, []string{"definition.too-large"}}, // more than the command reads
	} {
		text := comment(c.size)
		if len(text) != c.size {
			t.Fatalf("the text has %d bytes, want %d", len(text), c.size)
		}
		write(t, dir, "caravan.yaml", text)
		var got []string
		for _, p := range judgedBy(t, "caravan.yaml") {
			got = append(got, p.Code)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%d bytes: got %q, want %q", c.size, got, c.want)
		}
	}
}

// TestLargeComposeFile: a compose file over the limit of 4 MiB is a finding in that file, also one
// of which the command reads only a part.
func TestLargeComposeFile(t *testing.T) {
	for _, mib := range []int{4, 9} {
		config := projectIn(t, shop, composeOfShop+"#"+strings.Repeat("x", mib<<20)+"\n")
		found := judgedBy(t, config)
		if len(found) != 1 || found[0].Code != "compose.syntax" || found[0].File != filepath.Join(filepath.Dir(config), "compose.yaml") || !strings.Contains(found[0].Message, "larger than 4 MiB") {
			t.Errorf("%d MiB and more: got %+v", mib, found)
		}
	}
}

// expectFile reads the findings that are written down for a definition of the earlier format,
// and adds the one of every file that states no version.
func expectFile(t *testing.T, name string) []string {
	t.Helper()
	want := []string{"definition.version-missing "}
	for line := range strings.Lines(string(contentOf(t, unversionedFiles, name+".expect"))) {
		if line = strings.TrimSpace(line); !strings.HasPrefix(line, "#") {
			code, pointer, _ := strings.Cut(line, "\t")
			want = append(want, code+" "+pointer)
		}
	}
	slices.Sort(want)
	return want
}

// TestUnversionedDefinitions: two real definitions from before the format had a version, in both
// line ends, and what each became.
func TestUnversionedDefinitions(t *testing.T) {
	for name, count := range map[string]int{"invoice-parse-bootstrap": 10, "invoice-parse-two-seams": 13} {
		want := expectFile(t, name)
		if len(want) != count {
			t.Errorf("%s: %d findings are written down, want %d", name, len(want), count)
		}
		for _, folder := range []string{"", "crlf"} {
			config := filepath.Join(unversionedFiles, folder, name+".yaml")
			found := judgedBy(t, config)
			var got []string
			for _, p := range found {
				got = append(got, p.Code+" "+p.Pointer)
				if p.File != config || p.Hint == "" {
					t.Errorf("%s: %+v", config, p)
				}
			}
			slices.Sort(got)
			if !slices.Equal(got, want) {
				t.Errorf("%s: got %q\nwant %q", config, got, want)
			}
			if got := called(runSpec, "--config", config); got.stdout != "" || got.code != 1 {
				t.Errorf("%s: spec gives %+v", config, got)
			}
		}
	}
}

func TestMigratedDefinitions(t *testing.T) {
	bootstrap, twoSeams := filepath.Join(migratedProject, "invoice-parse-bootstrap.yaml"), filepath.Join(migratedProject, "invoice-parse-two-seams.yaml")
	apart := func(target, wagon string) string {
		return "target.python-provider-apart /targets/" + target + "/seams/" + wagon + " on " + target
	}
	for _, c := range []struct {
		config string
		args   []string
		want   []string
	}{
		{bootstrap, []string{"--target", "dev-inproc"}, nil},
		{bootstrap, []string{"--target", "dev-bootstrap"}, []string{apart("dev-bootstrap", "LLMExtraction")}},
		// A default target is no reason to check it alone.
		{bootstrap, nil, []string{apart("dev-bootstrap", "LLMExtraction"), apart("dev-rabbitmq-flip", "LLMExtraction")}},
		{twoSeams, nil, []string{apart("dev-bootstrap-twoseams", "LLMExtraction"), apart("dev-bootstrap-twoseams", "OCRText"), apart("dev-split-llm", "LLMExtraction")}},
	} {
		var got []string
		for _, p := range judgedBy(t, c.config, c.args...) {
			on := ""
			for _, target := range []string{"dev-bootstrap", "dev-rabbitmq-flip", "dev-bootstrap-twoseams", "dev-split-llm"} {
				if strings.Contains(p.Message, `"`+target+`"`) {
					on += " on " + target
				}
			}
			got = append(got, p.Code+" "+p.Pointer+on)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s %q: got %q\nwant %q", c.config, c.args, got, c.want)
		}
	}
}

// TestFindingsOfSeveralTargets: what is wrong on two targets is said twice, though it is at one
// place, and also where neither target may be named. What is wrong with the definition itself
// is said once.
func TestFindingsOfSeveralTargets(t *testing.T) {
	const database = `caravan: "0.1"
name: shop
entries:
  web: {path: ., language: go, uses: [orders]}
resources:
  orders: {type: db.sql, version: "16"}
targets:
`
	version := func(config, target string) printed {
		return printed{
			Code: "target.resource-property", File: config, Line: 6, Column: 26, Pointer: "/resources/orders/version", Severity: "error",
			Message: `on ` + target + `, the resource "orders" states "version", which is not supported yet`,
			Hint:    `remove "version": on every target where Caravan creates the resource, it then has the version that the engine has by default`,
		}
	}
	t.Run("of two kinds", func(t *testing.T) {
		config := projectIn(t, database+`  cloud: {runtime: aws, region: eu-west-1, default_composition: cloud-managed, backend: {bucket: state, lock_table: locks}}
  local: {runtime: docker-compose}
`, composeOfShop)
		if got, want := judgedBy(t, config), []printed{version(config, `the target "cloud"`), version(config, `the target "local"`)}; !slices.Equal(got, want) {
			t.Errorf("got %+v\nwant %+v", got, want)
		}
		if got, want := judgedBy(t, config, "--target", "local"), []printed{version(config, `the target "local"`)}; !slices.Equal(got, want) {
			t.Errorf("on one target: got %+v\nwant %+v", got, want)
		}
	})
	t.Run("merged from one place", func(t *testing.T) {
		config := projectIn(t, database+`  <<: {one: {runtime: docker-compose}, two: {runtime: docker-compose}}
default_target: three
`, composeOfShop)
		got := judgedBy(t, config)
		if len(got) != 3 || got[0] != version(config, "a target") || got[1] != got[0] {
			t.Fatalf("got %+v\nwant twice %+v", got, version(config, "a target"))
		}
		if got[2].Code != "definition.unknown-target" || got[2].Pointer != "/default_target" {
			t.Errorf("of the definition: got %+v", got[2])
		}
		for _, p := range got {
			if s := p.Message + p.Hint; strings.Contains(s, `"one"`) || strings.Contains(s, `"two"`) {
				t.Errorf("a target is named: %+v", p)
			}
		}
		if got := judgedBy(t, config, "--target", "one"); len(got) != 2 {
			t.Errorf("on one target: %+v", got)
		}
	})
}

// TestUnknownTarget: a target that the definition does not have is a finding, which lists
// those it has.
func TestUnknownTarget(t *testing.T) {
	config := projectIn(t, shop, composeOfShop)
	found := judgedBy(t, config, "--target", "cloud")
	if len(found) != 1 || found[0].Code != "definition.unknown-target" || !strings.Contains(found[0].Message+found[0].Hint, `"local"`) {
		t.Errorf("got %+v", found)
	}
}

// TestHintsOfFiles: the hints of definitions with faults of keys and of names, which the corpus
// has less of, are the library's, in text and in JSON.
func TestHintsOfFiles(t *testing.T) {
	hints := 0
	for _, pattern := range []string{"../../testdata/hints/*.yaml", unversionedFiles + "/*.yaml"} {
		files, err := filepath.Glob(pattern)
		if err != nil || len(files) == 0 {
			t.Fatalf("no file is %s: %v", pattern, err)
		}
		for _, file := range files {
			found := judgedBy(t, file)
			if want := renamedFiles(t, libraryOn(t, contentOf(t, file), resolve.Inputs{}), map[string]string{"caravan.yaml": file}); !slices.Equal(found, want) {
				t.Errorf("%s: got\n%+v\nand the library says\n%+v", file, found, want)
			}
			for _, p := range found {
				if p.Hint != "" {
					hints++
				}
			}
		}
	}
	if hints == 0 {
		t.Error("no hint was compared")
	}
}

// TestNothingWrittenIsQuoted: a text with an anchor could be read at another place as well, so
// neither command says it, and the pointer ends above a key with one.
func TestNothingWrittenIsQuoted(t *testing.T) {
	const rest = "caravan: \"0.1\"\nname: demo\n"
	const local = "targets: { local: { runtime: docker-compose } }\n"
	const web = "entries: { web: {} }\n" + local
	for _, c := range []struct {
		name, text string
		hidden     string // in any letter case
		pointer    string
		message    string // how it starts
	}{
		{"an unknown key", "resources: { db: { type: kv, &a extra : 1 } }\n" + web, "extra", "/resources/db", `unknown key in the resource "db"`},
		{"the name above one", "resources: { &a records : { type: kv, extra: 1 } }\n" + web, "records", "/resources", `unknown key "extra" in a resource`},
		{"a name", "entries: { &a Orders : {} }\n" + local, "orders", "/entries", "this key cannot be the name of an entry: "},
		{"a value of the wrong form", "default_target: &a Orders\n" + web, "orders", "/default_target", `"default_target" does not take the value it has: `},
		{"a number for a text", "default_target: &a 4711\n" + web, "4711", "/default_target", `"default_target" must be a name, not a number`},
		{"a text for a list", "entries: { api: { uses: &a orders } }\n" + local, "orders", "/entries/api/uses", `"uses" of the entry "api" must be a list`},
		{"a key below a secret, where callers belong", "secrets: { s: { id: &p { 4711: x } } }\nseams: { W: { callers: *p } }\n" + web, "4711", "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			config := projectIn(t, rest+c.text, "")
			found := judgedBy(t, config)
			if c.message != "" && (len(found) != 1 || found[0].Pointer != c.pointer || !strings.HasPrefix(found[0].Message, c.message)) {
				t.Errorf("got %+v\nwant %q at %q", found, c.message, c.pointer)
			}
			text := ""
			for _, p := range found {
				text += p.text()
				if said := strings.ToLower(p.Message + "\n" + p.Hint + "\n" + p.Pointer); strings.Contains(said, c.hidden) {
					t.Errorf("%q is said in %+v", c.hidden, p)
				}
			}
			if got := called(runSpec, "--config", config); got != (result{stderr: text, code: 1}) || text == "" {
				t.Errorf("spec gives %+v\nwant on standard error %s", got, text)
			}
		})
	}
}

// TestCutAtTheCommand: of more than 100 findings 99 are printed, and one that says so, in text
// and in JSON. Where one of them all is an error, printed or not, spec prints no result.
func TestCutAtTheCommand(t *testing.T) {
	many := "caravan: \"0.1\"\nname: shop\ntargets: {local: {runtime: docker-compose}}\nresources:\n"
	for i := range 150 {
		many += fmt.Sprintf("  r%03d: {type: kv, extra: 1}\n", i)
	}
	corpus := func(fixture string) string {
		var file struct {
			Contexts []corpusContext `json:"contexts"`
		}
		decodeStrictly(t, fixture, contentOf(t, corpusExpectations, fixture), &file)
		return projectOf(t, t.TempDir(), contentOf(t, corpusDefinitions, fixture), file.Contexts[0]).config
	}
	for _, c := range []struct {
		name, config string
		failed       bool
	}{
		{"of the structure", projectIn(t, many, ""), true},
		{"warnings", corpus("valid/accept/warned/findings-cut-warnings.json"), false},
		{"an error after warnings", corpus("valid/accept/rules/findings-cut-error-after-warnings.json"), true},
	} {
		t.Run(c.name, func(t *testing.T) {
			found := judgedBy(t, c.config)
			cut, text, failed := 0, "", false
			for _, p := range found {
				text += p.text()
				failed = failed || p.Severity == "error"
				if p.Code == "definition.findings-cut" {
					cut++
				}
			}
			if len(found) != 100 || cut != 1 || failed != c.failed {
				t.Errorf("%d findings with %d notices of a cut, failed: %t", len(found), cut, failed)
			}
			got := called(runSpec, "--config", c.config)
			if got.stderr != text || (got.code == 1) != c.failed || (got.stdout == "") != c.failed {
				t.Errorf("spec gives exit %d, %d bytes of a result, and\n%s\nwant\n%s", got.code, len(got.stdout), got.stderr, text)
			}
		})
	}
}

// runWith is runIn with an environment of its own: nothing of that of the test is passed on
// but what the system needs to start a process.
func runWith(t *testing.T, dir string, env []string, args ...string) result {
	t.Helper()
	cmd := exec.Command(os.Args[0], args...)
	cmd.Dir = dir
	cmd.Env = append([]string{"CARAVAN_TEST_RUN_MAIN=1", "GORACE=atexit_sleep_ms=0", "SYSTEMROOT=" + os.Getenv("SYSTEMROOT")}, env...)
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); cmd.ProcessState == nil {
		t.Fatal(err)
	}
	return result{stdout.String(), stderr.String(), cmd.ProcessState.ExitCode()}
}

// marker is a text that nothing else here has. It can be the name of a setting.
const marker = "ZQ7XK2VWJ9_MARKER"

// TestEnvironmentIsNotRead: the output does not depend on the environment, and no value of it,
// of an environment entry of the compose file, or of a text that a secret shares is printed.
func TestEnvironmentIsNotRead(t *testing.T) {
	compose := "services:\n  web:\n    image: example/web\n    environment: {PARTNER_TOKEN: " + marker + ", AWS_REGION: " + marker + "}\n"
	uses := `caravan: "0.1"
name: shop
entries:
  web: {path: ., language: go, uses: [jobs]}
resources:
  jobs: {type: queue}
secrets:
  partner: {from: env, name: PARTNER_TOKEN}
targets:
  supplied: {runtime: docker-compose, default_composition: cloud-managed}
`
	home := t.TempDir()
	write(t, home, ".aws/config", "[default]\nregion = "+marker+"\n")
	set := []string{"HOME=" + home, "USERPROFILE=" + home, "PARTNER_TOKEN=" + marker}
	for _, name := range []string{"AWS_REGION", "AWS_DEFAULT_REGION", "AWS_PROFILE", "AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN"} {
		set = append(set, name+"="+marker)
	}
	for _, c := range []struct {
		name, definition, compose string
		code                      int
	}{
		{"usable", uses, compose, 0},
		{"a secret that is not delivered", strings.Replace(uses, "[jobs]", "[jobs, partner]", 1), compose, 1},
		{"a secret that is delivered", strings.NewReplacer("[jobs]", "[jobs, partner]", "runtime: docker-compose", "runtime: aws, region: eu-west-1, backend: {bucket: state, lock_table: locks}").Replace(uses), compose, 0},
		{"a fault in the compose file", uses, compose + "    deploy: {replicas: many}\n", 1},
		{"a fault of an entry of the environment", uses, strings.Replace(compose, "{PARTNER", "{"+marker+": {a: b}, PARTNER", 1), 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := filepath.Dir(projectIn(t, c.definition, c.compose))
			write(t, dir, ".env", "PARTNER_TOKEN="+marker+"\n")
			for _, args := range [][]string{{"validate"}, {"validate", "--json"}, {"spec"}} {
				without, with := runWith(t, dir, nil, args...), runWith(t, dir, set, args...)
				if without != with {
					t.Errorf("%q gives %+v\nand with the environment set %+v", args, without, with)
				}
				if with.code != c.code {
					t.Errorf("%q: exit %d, want %d: %+v", args, with.code, c.code, with)
				}
				if strings.Contains(strings.ToUpper(with.stdout+with.stderr), marker) {
					t.Errorf("%q prints the marker: %+v", args, with)
				}
			}
		})
	}
}

// TestSharedTextOfASecret: a text below a secret is read at another place too, where it is
// wrong. Neither command prints it, be it the name of a file.
func TestSharedTextOfASecret(t *testing.T) {
	const secret = "secrets:\n  partner: {from: env, name: &shared " + marker + "}\n"
	with := func(more string) string {
		return strings.Replace(shop, "entries:\n", secret+more+"entries:\n", 1)
	}
	for _, c := range []struct {
		name, definition string
		compose          string // what stands in the file called as the secret, or "" for none
		code             string
	}{
		{"the default target", with("default_target: *shared\n"), "", ""},
		{"a compose file that is not there", with("compose: *shared\n"), "", "cli.file-unreadable"},
		{"a compose file that is wrong", with("compose: *shared\n"), "services: [\n", "compose.syntax"},
		{"a compose file with other services", with("compose: *shared\n"), "services: {store: {image: x}}\n", "compose.service-missing"},
		{"the path of an entry", strings.Replace(with(""), "path: .", "path: *shared", 1), "", "source.path-missing"},
	} {
		t.Run(c.name, func(t *testing.T) {
			config := projectIn(t, c.definition, composeOfShop)
			if c.compose != "" {
				write(t, filepath.Dir(config), marker, c.compose)
			}
			found := judgedBy(t, config)
			if len(found) != 1 || found[0].Severity != "error" || c.code != "" && found[0].Code != c.code {
				t.Errorf("got %+v\nwant one error, %s", found, c.code)
			}
			for _, got := range []result{called(runValidate, "--config", config), called(runValidate, "--config", config, "--json"), called(runSpec, "--config", config)} {
				if got.code != 1 || strings.Contains(strings.ToUpper(got.stdout+got.stderr), marker) {
					t.Errorf("exit %d, or the text is printed: %+v", got.code, got)
				}
			}
			if got := called(runSpec, "--config", config); got.stdout != "" {
				t.Errorf("spec prints %s", got.stdout)
			}
		})
	}
}
