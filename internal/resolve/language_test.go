package resolve

import (
	"io/fs"
	"testing"
	"testing/fstest"
)

const (
	inProcess = "targets: {t: {runtime: docker-compose, entries: {}}}\n"
	apart     = "targets: {t: {runtime: docker-compose, entries: {}, seams: {W: container}}}\n"
	apartHeld = "targets: {t: {runtime: docker-compose, entries: {b: container}, seams: {W: container}}}\n"
)

// languageCases are the cases of the rules that read the source tree and of those
// about languages.
var languageCases = withServices([]inputCase{
	{name: "a path that is not there", text: head + "entries: {a: {path: x}}\n" + inProcess, files: []string{"y/go.mod"}, want: []string{"source.path-missing /entries/a/path"}},
	{name: "a path that is a file", text: head + "entries: {a: {path: x}}\n" + inProcess, files: []string{"x"}, want: []string{"source.path-unreadable /entries/a/path"}},
	{name: "a path that is there", text: head + "entries: {a: {path: x}}\n" + inProcess, files: []string{"x/y"}},
	{name: "no path", text: head + "entries: {a: {}}\n" + inProcess, files: []string{"x/y"}},
	{name: "a path that leaves the tree", text: head + "entries: {a: {path: ../x}}\n" + inProcess, files: []string{"y/go.mod"}},
	{name: "a path that is not there, no tree", text: head + "entries: {a: {path: x}}\n" + inProcess},
	{name: "another language", text: head + "entries: {a: {path: x, language: python}}\n" + inProcess, files: []string{"x/Cargo.toml"}, want: []string{"source.language-conflict /entries/a/language"}},
	{name: "the same language", text: head + "entries: {a: {path: x, language: rust}}\n" + inProcess, files: []string{"x/Cargo.toml"}},
	{name: "javascript that is typed", text: head + "entries: {a: {path: x, language: javascript}, b: {path: y, language: typescript}}\n" + inProcess, files: []string{"x/package.json", "x/tsconfig.json", "y/package.json"}},
	{name: "a language no file shows", text: head + "entries: {a: {path: x, language: java}}\n" + inProcess, files: []string{"x/package.json"}},
	{name: "a language no file shows, beside two", text: head + "entries: {a: {path: x, language: java}}\n" + inProcess, files: []string{"x/package.json", "x/Cargo.toml"}},
	{name: "two languages", text: head + "entries: {a: {path: x}}\n" + inProcess, files: []string{"x/package.json", "x/Cargo.toml"}, want: []string{"source.language-ambiguous /entries/a"}},
	{name: "two languages, one stated", text: head + "entries: {a: {path: x, language: rust}}\n" + inProcess, files: []string{"x/package.json", "x/Cargo.toml"}},
	{name: "two languages, a third stated", text: head + "entries: {a: {path: x, language: go}}\n" + inProcess, files: []string{"x/package.json", "x/Cargo.toml"}, want: []string{"source.language-conflict /entries/a/language"}},

	{name: "a language that is needed", text: head + "entries: {a: {path: a}, b: {path: a}}\nseams: {W: {provider: a, callers: [b]}}\n" + apartHeld, files: []string{"a/x"},
		want: []string{"language-required /entries/a@t", "language-required /entries/b@t"}},
	{name: "a caller off the target", text: head + "entries: {a: {path: a}, b: {path: a}}\nseams: {W: {provider: a, callers: [b]}}\n" + apart, files: []string{"a/x"},
		want: []string{"language-required /entries/a@t"}},
	{name: "a language that files show", text: head + "entries: {a: {path: a}, b: {path: a}}\nseams: {W: {provider: a}}\n" + apartHeld, files: []string{"a/Cargo.toml"}},
	{name: "a language that is needed, no tree", text: head + "entries: {a: {path: a}, b: {path: a}}\nseams: {W: {provider: a}}\n" + apartHeld,
		want: []string{"language-required /entries/a@t", "language-required /entries/b@t"}},
	{name: "in process, no language is needed", text: head + "entries: {a: {path: a}, b: {path: a}}\nseams: {W: {provider: a}}\n" + inProcess, files: []string{"a/x"}},
	{name: "a language that is needed and not settled", text: head + "entries: {a: {path: a}}\nseams: {W: {}}\n" + apart, files: []string{"a/go.mod", "a/Cargo.toml"},
		want: []string{"source.language-ambiguous /entries/a"}},
	{name: "a language that is needed, at a path that is not there", text: head + "entries: {a: {path: a}}\nseams: {W: {}}\n" + apart, files: []string{"b/go.mod"},
		want: []string{"source.path-missing /entries/a/path"}},

	{name: "a provider with no SDK", text: head + "entries: {a: {language: kotlin}}\nseams: {W: {callers: []}}\n" + inProcess, want: []string{"language-no-sdk /entries/a/language"}},
	{name: "a caller with no SDK", text: head + "entries: {a: {path: a, language: go}, b: {path: a, language: c++}}\nseams: {W: {provider: a, callers: [b]}}\n" + inProcess,
		want: []string{"language-no-sdk /entries/b/language", "interface-required /seams/W"}},
	{name: "a caller with no SDK, by default", text: head + "entries: {a: {path: a, language: go}, b: {path: a, language: c++}}\nseams: {W: {provider: a, interface: w}}\n" + inProcess,
		want: []string{"language-no-sdk /entries/b/language"}},
	{name: "no SDK and no wagon", text: head + "entries: {a: {path: a, language: go}, b: {path: a, language: c++}}\nseams: {W: {provider: a, callers: []}}\n" + inProcess},
	{name: "a time zone and a schedule", text: head + "entries: {a: {triggers: [{cron: {schedule: '@daily', path: /t}}, {cron: {schedule: '0 9 * * 1', path: /u, timezone: europe/paris}}, {cron: {schedule: '0 9 * * 1', path: /v, timezone: Mars/Base}}]}}\n" + inProcess,
		want: []string{"cron-schedule /entries/a/triggers/0/cron/schedule", "cron-timezone /entries/a/triggers/1/cron/timezone", "cron-timezone /entries/a/triggers/2/cron/timezone"}},
})

const bothServices = "services: {a: {image: x}, b: {image: x}}\n"

// withServices gives each case a compose file with the services of a and b.
func withServices(cases []inputCase) []inputCase {
	for i := range cases {
		cases[i].compose = bothServices
	}
	return cases
}

func TestLanguageFact(t *testing.T) {
	d := loaded(t, head+"entries: {stated: {path: x, language: rust}, shown: {path: x}, none: {}, outside: {path: ../x}}\n"+inProcess)
	in := inputCase{compose: bothServices, files: []string{"x/Cargo.toml"}}.inputs()
	r := Check(d, in, EveryTarget())
	for id, want := range map[string]Fact[string]{
		"stated":  known("rust", Origin{"/entries/stated/language", true}),
		"shown":   known("rust", Origin{"/entries/shown/language", false}),
		"none":    notKnown[string](Origin{"/entries/none/language", false}),
		"outside": notKnown[string](Origin{"/entries/outside/language", false}),
	} {
		if e, _ := r.Facts.Entry(id); e.Language != want {
			t.Errorf("%s: %+v", id, e.Language)
		}
	}
}

// A link, a path below one and a directory that cannot be listed are refused.
func TestPathsThatCannotBeRead(t *testing.T) {
	d := loaded(t, head+"entries: {a: {path: link}, b: {path: link/below}, c: {path: shut}, d: {path: open}}\n"+inProcess)
	tree := fstest.MapFS{"link": {Data: []byte("open"), Mode: fs.ModeSymlink}, "open/x": {}, "shut/x": {}}
	want := []string{"source.path-unreadable /entries/a/path", "source.path-unreadable /entries/b/path", "source.path-unreadable /entries/c/path"}
	for name, source := range map[string]fs.FS{
		"with Lstat":      shutting{&noting{files: tree}},
		"with Open alone": openAlone{shutting{&noting{files: tree}}},
	} {
		t.Run(name, func(t *testing.T) {
			same(t, told(Check(d, Inputs{Compose: composeFor(d), Source: source}, EveryTarget()).Findings), want)
		})
	}
}

// shutting refuses to open the directory shut.
type shutting struct{ *noting }

func (s shutting) Open(name string) (fs.File, error) {
	if name == "shut" {
		return nil, fs.ErrPermission
	}
	return s.noting.Open(name)
}

// A path is looked at once, however many entries have it.
func TestPathsAreReadOnce(t *testing.T) {
	tree := &noting{files: fstest.MapFS{"x/go.mod": {}}}
	d := loaded(t, head+"entries: {a: {path: x}, b: {path: ./x}, c: {path: ../x}, d: {}}\n"+inProcess)
	same(t, told(Check(d, Inputs{Compose: composeFor(d), Source: tree}, EveryTarget()).Findings), nil)
	once := len(tree.made)
	alone := &noting{files: tree.files}
	readSource(alone, "x")
	if once == 0 || once != len(alone.made) {
		t.Errorf("the tree was asked %q", tree.made)
	}
}

// The right spelling of a time zone is told where only the letter case is wrong.
func TestHintOfTimezone(t *testing.T) {
	for zone, want := range map[string]string{
		"europe/paris": `write "Europe/Paris"`,
		"Mars/Base":    `write the name of a time zone, such as "Europe/Paris" or "UTC"`,
	} {
		d := loaded(t, head+"entries: {a: {triggers: [{cron: {schedule: '0 9 * * 1', path: /v, timezone: "+zone+"}}]}}\n"+inProcess)
		if r := every(t, d); len(r.Findings) != 1 || r.Findings[0].Diagnostic.Hint != want {
			t.Errorf("%s: %s", zone, r.Diagnostics.Text())
		}
	}
	// The right spelling tells what was written, so a definition changed since does not say it.
	d := loaded(t, head+"entries: {a: {triggers: [{cron: {schedule: '0 9 * * 1', path: /v, timezone: europe/paris}}]}}\n"+inProcess)
	d.Name = "other"
	if hint := every(t, d).Diagnostics[0].Hint; hint != `write the name of a time zone, such as "Europe/Paris" or "UTC"` {
		t.Errorf("got %s", hint)
	}
}
