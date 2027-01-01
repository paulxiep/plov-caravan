package resolve

import (
	"strings"
	"testing"
	"testing/fstest"
)

const (
	onFunction = onAWS + ", seams: {Billing: function}"
	onApart    = onPlain + ", seams: {Billing: container}"
	onExternal = onPlain + ", seams: {Billing: external}"
)

// calledOn is a wagon that web, in Rust, provides, with other entries beside it.
func calledOn(others, wagon, target string) string {
	return "entries: {web: {path: app, language: rust}, " + others + "}\nseams: {Billing: " + wagon + "}\n" + onOne(target)
}

// providedBy is a wagon that no entry calls, so that only its provider counts.
func providedBy(language, target string) string {
	return "entries: {web: {path: app, language: " + language + "}}\nseams: {Billing: {callers: []}}\n" + onOne(target)
}

func TestRefusedCallers(t *testing.T) {
	const called = "{provider: web, callers: [cli]}"
	const described = "{provider: web, interface: billing, callers: [cli]}"
	function, kotlin := onT1.wagon("function-caller"), onT1.wagon("caller-no-sdk")
	// web provides the wagon and calls it, and only its serving side is on the target.
	sideOf := func(language, target string) string {
		return "entries: {web: {path: app, language: " + language + "}, cli: {path: app, language: rust}}\nseams: {Billing: {provider: web, interface: billing, callers: [web]}}\n" +
			onOne(target+", entries: {cli: container}")
	}
	judgeRefused(t, []refusedCase{
		{name: "a function that Rust calls", text: calledOn("cli: {path: ./app, language: rust}", called, onFunction), states: onT("usable")},
		{name: "a function that Python calls", text: calledOn("cli: {path: ./app, language: python}", called, onFunction), states: onT("usable")},
		{name: "a function that Go calls", text: calledOn("cli: {path: app, language: go}", called, onFunction), want: []string{function}, states: onT("built")},
		{name: "the same path in other words", text: calledOn("cli: {path: ./app, language: go}", called, onFunction), want: []string{function}, states: onT("built")},
		{name: "callers by default", text: calledOn("cli: {path: ./app, language: go}", "{provider: web}", onFunction), want: []string{function}, states: onT("built")},
		{
			name: "several callers, of which two cannot",
			text: calledOn("cli: {path: app, language: go}, api: {path: app, language: java}, job: {path: app, language: python}", "{provider: web, callers: [web, cli, api, job]}", onFunction),
			want: []string{function},
		},
		{name: "no caller", text: calledOn("cli: {path: app, language: go}", "{provider: web, callers: []}", onFunction), states: onT("usable")},
		{name: "a caller that the target leaves out", text: calledOn("cli: {path: app, language: go}", called, onFunction+", entries: {web: container}"), states: onT("usable")},
		{name: "a container that Go calls", text: calledOn("cli: {path: app, language: go}", called, onApart), states: onT("usable")},
		{name: "Go, found in the source", text: calledOn("cli: {path: app}", called, onFunction), files: fstest.MapFS{"app/go.mod": {}}, want: []string{wrote("source.language-conflict", "", OfEntry, "web", "language", "/entries/web/language"), function}},
		{name: "Rust, found in the source", text: calledOn("cli: {path: app}", called, onFunction), files: fstest.MapFS{"app/Cargo.toml": {}}, states: onT("usable")},
		{
			name: "a language that is not known",
			text: calledOn("cli: {path: app}", described, onFunction),
			want: []string{wrote("definition.language-required", "t", OfEntry, "cli", "language", "/entries/cli")},
		},

		{name: "a serving side in Go that calls its own function", text: strings.Replace(sideOf("go", onFunction), "interface: billing, ", "", 1), want: []string{function, onT1.wagon("function-provider")}},
		{name: "a serving side with no SDK that calls its own wagon", text: sideOf("kotlin", onApart), want: []string{noSDK("web"), kotlin, onT1.wagon("provider-no-sdk")}},
		{
			name: "a caller with no SDK, and a provider that is not known",
			text: calledOn("cli: {path: app, language: kotlin}", "{provider: ghost, interface: billing, callers: [cli]}", onApart),
			want: []string{wrote("definition.unknown-reference", "", OfWagon, "Billing", "provider", "/seams/Billing/provider"), noSDK("cli"), kotlin},
		},
		{name: "no SDK for the caller of a function", text: calledOn("cli: {path: app, language: kotlin}", described, onFunction), want: []string{noSDK("cli"), kotlin}},
		{name: "no SDK for the caller of a container", text: calledOn("cli: {path: app, language: kotlin}", described, onApart), want: []string{noSDK("cli"), kotlin}},
		{
			name:   "one entry in Kotlin that provides and calls, within one process",
			text:   "entries: {web: {path: app, language: kotlin}}\nseams: {Billing: {interface: billing}}\n" + onOne(onPlain+", seams: {Billing: inproc}"),
			want:   []string{noSDK("web")},
			states: onT("usable"),
		},
	})
}

func TestRefusedProviders(t *testing.T) {
	python, go_ := onT1.wagon("python-provider-apart"), onT1.wagon("provider-apart")
	external, across := onT1.wagon("external"), onT1.wagon("across-code-sets")
	const far = "{provider: web, interface: billing, callers: [far]}"
	outside := func(language, target string) string {
		return "entries: {web: {path: app, language: " + language + "}, far: {path: far, language: rust}}\nseams: {Billing: " + far + "}\n" + onOne(target)
	}
	judgeRefused(t, []refusedCase{
		{name: "Rust in a container", text: providedBy("rust", onApart), states: onT("usable")},
		{name: "Python in a container", text: providedBy("python", onApart), want: []string{python}, states: onT("built")},
		{name: "Python in a function", text: providedBy("python", onFunction), want: []string{python}, states: onT("built")},
		{name: "Go in a container", text: providedBy("go", onApart), want: []string{go_}, states: onT("built")},
		{name: "Java in a container on aws", text: providedBy("java", onAWS+", seams: {Billing: container}"), want: []string{go_}},
		{name: "TypeScript in a function", text: providedBy("typescript", onFunction), want: []string{onT1.wagon("function-provider")}},
		{name: "Kotlin in a container", text: providedBy("kotlin", onApart), want: []string{noSDK("web"), onT1.wagon("provider-no-sdk")}},
		{name: "Kotlin in a function", text: providedBy("kotlin", onFunction), want: []string{noSDK("web"), onT1.wagon("provider-no-sdk")}},

		// The two rows about other code stand at two places.
		{name: "a caller with other code", text: outside("rust", onApart), want: []string{across}, states: onT("built")},
		{name: "an interface that nothing needs", text: calledOn("cli: {path: app, language: rust}", "{provider: web, interface: billing, callers: [cli]}", onApart), want: []string{onT1.interfaceUnread()}},
		{name: "the same within one process", text: calledOn("cli: {path: app, language: rust}", "{provider: web, interface: billing, callers: [cli]}", onPlain), states: onT("usable")},
		{
			name: "an interface and a caller whose language is not known",
			text: calledOn("cli: {path: app}", "{provider: web, interface: billing, callers: [cli]}", onApart),
			want: []string{wrote("definition.language-required", "t", OfEntry, "cli", "language", "/entries/cli")},
		},
		// No placement within the callers reaches a caller with other code.
		{name: "Python with a caller of other code", text: outside("python", onApart), want: []string{across, python}, noEdit: []string{python}},
		{name: "external with no placement in its stead", text: outside("go", onExternal), want: []string{external, across}, noEdit: []string{external}},
		{
			name: "a caller that is not known",
			text: "entries: {web: {path: app, language: python}}\nseams: {Billing: {callers: [web, ghost]}}\n" + onOne(onApart),
			want: []string{wrote("definition.unknown-reference", "", OfWagon, "Billing", "callers ghost", "/seams/Billing/callers/1"), python}, noEdit: []string{python},
		},
		{
			name: "a provider that is not known, beside what does not depend on it",
			text: "entries: {web: {path: app, language: python}}\nseams: {Billing: {provider: ghost, callers: []}}\nresources: {it: {type: kv}}\n" + onOne(onApart),
			want: []string{wrote("definition.unknown-reference", "", OfWagon, "Billing", "provider", "/seams/Billing/provider"), onT1.noType("kv", "it")},
		},
	})
}

// What one target needs is not told to another as something that nothing needs.
func TestRefusedInterfacesOfTwoTargets(t *testing.T) {
	const a, b = refusedOn("a"), refusedOn("b")
	two := func(other, wagon, left string) string {
		return "entries: {web: {path: app, language: rust}, cli: {path: app, language: rust}, " + other + "}\nseams: {Billing: " + wagon + "}\n" +
			"targets: {a: {" + onApart + ", entries: {" + left + "}}, b: {" + onApart + "}}\n"
	}
	judgeRefused(t, []refusedCase{
		{
			name:   "a caller with no SDK on the second",
			text:   two("kt: {path: app, language: kotlin}", "{provider: web, interface: billing, callers: [cli, kt]}", "web: container, cli: container"),
			want:   []string{noSDK("kt"), b.wagon("caller-no-sdk")},
			states: map[string]string{"a": "usable", "b": "built"},
		},
		{
			name:   "a caller of other code on the second",
			text:   two("far: {path: far, language: rust}", "{provider: web, interface: billing, callers: [far]}", "web: container"),
			want:   []string{a.wagon("across-code-sets"), b.wagon("across-code-sets")},
			states: map[string]string{"a": "built", "b": "built"},
		},
	})
}
