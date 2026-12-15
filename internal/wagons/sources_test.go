package wagons

import (
	"context"
	"os"
	"slices"
	"testing"
	"testing/fstest"

	"github.com/paulxiep/caravan/wagons"
)

// These tests scan with the published languages, so they show the scan and
// the recognizers together.

func described(path, version, digest string) *wagons.Description {
	return &wagons.Description{Path: path, Version: version, Digest: digest}
}

// TestTrackedSources scans two tracked code sets in place. The rows are
// written by hand from the published rules.
func TestTrackedSources(t *testing.T) {
	for _, tc := range []struct {
		name, dir string
		rows      []wagons.Wagon
		refs      []Reference
	}{
		{
			// Four Conformance classes: the described provider gives the one row;
			// the three generated callers are references.
			name: "the described Python driver",
			dir:  "../../conformance/drivers/python/described",
			rows: []wagons.Wagon{{
				Interface: "Conformance", Language: "python", File: "conformance_described/__init__.py", Line: 88,
				Description: described("conformance_described/conformance-1.2.0.interface.json", "1.2.0",
					"sha256:9a0f4acd1e391494fbfc30b4798719bc36689b7a3a082d73976059d40e084b14"),
			}},
			refs: []Reference{
				{File: "callers/1.1.0/conformance_caller.py", Line: 56, Column: 5, Language: "python", Name: "Conformance",
					Description: *described("callers/1.1.0/conformance-1.1.0.interface.json", "1.1.0",
						"sha256:da24d8bde1711930eca9c2bfbb95b0837cd515d8f88947829406f67960abb1e7")},
				{File: "callers/1.2.0/conformance_caller.py", Line: 66, Column: 5, Language: "python", Name: "Conformance",
					Description: *described("callers/1.2.0/conformance-1.2.0.interface.json", "1.2.0",
						"sha256:9a0f4acd1e391494fbfc30b4798719bc36689b7a3a082d73976059d40e084b14")},
				{File: "callers/1.3.0/conformance_caller.py", Line: 66, Column: 5, Language: "python", Name: "Conformance",
					Description: *described("callers/1.3.0/conformance-1.3.0.interface.json", "1.3.0",
						"sha256:f296760df2d9a26526054e537d03009a8e409968b844bd330ab0be291c659804")},
			},
		},
		{
			// Tally is declared by include_interface! without caller, Orchard by
			// a described #[wagon], Bell by a bare #[wagon]; Cache carries no
			// marker. The binaries and the example declare nothing.
			name: "the Rust consumer crate",
			dir:  "../../conformance/consumers/rust",
			rows: []wagons.Wagon{
				{Interface: "Tally", Language: "rust", File: "src/lib.rs", Line: 21, Description: described("src/tally.interface.json", "1.0.0",
					"sha256:b2125b5f8a6ba9f17af8786e099b566887f2a8fbe5092b98d7d9e4f77aeb3ff4")},
				{Interface: "Orchard", Language: "rust", File: "src/lib.rs", Line: 33, Description: described("src/orchard.interface.json", "1.0.0",
					"sha256:3fec47dda4b0db36ea6c2d61881a81b9297ada92f23b0bf1f24e025291cccc52")},
				{Interface: "Bell", Language: "rust", File: "src/lib.rs", Line: 40},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := newRecorder(t, os.DirFS(tc.dir), wagons.Options{})
			res, d, err := Scan(context.Background(), rec, wagons.Options{})
			if err != nil {
				t.Fatal(err)
			}
			checkFindings(t, d)
			if !slices.EqualFunc(res.List.Wagons, tc.rows, sameWagon) {
				t.Errorf("rows\n got %+v\nwant %+v", res.List.Wagons, tc.rows)
			}
			if !slices.Equal(res.References, tc.refs) {
				t.Errorf("references\n got %+v\nwant %+v", res.References, tc.refs)
			}
		})
	}
}

// TestSourceIsNotRun: files that fail when run, imported or compiled are
// listed as their tokens read.
func TestSourceIsNotRun(t *testing.T) {
	fsys := fstest.MapFS{
		"service.py": {Data: []byte(`import module_that_does_not_exist
raise SystemExit("this file is never run")

from caravan_rpc import wagon


@wagon
class Ledger:
    def total(self) -> UndefinedName: ...
`)},
		"src/lib.rs": {Data: []byte(`compile_error!("this crate is never built");

use caravan_rpc::wagon;

#[wagon]
pub trait Ledger: Send + Sync {
    fn total(&self) -> Result<UndefinedType, caravan_rpc::RpcError>;
}

fn broken() -> u32 { "not a number" }
`)},
	}
	res, d, err := Scan(context.Background(), fsys, wagons.Options{})
	if err != nil {
		t.Fatal(err)
	}
	checkFindings(t, d)
	if got := interfaces(res.List); !slices.Equal(got, []string{"service.py:7:Ledger", "src/lib.rs:5:Ledger"}) {
		t.Errorf("rows %q", got)
	}
}

// TestStatedFacts scans sources that state, in an unusual spelling, a fact
// that decides the row. Each once gave a row the source does not declare, or
// lost one it does.
func TestStatedFacts(t *testing.T) {
	const python = "from caravan_rpc import wagon\n"
	mismatch := `the marker declares "" and its description names "Sample"`
	unbound := func(root string) string {
		return `"` + root + `" is not bound only by the SDK in this file, so its markers are not listed`
	}
	for _, tc := range []struct {
		name, file, src string
		rows            []string
		refs            int
		want            []finding
	}{
		{"an empty name in Rust", "lib.rs", "#[caravan_rpc::wagon(name = \"\", description = \"sample.interface.json\")]\ntrait Foo {}\n",
			nil, 0, []finding{{"wagons.name-mismatch", "lib.rs", 1, mismatch}}},
		{"an empty name in Rust, without a description", "lib.rs", "#[caravan_rpc::wagon(name = \"\")]\ntrait Foo {}\n",
			nil, 0, []finding{{"wagons.name-invalid", "lib.rs", 1, `the name "" is not a valid interface name`}}},
		{"an empty name in Python", "app.py", python + "class X: pass\nX.__name__ = ''\nwagon(description='sample.interface.json')(X)\n",
			nil, 0, []finding{{"wagons.name-mismatch", "app.py", 4, mismatch}}},
		{"include_interface! states no name", "lib.rs", "caravan_rpc::include_interface!(\"sample.interface.json\");\n",
			[]string{"lib.rs:1:Sample"}, 0, nil},
		{"include_interface! for a caller states no name", "lib.rs", "caravan_rpc::include_interface!(\"sample.interface.json\", caller);\n",
			nil, 1, nil},
		{"the SDK's marker replaced through a name in parentheses", "app.py",
			"import caravan_rpc as rpc\ndef patch():\n    (rpc).wagon = lambda cls: cls\npatch()\n@rpc.wagon\nclass Phantom: pass\n",
			nil, 0, []finding{{"wagons.marker-not-listed", "app.py", 3, unbound("rpc")}}},
		{"the SDK's marker replaced through another alias in parentheses", "app.py",
			"import caravan_rpc as rpc\nimport caravan_rpc as other\n(other).wagon = None\n@rpc.wagon\nclass Phantom: pass\n",
			nil, 0, []finding{{"wagons.marker-not-listed", "app.py", 3, unbound("rpc")}}},
		{"the SDK's marker replaced in another spelling of its name", "app.py",
			"import caravan_rpc as rpc\nrpc.ｗagon = lambda cls: cls\n@rpc.wagon\nclass Phantom: pass\n",
			nil, 0, []finding{{"wagons.marker-not-listed", "app.py", 2, unbound("rpc")}}},
		{"a class name outside ASCII, without a description", "app.py", python + "@wagon\nclass Ｆold: pass\n",
			nil, 0, []finding{{"wagons.name-invalid", "app.py", 2, `the name "Ｆold" is not a valid interface name`}}},
		{"a class name outside ASCII that Python knows as the description's", "app.py",
			python + "@wagon(description='sample.interface.json')\nclass Ｓample: pass\n", []string{"app.py:2:Sample"}, 0, nil},
		{"the SDK imported as wagon", "app.py", "import caravan_rpc as wagon\n@wagon.wagon\nclass Billing: pass\n",
			[]string{"app.py:2:Billing"}, 0, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fsys := fstest.MapFS{tc.file: {Data: []byte(tc.src)}, "sample.interface.json": {Data: sample(t)}}
			res, _, err := Scan(context.Background(), fsys, wagons.Options{})
			if err != nil {
				t.Fatal(err)
			}
			checkFindings(t, res.List.Diagnostics, tc.want...)
			if got := interfaces(res.List); !slices.Equal(got, tc.rows) || len(res.References) != tc.refs {
				t.Errorf("rows %q and %d references, want %q and %d", got, len(res.References), tc.rows, tc.refs)
			}
		})
	}
}

// TestOtherEncoding: a Python file in another encoding is an error of its
// own: no row, no reference, and none of its descriptions is opened. The
// other files are read.
func TestOtherEncoding(t *testing.T) {
	fsys := fstest.MapFS{
		"a.py": {Data: []byte("# coding: latin-1\nfrom caravan_rpc import wagon\n@wagon(description='café.interface.json')\nclass Sample: pass\n")},
		"b.py": {Data: []byte("from caravan_rpc import wagon\n@wagon\nclass Sibling: pass\n")},
		"c.rs": {Data: []byte("// coding: latin-1\n#[caravan_rpc::wagon]\ntrait Rusty {}\n")},

		"café.interface.json": {Data: sample(t)},
	}
	rec := newRecorder(t, fsys, wagons.Options{})
	res, _, err := Scan(context.Background(), rec, wagons.Options{})
	if err != nil {
		t.Fatal(err)
	}
	checkFindings(t, res.List.Diagnostics, finding{"wagons.source-malformed", "a.py", 1,
		`the file cannot be read as Python: it declares the encoding "latin-1", and only UTF-8 is read`})
	if got := interfaces(res.List); !slices.Equal(got, []string{"b.py:2:Sibling", "c.rs:2:Rusty"}) || len(res.References) != 0 {
		t.Errorf("rows %q, references %v", got, res.References)
	}
	if rec.opened["café.interface.json"] != 0 {
		t.Errorf("opened %v", rec.opened)
	}
}
