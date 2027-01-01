package resolve

import (
	"io/fs"
	"slices"

	"github.com/paulxiep/caravan/internal/tree"
)

// sourceFacts is what the files at an entry's path show. It says what is there
// and judges nothing.
type sourceFacts struct {
	// Asked says whether the file system was asked at all. It is false when
	// there is none and when the path leaves its root, and then nothing else is
	// known.
	Asked bool
	// At is what the walk to the path came to. The rest is filled in only when
	// its state is tree.Directory.
	At tree.Result
	// Manifests are the names of the manifests that are there, in the order of
	// the table below. Beside a package.json, tsconfig.json is one.
	Manifests []string
	// Languages are the languages the manifests show, each once, in the order
	// of the table. More than one means that the manifests do not agree.
	Languages []string
}

// manifest is a file that shows a language by being there.
type manifest struct {
	name, language string
	// With beside, a file of that name next to the manifest makes the language
	// another one.
	beside, instead string
}

var manifests = []manifest{
	{name: "pyproject.toml", language: "python"},
	{name: "requirements.txt", language: "python"},
	{name: "Cargo.toml", language: "rust"},
	{name: "package.json", language: "javascript", beside: "tsconfig.json", instead: "typescript"},
	{name: "go.mod", language: "go"},
}

// namesOfManifests are the names of the files that readSource looks for.
var namesOfManifests = func() []string {
	var out []string
	for _, m := range manifests {
		out = append(out, m.name)
		if m.beside != "" {
			out = append(out, m.beside)
		}
	}
	return out
}()

// detectable says whether a manifest can show a language. For any other
// language, nothing that is found at a path speaks against it.
func detectable(language string) bool {
	return slices.ContainsFunc(manifests, func(m manifest) bool {
		return language == m.language || (m.beside != "" && language == m.instead)
	})
}

// readSource finds which manifests are in the directory at path, which is
// clean and relative. It lists that directory and each one above it, opens no
// file and follows no link. A manifest is a regular file: a directory or a link
// of the name is none. With no file system, or for a path that leaves its root,
// nothing is asked.
func readSource(fsys fs.FS, path string) sourceFacts {
	if fsys == nil {
		return sourceFacts{}
	}
	entries, at := tree.List(fsys, path)
	if at.State == tree.Outside {
		return sourceFacts{}
	}
	facts := sourceFacts{Asked: true, At: at}
	files := map[string]bool{}
	for _, e := range entries {
		if e.Type().IsRegular() {
			files[e.Name()] = true
		}
	}
	for _, m := range manifests {
		if !files[m.name] {
			continue
		}
		facts.Manifests = append(facts.Manifests, m.name)
		language := m.language
		if m.beside != "" && files[m.beside] {
			facts.Manifests = append(facts.Manifests, m.beside)
			language = m.instead
		}
		if !slices.Contains(facts.Languages, language) {
			facts.Languages = append(facts.Languages, language)
		}
	}
	return facts
}
