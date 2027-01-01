package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/paulxiep/caravan/definition"
	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/fate"
	"github.com/paulxiep/caravan/internal/naming"
	"github.com/paulxiep/caravan/internal/resolve"
)

// sections are the parts of the keys, in the order in which a definition is written. A key
// is told in the section with the longest path that it is below.
var sections = []struct{ below, title, about string }{
	{"", "Top level", ""},
	{"entries.*", "Entries", "One process of the backend."},
	{"entries.*.triggers[]", "Triggers", "One item of an entry's `triggers`. Each has exactly one of `http`, `queue` and `cron`."},
	{"entries.*.uses[]", "Uses", "One item of an entry's `uses`: the id of a resource or secret, or this object."},
	{"seams.*", "Wagons", "A wagon is declared under `seams`, by the name of its interface. The messages below call it a seam too."},
	{"resources.*", "Resources", "What belongs to which type is in [Resources by type](#resources-by-type)."},
	{"secrets.*", "Secrets", ""},
	{"targets.*", "Targets", "One place the backend runs in."},
	{"targets.*.composition.*", "One resource on one target", "The object form of an item of a target's `composition`. It has `mode`, `variant` or both."},
	{"targets.*.backend", "State backend", ""},
}

func keysPart(p *page, schema []byte) error {
	rows, kinds, err := walkSchema(schema)
	if err != nil {
		return err
	}
	added := notes()
	for i, r := range rows {
		if note, ok := added[r.path]; ok {
			rows[i].meaning += " " + note
			delete(added, r.path)
		}
	}
	for path := range added {
		return fmt.Errorf("the note for %s is of no key of the schema", path)
	}
	p.heading(2, "Keys")
	p.para("A key is written here with its whole path. `*` stands for a name you choose, and `[]` for an item of a list.")
	of := make([][][]string, len(sections))
	for _, r := range rows {
		in := 0
		for i, s := range sections {
			if s.below != "" && strings.HasPrefix(r.path, s.below+".") && len(s.below) > len(sections[in].below) {
				in = i
			}
		}
		of[in] = append(of[in], []string{code(r.path), r.required, r.value, r.meaning})
	}
	for i, s := range sections {
		if len(of[i]) == 0 {
			continue
		}
		p.heading(3, s.title)
		if s.about != "" {
			p.para("%s", s.about)
		}
		p.table([]string{"Key", "Required", "Value", "Meaning"}, of[i])
	}
	p.heading(3, "Kinds of value")
	var out [][]string
	for _, k := range kinds {
		out = append(out, []string{k.path, k.meaning, k.value})
	}
	p.table([]string{"Kind", "What it is", "Pattern"}, out)
	return nil
}

func resourcesPart(p *page, provisions []resolve.ProvisionReference) {
	p.heading(2, "Resources by type")
	p.para("The first engine of a type is the one you get without `variant`.")
	var out [][]string
	for _, t := range resolve.ReferenceTypes() {
		var engines []string
		for _, v := range t.Variants {
			word := code(string(v))
			if !runs(provisions, t.Type, v) {
				word += " (no target runs it yet)"
			}
			engines = append(engines, word)
		}
		engine := "none to name"
		if len(engines) > 0 {
			engine = strings.Join(engines, ", ")
		}
		if t.LocalEngineOnly {
			engine += "; names the local engine only"
		}
		out = append(out, []string{code(string(t.Type)), engine, codes(t.Accesses, "takes none"), codes(t.Keys, "none")})
	}
	p.table([]string{"Type", "Engines (`variant`)", "Values of `access`", "Keys of its own"}, out)
	p.para("An entry that asks for an `access` is refused today, see [What is refused today](#what-is-refused-today).")
}

// runs says whether a target runs an engine of a type locally.
func runs(provisions []resolve.ProvisionReference, t definition.ResourceType, v definition.Variant) bool {
	return slices.ContainsFunc(provisions, func(r resolve.ProvisionReference) bool {
		return r.Type == t && r.Mode == resolve.ReferenceLocal && slices.Contains(r.Engines, v)
	})
}

func placementsPart(p *page) {
	p.heading(2, "Targets and languages")
	p.heading(3, "Placements")
	var out [][]string
	for _, t := range resolve.ReferencePlacements() {
		out = append(out, []string{code(string(t.Runtime)), codes(t.Entries, "none"), codes(t.Wagons, "none")})
	}
	p.table([]string{"`runtime`", "An entry can be placed", "A wagon can be placed"}, out)
	p.para("These are the words the format takes. Some of them are refused today, see [What is refused today](#what-is-refused-today).")
	needsPart(p)
	p.heading(3, "Languages")
	p.para("Any lowercase word is a language. These have an SDK. With each of them a wagon can run in its callers' process, and a caller can call a wagon that is in a container.")
	yes := map[bool]string{true: "yes", false: "no"}
	var languages [][]string
	for _, l := range resolve.ReferenceLanguages() {
		// Languages that can do the same share a row.
		row := []string{code(l.Language), yes[l.RunsApart], yes[l.ServesFunction], yes[l.CallsFunction]}
		if i := slices.IndexFunc(languages, func(o []string) bool { return slices.Equal(o[1:], row[1:]) }); i >= 0 {
			languages[i][0] += ", " + row[0]
		} else {
			languages = append(languages, row)
		}
	}
	p.table([]string{"`language`", "Caravan can run its wagon in a container", "Its SDK can serve a wagon as a function", "Its SDK can call a function"}, languages)
}

// settingsTable is the table of setting names, as the file of the schema has it.
type settingsTable struct {
	Format        string `json:"format"`
	SchemaVersion string `json:"schemaVersion"`
	Description   string `json:"description"`
	Types         map[string]struct {
		Main    string `json:"main"`
		Details []struct {
			Name          string   `json:"name"`
			Setting       string   `json:"setting"`
			Secret        bool     `json:"secret"`
			Engines       []string `json:"engines"`
			SecretEngines []string `json:"secretEngines"`
		} `json:"details"`
		Selector struct {
			Setting string            `json:"setting"`
			Values  map[string]string `json:"values"`
		} `json:"selector"`
	} `json:"types"`
}

func settingsPart(p *page, data []byte, provisions []resolve.ProvisionReference) error {
	var table settingsTable
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields() // what is new in the table has to be told
	if err := d.Decode(&table); err != nil {
		return fmt.Errorf("the table of setting names: %w", err)
	}
	p.heading(2, "Settings a process receives")
	p.para("A process reads what it uses from its environment.")
	p.heading(3, "Setting names")
	p.para("A resource that is the only one of its type in the definition has the names below. "+
		"Where there are several of a type, each has the names `<ID>_<DETAIL>` in capital letters, with `_` for `-`: "+
		"the `url` of `orders-db` is `%s_URL`. The key `settings` of a resource states other names, by detail.",
		naming.UpperSnake("orders-db"))
	var names, selectors [][]string
	for _, kind := range slices.Sorted(maps.Keys(table.Types)) {
		t := table.Types[kind]
		for _, detail := range t.Details {
			name := code(detail.Name)
			if detail.Name == t.Main {
				name += " (main)"
			}
			secret := "no"
			if detail.Secret {
				secret = "yes"
				if len(detail.SecretEngines) > 0 {
					secret = "with " + codes(detail.SecretEngines, "")
				}
			}
			names = append(names, []string{code(kind), name, code(detail.Setting), secret, codes(detail.Engines, "all")})
		}
		for _, engine := range slices.Sorted(maps.Keys(t.Selector.Values)) {
			selectors = append(selectors, []string{code(kind), code(t.Selector.Setting), code(engine), code(t.Selector.Values[engine])})
		}
	}
	p.table([]string{"Type", "Detail", "Setting name", "Secret", "Engines that have it"}, names)
	p.para("The main detail is the one most code needs. `caravan spec` never shows a value that is secret.")
	p.heading(3, "Which engine a process has")
	p.para("A process has one such setting for a type, however many resources of the type it uses.")
	p.table([]string{"Type", "Setting", "Engine", "Its value"}, selectors)
	p.heading(3, "Secrets")
	p.para("A secret is delivered under its `name`, or under its id in capital letters: `api-key` becomes `%s`. "+
		"`PORT` and names that begin with `CARAVAN_RPC_` belong to wagons, so nothing else can be delivered under them.",
		naming.Secret("api-key", ""))
	provisionsPart(p, provisions)
	regionPart(p)
	peersPart(p)
	return nil
}

func provisionsPart(p *page, provisions []resolve.ProvisionReference) {
	p.heading(3, "How a resource is provided")
	precedencePart(p)
	modeWords := map[string]string{resolve.ReferenceLocal: "a local engine", resolve.ReferenceCreated: "created by Caravan", resolve.ReferenceSupplied: "supplied by whoever runs the target"}
	var ways [][]string
	for _, composition := range []definition.Composition{definition.CompositionLocal, definition.CompositionManaged} {
		for _, t := range resolve.ReferencePlacements() {
			on := code(string(t.Runtime))
			with, without := resolve.ReferenceMode(t.Runtime, true, composition), resolve.ReferenceMode(t.Runtime, false, composition)
			if with == without {
				ways = append(ways, []string{code(string(composition)), on, wayWords(modeWords, with)})
				continue
			}
			ways = append(ways, []string{code(string(composition)), on + " with " + code("creds_passthrough"), wayWords(modeWords, with)},
				[]string{code(string(composition)), on + " without " + code("creds_passthrough"), wayWords(modeWords, without)})
		}
	}
	p.table([]string{"The resource is", "On the target", "It is"}, ways)
	fromWords := map[string]string{resolve.ReferenceFromResource: "from the resource", resolve.ReferenceFromCaller: "from whoever runs the target", resolve.ReferenceFromRegion: "the region the process is given"}
	var out [][]string
	for _, r := range provisions {
		engine := code(r.Managed)
		if len(r.Engines) > 0 {
			engine = codes(r.Engines, "")
		}
		// Details with one source are named together, in the order of the table.
		var order []string
		by := map[string][]string{}
		for _, d := range r.Details {
			from := fromWords[d.From]
			if d.AmongLocal {
				from += ", only for a process whose resources are all local"
			}
			if by[from] == nil {
				order = append(order, from)
			}
			by[from] = append(by[from], d.Detail)
		}
		var details []string
		for _, from := range order {
			details = append(details, codes(by[from], "")+": "+from)
		}
		out = append(out, []string{code(string(r.Type)), modeWords[r.Mode], engine, strings.Join(details, "; ")})
	}
	p.table([]string{"Type", "How", "Engine", "Details, and where each value comes from"}, out)
	var without []string
	for _, t := range resolve.ReferenceTypes() {
		if !slices.ContainsFunc(provisions, func(r resolve.ProvisionReference) bool { return r.Type == t.Type }) {
			without = append(without, code(string(t.Type)))
		}
	}
	p.para("No target provides these types yet: %s.", strings.Join(without, ", "))
}

// wayWords tells a mode, or that the target has none for the resource.
func wayWords(words map[string]string, mode string) string {
	if mode == "" {
		return "refused: the target runs no local engine"
	}
	return words[mode]
}

func refusalsPart(p *page) error {
	p.heading(2, "What is refused today")
	p.para("The format can say these things, and Caravan does not do them yet. A target gets an error for each, in the code of this table. What each code means is in " + link("Diagnostic codes") + ".")
	type refused struct {
		code   diag.Code
		on     definition.Runtime
		wagons []definition.WagonPlacement
	}
	var all []refused
	for _, r := range resolve.ReferenceRefusals() {
		i := slices.IndexFunc(all, func(o refused) bool { return o.code == r.Code && o.on == r.On })
		if i < 0 {
			i = len(all)
			all = append(all, refused{code: r.Code, on: r.On})
		}
		for _, w := range r.Wagons {
			if !slices.Contains(all[i].wagons, w) {
				all[i].wagons = append(all[i].wagons, w)
			}
		}
	}
	words := refusedWhen()
	var out [][]string
	for _, r := range all {
		told, ok := words[r.code]
		if !ok {
			return fmt.Errorf("the refusal %s has no words", r.code)
		}
		delete(words, r.code)
		on := "any"
		if r.on != "" {
			on = code(string(r.on))
		}
		if told.on != "" {
			on = told.on
		}
		out = append(out, []string{code(r.code.String()), on, codes(r.wagons, "—"), told.when})
	}
	for c := range words {
		return fmt.Errorf("the words for %s are of no refusal", c)
	}
	p.table([]string{"Code", "Target", "Wagon placed", "When"}, out)
	return nil
}

// areas says what the codes of an area are about.
var areas = map[string]string{
	"wagons":     "Listing the wagons of a source tree. More is in [the wagon list](../wire/wagons.md).",
	"definition": "The definition itself: its text, its structure and what its parts say of each other.",
	"fate":       "A definition written without a version, see [From a file without a version](#from-a-file-without-a-version).",
	"compose":    "The compose file.",
	"source":     "The source tree.",
	"settings":   "The setting names.",
	"target":     "What a target cannot do yet.",
	"cli":        "The command line.",
}

func codesPart(p *page) error {
	p.heading(2, "Diagnostic codes")
	p.para("A code is `<area>.<name>`. It keeps its meaning. A reserved code is no longer issued, and its name is not used again.")
	for _, area := range diag.Areas() {
		var out [][]string
		for _, c := range diag.Codes() {
			if c.Area() != area {
				continue
			}
			meaning := text(c.Meaning())
			if c.Reserved() {
				meaning = "**Reserved.** " + meaning
			}
			out = append(out, []string{code(c.String()), c.Severity().String(), meaning})
		}
		if len(out) == 0 {
			continue
		}
		about, ok := areas[area]
		if !ok {
			return fmt.Errorf("the area %q of the catalog has no words", area)
		}
		p.heading(3, "Area "+code(area))
		p.para("%s", about)
		p.table([]string{"Code", "Severity", "Meaning"}, out)
	}
	return nil
}

// oldPlace writes the JSON Pointer of a row of the earlier format as a key path.
func oldPlace(pointer string) string {
	if pointer == "" {
		return "any key the format does not have"
	}
	out, before := "", ""
	for _, part := range strings.Split(strings.TrimPrefix(pointer, "/"), "/") {
		if part == "*" && (before == "triggers" || before == "uses") {
			out += "[]"
		} else {
			out = join(out, part)
		}
		before = part
	}
	return code(out)
}

func earlierPart(p *page) {
	p.heading(2, "From a file without a version")
	p.para("A file that has no `caravan` key is read as one written in the earlier format. Each place that needs a look gets a finding.")
	var out [][]string
	for _, r := range fate.Rows() {
		when := text(r.When)
		switch {
		case when != "":
		case r.Absent:
			when = "the key is left out or empty"
		default:
			when = "the key is written"
		}
		becomes := "—"
		if r.Becomes != "" {
			becomes = code(r.Becomes)
		}
		out = append(out, []string{oldPlace(r.Place), when, text(r.Rule), becomes, code(r.Code.String())})
	}
	p.table([]string{"Place", "When", "What the format asks now", "New key", "Code"}, out)
}

func libraryPart(p *page) {
	p.heading(2, "Calling the library")
	p.para("`caravan.Validate` checks one target per call. A host that runs many validations at once should size how many run " +
		"together against the peak memory it measures, because each definition may be up to the limits of `" +
		diag.DefinitionTooLarge.String() + "`:")
	p.para("> %s", text(diag.DefinitionTooLarge.Meaning()))
}

// reference returns the document for a schema and a table of setting names.
func reference(schema, settings []byte) ([]byte, error) {
	var head struct {
		ID         string `json:"$id"`
		Properties struct {
			Caravan struct {
				Const string `json:"const"`
			} `json:"caravan"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(schema, &head); err != nil {
		return nil, fmt.Errorf("the schema: %w", err)
	}
	version := head.Properties.Caravan.Const
	p := &page{}
	p.heading(1, "Definition format reference")
	p.para("This file is generated by `%s`. Do not edit it.", command)
	p.para("A definition, `caravan.yaml`, says what a backend is made of and where it runs. This is version `%q` of the format. "+
		"It is written in YAML or JSON. Examples are in [examples](../examples/).", version)
	p.para("The schema is [schema/definition.json](../schema/definition.json), with the id `%s`. "+
		"An editor that uses the YAML language server finds it by a comment at the top of the file, "+
		"with the path from your file to the schema:", head.ID)
	p.para("```yaml\n# yaml-language-server: $schema=../schema/definition.json\ncaravan: %q\n```", version)
	p.para("A schema cannot express everything, for example that a name refers to something declared. `caravan validate` checks that too, and `caravan spec` shows what each entry gets on a target.")
	p.para("Contents: [Keys](#keys), [Resources by type](#resources-by-type), [Targets and languages](#targets-and-languages), " +
		"[Settings a process receives](#settings-a-process-receives), [What is refused today](#what-is-refused-today), " +
		"[Diagnostic codes](#diagnostic-codes), [From a file without a version](#from-a-file-without-a-version), " +
		"[Calling the library](#calling-the-library).")

	if err := keysPart(p, schema); err != nil {
		return nil, err
	}
	provisions := resolve.ReferenceProvisions()
	resourcesPart(p, provisions)
	placementsPart(p)
	if err := settingsPart(p, settings, provisions); err != nil {
		return nil, err
	}
	if err := refusalsPart(p); err != nil {
		return nil, err
	}
	if err := codesPart(p); err != nil {
		return nil, err
	}
	earlierPart(p)
	libraryPart(p)
	return append(bytes.TrimRight([]byte(p.b.String()), "\n"), '\n'), nil
}
