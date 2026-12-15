package python

import (
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/wagons/source"
)

const (
	digest = "sha256:5e3d9db7912eaecd3ab152b407430aea24ee04bb44da49a94f0d34c9467ee0cc"
	triple = `("Sample", "1.0.0", "` + digest + `")`
	consts = "NAME = \"Sample\"\nVERSION = \"1.0.0\"\nDIGEST = \"" + digest + "\"\n"
)

func TestPins(t *testing.T) {
	sample := desc("sample.interface.json")
	marked := "@wagon(description=\"sample.interface.json\")\nclass Sample:\n"
	// caller is a module whose marked class, at line+0 and line+1, holds body.
	caller := func(name, head, body string, line int) row {
		return row{name: name, src: sdk + head + marked + body + "\n",
			decls: []d{{source.Calls, "Sample", sample, [][2]int{{line, 1}}}}}
	}
	refused := func(name, head, body, tail string, line int) row {
		return row{name: name, src: sdk + head + marked + body + "\n" + tail, finds: []f{{line, 1, reserved}}}
	}
	runRows(t, []row{
		caller("a tuple of literals without parentheses", "", `    __caravan_pin__ = "Sample", "1.0.0", "`+digest+`"`, 2),
		caller("a tuple in parentheses with a trailing comma", "", "    __caravan_pin__ = (\n        \"Sample\",\n        \"1.0.0\",\n        \""+digest+"\",\n    )", 2),
		caller("names bound in the module body", consts, "    __caravan_pin__ = (NAME, VERSION, DIGEST)", 5),
		caller("names bound in a module-level if, with annotations, as generated",
			"if enter():\n    NAME: Final = \"Sample\"\n    VERSION: Final = \"1.0.0\"\n    DIGEST: Final = \""+digest+"\"\n",
			"    __caravan_pin__: ClassVar[tuple[str, str, str]] = (NAME, VERSION, DIGEST)", 6),
		caller("a name bound in the else of a module-level if", "if a:\n    pass\nelse:\n    NAME = \"Sample\"\n",
			`    __caravan_pin__ = (NAME, "1.0.0", "`+digest+`")`, 6),
		refused("None", "", "    __caravan_pin__ = None", "", 2),
		refused("a bare annotation", "", "    __caravan_pin__: tuple[str, str, str]", "", 2),
		refused("deleted in the class", "", "    __caravan_pin__ = "+triple+"\n    del __caravan_pin__", "", 2),
		refused("inside an if of the class body", "", "    if True:\n        __caravan_pin__ = "+triple, "", 2),
		refused("assigned from outside the class", "", "    __caravan_pin__ = "+triple, "Sample.__caravan_pin__ = "+triple+"\n", 2),
		refused("assigned from outside the class, its name in parentheses", "", "    pass", "(Sample).__caravan_pin__ = "+triple+"\n", 2),
		refused("deleted from outside the class, its name in two pairs", "", "    __caravan_pin__ = "+triple, "del ((Sample)).__caravan_pin__\n", 2),
		refused("read by a method", "", "    __caravan_pin__ = "+triple+"\n    def pin(self):\n        return self.__caravan_pin__", "", 2),
		refused("a local variable of a method", "", "    def pin(self):\n        __caravan_pin__ = 1", "", 2),
		refused("on a class nested in the marked class", "", "    class Inner:\n        __caravan_pin__ = "+triple, "", 2),
		refused("two items", "", `    __caravan_pin__ = ("Sample", "1.0.0")`, "", 2),
		refused("four items", "", `    __caravan_pin__ = ("Sample", "1.0.0", "`+digest+`", "x")`, "", 2),
		refused("a bytes item", "", `    __caravan_pin__ = (b"Sample", "1.0.0", "`+digest+`")`, "", 2),
		refused("an f-string item", "", `    __caravan_pin__ = (f"Sample", "1.0.0", "`+digest+`")`, "", 2),
		refused("a chained assignment", "", "    __caravan_pin__ = other = "+triple, "", 2),
		refused("an augmented assignment", "", "    __caravan_pin__ += "+triple, "", 2),
		refused("a name bound twice", consts+"NAME = \"Other\"\n", "    __caravan_pin__ = (NAME, VERSION, DIGEST)", "", 6),
		refused("a name rebound in the class body", consts, "    NAME = None\n    __caravan_pin__ = (NAME, VERSION, DIGEST)", "", 5),
		refused("a name bound after the class", "", "    __caravan_pin__ = (NAME, \"1.0.0\", \""+digest+"\")", "NAME = \"Sample\"\n", 2),
		refused("a name bound to a value that is not a literal", "NAME = make()\n", "    __caravan_pin__ = (NAME, \"1.0.0\", \""+digest+"\")", "", 3),
		refused("a name bound in a module-level for", "for NAME in [\"Sample\"]:\n    pass\n", "    __caravan_pin__ = (NAME, \"1.0.0\", \""+digest+"\")", "", 4),
		refused("a name bound in an if inside an if", "if a:\n    if b:\n        NAME = \"Sample\"\n", "    __caravan_pin__ = (NAME, \"1.0.0\", \""+digest+"\")", "", 5),
		refused("a name with a global somewhere", consts+"def f():\n    global NAME\n", "    __caravan_pin__ = (NAME, VERSION, DIGEST)", "", 7),
		refused("a name with a walrus somewhere", consts+"def f():\n    return (NAME := 1)\n", "    __caravan_pin__ = (NAME, VERSION, DIGEST)", "", 7),
		refused("an undefined name", "", "    __caravan_pin__ = (NAME, \"1.0.0\", \""+digest+"\")", "", 2),
		{name: "a pin on a class with no marker is not examined", src: sdk + "class Plain:\n    __caravan_pin__ = None\n"},
		{name: "a pin on a nested marked class gives only the position warning",
			src: sdk + "def f():\n    @wagon\n    class Inner:\n        __caravan_pin__ = None\n", finds: []f{{3, 5, nested}}},
		{name: "a malformed argument comes before the pin", src: sdk + "@wagon(color=1)\nclass Sample:\n    __caravan_pin__ = None\n",
			finds: []f{{2, 1, unknown("color")}}},
		{name: "an argument that is not a literal comes first in the text", src: sdk + "@wagon(description=PATH)\nclass Sample:\n    __caravan_pin__ = None\n",
			finds: []f{{2, 1, notLiteral("description")}}},
		{name: "a generated caller whose class name is escaped, called after __name__",
			src: "import caravan_rpc as _caravan\n\nif _caravan._generated.enter(globals()):\n" +
				"    NAME: Final = \"class\"\n" +
				"    class class_(Protocol):\n        __caravan_pin__: ClassVar[tuple[str, str, str]] = (\n            NAME,\n            \"1.0.0\",\n            \"" + digest + "\",\n        )\n\n" +
				"    class_.__name__ = \"class\"\n    _caravan.wagon(description=\"sample.interface.json\")(class_)\n",
			decls: []d{{source.Calls, "class", sample, [][2]int{{13, 5}}}}},
	})
}

func TestCalls(t *testing.T) {
	runRows(t, []row{
		{name: "REF(Y)", src: sdk + "class A: ...\nwagon(A)\n", decls: []d{{source.Declares, "A", nil, [][2]int{{3, 1}}}}},
		{name: "REF(ARGS)(Y)", src: sdk + "class A: ...\nwagon()(A)\n", decls: []d{{source.Declares, "A", nil, [][2]int{{3, 1}}}}},
		{name: "X = REF(ARGS)(Y) with a description", src: sdk + "class A: ...\nX = wagon(description=\"a.interface.json\")(A)\n",
			decls: []d{{source.Declares, "A", desc("a.interface.json"), [][2]int{{3, 1}}}}},
		{name: "Y = REF(Y), the statement's own target", src: sdk + "class A: ...\nA = wagon(A)\n", decls: []d{{source.Declares, "A", nil, [][2]int{{3, 1}}}}},
		{name: "a qualified call in a module-level if", src: "import caravan_rpc\nclass A: ...\nif True:\n    caravan_rpc.wagon(A)\n",
			decls: []d{{source.Declares, "A", nil, [][2]int{{4, 5}}}}},
		{name: "__name__ between the class and the call sets the name", src: sdk + "class _A: ...\n_A.__name__ = \"Alpha\"\nAlpha = wagon(_A)\n",
			decls: []d{{source.Declares, "Alpha", nil, [][2]int{{4, 1}}}}},
		{name: "the last __name__ before the call", src: sdk + "class _A: ...\n_A.__name__ = \"One\"\n_A.__name__ = \"Two\"\nwagon(_A)\n",
			decls: []d{{source.Declares, "Two", nil, [][2]int{{5, 1}}}}},
		{name: "__name__ that is not a literal", src: sdk + "class _A: ...\n_A.__name__ = name\nwagon(_A)\n",
			finds: []f{{4, 1, notLiteral("__name__")}}},
		{name: "__name__ with an escape that cannot be read", src: sdk + "class _A: ...\n_A.__name__ = \"\\N{X}\"\nwagon(_A)\n",
			finds: []f{{4, 1, badEscape("__name__")}}},
		{name: "an empty __name__ is a stated name", src: sdk + "class A: ...\nA.__name__ = ''\nwagon(description=\"a.interface.json\")(A)\n",
			decls: []d{{source.Declares, "", desc("a.interface.json"), [][2]int{{4, 1}}}}},
		{name: "__name__ with the class in parentheses", src: sdk + "class _A: ...\n(_A).__name__ = \"Alpha\"\nwagon(_A)\n",
			decls: []d{{source.Declares, "Alpha", nil, [][2]int{{4, 1}}}}},
		{name: "__name__ set in a class body runs where it stands", src: sdk + "class X: pass\nclass Change:\n    class Inner:\n        X.__name__ = 'Y'\nwagon(X)\n",
			decls: []d{{source.Declares, "Y", nil, [][2]int{{6, 1}}}}},
		{name: "__name__ set to no literal in a class body", src: sdk + "class X: pass\nclass Change:\n    X.__name__ = name\nwagon(X)\n",
			finds: []f{{5, 1, notLiteral("__name__")}}},
		{name: "a class body that binds the class's name itself", src: sdk + "class X: pass\nclass Change:\n    X = other\n    X.__name__ = 'Y'\nwagon(X)\n",
			finds: []f{{6, 1, otherCall}}},
		{name: "__name__ set in a class body in a function", src: sdk + "class X: pass\ndef f():\n    class Change:\n        X.__name__ = 'Y'\nwagon(X)\n",
			finds: []f{{6, 1, notLiteral("__name__")}}},
		{name: "__name__ set in a function", src: sdk + "class _A: ...\ndef f():\n    _A.__name__ = \"Alpha\"\nwagon(_A)\n",
			finds: []f{{5, 1, notLiteral("__name__")}}},
		{name: "__name__ set on a local of the same name is not the class's", src: sdk + "@wagon\nclass A: ...\ndef f(A):\n    A.__name__ = \"Other\"\n",
			decls: []d{{source.Declares, "A", nil, [][2]int{{2, 1}}}}},
		{name: "__name__ set after a decorator's registration changes nothing", src: sdk + "@wagon\nclass A: ...\nA.__name__ = \"Other\"\n",
			decls: []d{{source.Declares, "A", nil, [][2]int{{2, 1}}}}},
		{name: "__name__ set after the last call changes nothing", src: sdk + "class A: ...\nwagon(A)\nA.__name__ = later()\ndef f():\n    A.__name__ = \"Other\"\n",
			decls: []d{{source.Declares, "A", nil, [][2]int{{3, 1}}}}},
		{name: "a decorator takes the class's own name whatever a function sets", src: sdk + "def f():\n    A.__name__ = \"Other\"\n@wagon\nclass A: ...\n",
			decls: []d{{source.Declares, "A", nil, [][2]int{{4, 1}}}}},
		{name: "__name__ set in a function before the class and the call", src: sdk + "def f():\n    A.__name__ = \"Other\"\nclass A: ...\nwagon(A)\n",
			finds: []f{{5, 1, notLiteral("__name__")}}},
		{name: "a bare annotation of __name__ sets nothing", src: sdk + "class A: ...\nA.__name__: str\nwagon(A)\n",
			decls: []d{{source.Declares, "A", nil, [][2]int{{4, 1}}}}},
		{name: "a class bound twice", src: sdk + "class A: ...\nA = 1\nwagon(A)\n", finds: []f{{4, 1, otherCall}}},
		{name: "a class bound by a parameter elsewhere", src: sdk + "class A: ...\nwagon(A)\ndef f(A): ...\n", finds: []f{{3, 1, otherCall}}},
		{name: "a class defined after the call", src: sdk + "wagon(A)\nclass A: ...\n", finds: []f{{2, 1, otherCall}}},
		{name: "a name that is not a class", src: sdk + "def a(): ...\nwagon(a)\n", finds: []f{{3, 1, otherCall}}},
		{name: "a class carrying another decorator", src: sdk + "@dataclass\nclass A: ...\nwagon(A)\n", finds: []f{{4, 1, otherCall}}},
		{name: "a class nested in a function", src: sdk + "def f():\n    class A: ...\nwagon(A)\n", finds: []f{{4, 1, otherCall}}},
		{name: "a call in a function whose parameter is the class's name", src: sdk + "class Meter: ...\ndef make(Meter):\n    wagon(Meter)\n", finds: []f{{4, 5, otherCall}}},
		{name: "the class and a keyword in one call", src: sdk + "class A: ...\nwagon(A, description=None)\n", finds: []f{{3, 1, otherCall}}},
		{name: "an annotated assignment", src: sdk + "class A: ...\nX: type = wagon(A)\n", finds: []f{{3, 11, otherCall}}},
		{name: "a chained assignment", src: sdk + "class A: ...\nX = Z = wagon(A)\n", finds: []f{{3, 9, otherCall}}},
		{name: "a call inside an expression", src: sdk + "class A: ...\nwagon(A) or 1\n", finds: []f{{3, 1, otherCall}}},
		{name: "a call alone, applying nothing", src: sdk + "decorate = wagon(description=None)\n", finds: []f{{2, 12, otherCall}}},
		{name: "a call in a function", src: sdk + "class A: ...\ndef f():\n    wagon(A)\n", finds: []f{{4, 5, otherCall}}},
		{name: "a call in a class body", src: sdk + "class Scope:\n    wagon = wagon(description=None)\n", finds: []f{{3, 13, otherCall}}},
		{name: "a positional argument before the class", src: sdk + "class A: ...\nclass B: ...\nwagon(A)(B)\n", finds: []f{{4, 1, badForm}}},
		{name: "the retired local in a call", src: sdk + "class A: ...\nwagon(local=True)(A)\n", finds: []f{{3, 1, retired("local")}}},
		{name: "an escape in a call's description", src: sdk + "class A: ...\nwagon(description=\"\\N{X}.interface.json\")(A)\n",
			finds: []f{{3, 1, badEscape("description")}}},
	})
}

func TestRegistrations(t *testing.T) {
	// Each marker on a class is one registration the SDK makes; the class
	// gives one declaration, at its first marker, or one finding.
	rows := []struct {
		row
		markers [][][2]int // the registrations of each declaration
	}{
		{row{name: "two equal decorators", src: "import caravan_rpc\n" + sdk + "@wagon\n@caravan_rpc.wagon()\nclass Same: ...\n",
			decls: []d{{source.Declares, "Same", nil, [][2]int{{3, 1}, {4, 1}}}}}, [][][2]int{{{3, 1}, {4, 1}}}},
		{row{name: "three equal decorators with descriptions", src: sdk + "@wagon(description=\"a.interface.json\")\n@wagon(description=(\"a\" \".interface.json\"))\n@wagon(description=r\"a.interface.json\")\nclass A: ...\n",
			decls: []d{{source.Declares, "A", desc("a.interface.json"), [][2]int{{2, 1}, {3, 1}, {4, 1}}}}}, [][][2]int{{{2, 1}, {3, 1}, {4, 1}}}},
		{row{name: "a decorator and a call statement", src: sdk + "@wagon\nclass A: ...\nwagon(A)\n",
			decls: []d{{source.Declares, "A", nil, [][2]int{{2, 1}, {4, 1}}}}}, [][][2]int{{{2, 1}, {4, 1}}}},
		{row{name: "two call statements", src: sdk + "class A: ...\nwagon(A)\nwagon()(A)\n",
			decls: []d{{source.Declares, "A", nil, [][2]int{{3, 1}, {4, 1}}}}}, [][][2]int{{{3, 1}, {4, 1}}}},
		{row{name: "different descriptions conflict", src: sdk + "@wagon(description=\"a.interface.json\")\n@wagon\nclass A: ...\n",
			finds: []f{{2, 1, conflict("A")}}}, nil},
		{row{name: "different names conflict", src: sdk + "class _A: ...\nwagon(_A)\n_A.__name__ = \"B\"\nwagon(_A)\n",
			finds: []f{{3, 1, conflict("_A")}}}, nil},
		{row{name: "a fault in one marker gives its error at that marker", src: sdk + "@wagon\n@wagon(local=True)\nclass A: ...\n",
			finds: []f{{3, 1, retired("local")}}}, nil},
		{row{name: "a bad form beside a good marker", src: sdk + "@wagon()()\n@wagon\nclass A: ...\n",
			finds: []f{{2, 1, badForm}}}, nil},
		{row{name: "malformed in a later marker comes before not-literal in an earlier one", src: sdk + "@wagon(description=PATH)\n@wagon(color=1)\nclass A: ...\n",
			finds: []f{{3, 1, unknown("color")}}}, nil},
		{row{name: "of two not-literal markers, the first in the text", src: sdk + "@wagon(**o)\n@wagon(description=PATH)\nclass A: ...\n",
			finds: []f{{2, 1, unpacked}}}, nil},
		{row{name: "nested stacked markers give one warning", src: sdk + "class Outer:\n    @wagon\n    @wagon(local=True)\n    class A: ...\n",
			finds: []f{{3, 5, nested}}}, nil},
		{row{name: "another decorator among markers gives one warning at the first marker", src: sdk + "@wagon\n@dataclass\n@wagon\nclass A: ...\n",
			finds: []f{{2, 1, otherDecorator("A")}}}, nil},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			got := recognize([]byte(r.src))
			var events [][][2]int
			for _, dc := range got.Declarations {
				var ms [][2]int
				for _, m := range dc.Markers {
					ms = append(ms, [2]int{m.Line, m.Column})
				}
				events = append(events, ms)
			}
			if !reflect.DeepEqual(events, r.markers) {
				t.Errorf("registrations: got %v, want %v", events, r.markers)
			}
		})
	}
	plain := make([]row, len(rows))
	for i, r := range rows {
		plain[i] = r.row
	}
	runRows(t, plain)
}

func TestNotListed(t *testing.T) {
	runRows(t, []row{
		{name: "a class in a def", src: sdk + "def build():\n    @wagon\n    class Inner: ...\n", finds: []f{{3, 5, nested}}},
		{name: "a class in a class", src: sdk + "class Outer:\n    @wagon\n    class Member: ...\n", finds: []f{{3, 5, nested}}},
		{name: "a class in a def whose parameter is the marker's name", src: sdk + "def deco(wagon):\n    @wagon\n    class W: ...\n", finds: []f{{3, 5, nested}}},
		{name: "a nested marker's arguments are not examined", src: sdk + "def f():\n    @wagon(version=\"1\")\n    class A: ...\n", finds: []f{{3, 5, nested}}},
		{name: "a def", src: sdk + "@wagon\ndef handler(): ...\n", finds: []f{{2, 1, notOnCls}}},
		{name: "an async def in a class", src: sdk + "class K:\n    @wagon\n    async def handler(self): ...\n", finds: []f{{3, 5, notOnCls}}},
		{name: "another decorator above", src: sdk + "@dataclass\n@wagon\nclass A: ...\n", finds: []f{{3, 1, otherDecorator("A")}}},
		{name: "another package's wagon below", src: sdk + "import trains\n@wagon\n@trains.wagon\nclass A: ...\n", finds: []f{{3, 1, otherDecorator("A")}}},
		{name: "another package's wagon above", src: sdk + "import trains\n@trains.wagon\n@wagon()\nclass A: ...\n", finds: []f{{4, 1, otherDecorator("A")}}},
		{name: "another package's wagon alone is silent", src: "import trains\n@trains.wagon\nclass A: ...\n"},
		{name: "a marker in parentheses is a reference", src: sdk + "@(wagon)\nclass A: ...\n", finds: []f{{2, 3, bareRef}}},
		{name: "a marker passed to another decorator", src: sdk + "@register(wagon)\nclass A: ...\n", finds: []f{{2, 11, bareRef}}},
		{name: "a marker in a case body and under TYPE_CHECKING is listed",
			src:   sdk + "match x:\n    case 1:\n        @wagon\n        class A: ...\nif TYPE_CHECKING:\n    @wagon\n    class B: ...\n",
			decls: []d{{source.Declares, "A", nil, [][2]int{{4, 9}}}, {source.Declares, "B", nil, [][2]int{{7, 5}}}}},
		{name: "a class pattern is a reference, not a call", src: sdk + "match x:\n    case wagon():\n        pass\n", finds: []f{{3, 10, bareRef}}},
	})
}

func TestValidName(t *testing.T) {
	for name, want := range map[string]bool{
		"Orders": true, "lower": true, "Token_Cache": true, "_x9": true,
		"": false, "9a": false, "Caf\u00e9": false, "a-b": false, "a b": false,
	} {
		if got := validName(name); got != want {
			t.Errorf("validName(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestWithoutMarkerWord(t *testing.T) {
	src := []byte(strings.Repeat("def f(x):\n    return [y for y in x if y]  # a comment\n", 2000))
	if allocs := testing.AllocsPerRun(5, func() { recognize(src) }); allocs != 0 {
		t.Errorf("a file without the marker word allocates %v times", allocs)
	}
	got := recognize([]byte("x = (\n"))
	want := source.File{Findings: []diag.Diagnostic{source.Malformed(source.Position{Offset: 4, Line: 1, Column: 5}, "Python", source.UnclosedBracket)}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("a malformed file without the marker word: got %+v", got)
	}
}

// sdkFiles returns the tracked Python files of the SDK and its conformance
// drivers.
func sdkFiles(t *testing.T) map[string][]byte {
	t.Helper()
	files := map[string][]byte{}
	for _, dir := range []string{"../../../rpc/python/src", "../../../conformance/drivers/python"} {
		err := filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
			if err != nil || e.IsDir() || !strings.HasSuffix(path, ".py") {
				return err
			}
			data, err := os.ReadFile(path)
			files[filepath.ToSlash(path)] = data
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(files) == 0 {
		t.Fatal("no files")
	}
	return files
}

func TestSDKFiles(t *testing.T) {
	files := sdkFiles(t)
	callers := 0
	for path, data := range files {
		got := recognize(data)
		for _, x := range got.Findings {
			if x.Code == diag.WagonsSourceMalformed.String() {
				t.Errorf("%s: %s at %d:%d", path, x.Message, x.Line, x.Column)
			}
		}
		if strings.Contains(path, "/described/callers/") {
			callers++
			version := path[strings.Index(path, "/callers/")+len("/callers/"):]
			version = version[:strings.IndexByte(version, '/')]
			want := "conformance-" + version + ".interface.json"
			if len(got.Declarations) != 1 || len(got.Findings) != 0 || got.Declarations[0].Role != source.Calls ||
				got.Declarations[0].Name != "Conformance" || got.Declarations[0].Description == nil ||
				*got.Declarations[0].Description != want || len(got.Declarations[0].Markers) != 1 {
				t.Errorf("%s: a generated caller gave\n%s", path, render(got))
			}
		}
		if strings.HasSuffix(path, "/conformance_described/__init__.py") {
			if len(got.Declarations) != 1 || got.Declarations[0].Role != source.Declares || got.Declarations[0].Name != "Conformance" {
				t.Errorf("%s: the hand-written declaration gave %s", path, render(got))
			}
		}
	}
	if callers == 0 {
		t.Error("no generated callers read")
	}
}

func TestMalformedInputs(t *testing.T) {
	for path, data := range sdkFiles(t) {
		n := len(data)
		cuts := map[string][]byte{
			"half":           data[:n/2],
			"thirds swapped": append(append(append([]byte{}, data[2*n/3:]...), data[n/3:2*n/3]...), data[:n/3]...),
		}
		for cut, src := range cuts {
			got := recognize(src)
			for _, x := range got.Findings {
				if x.Code == diag.WagonsSourceMalformed.String() && (len(got.Findings) != 1 || len(got.Declarations) != 0) {
					t.Errorf("%s %s: a malformed file gave more than its one finding: %s", path, cut, render(got))
				}
			}
		}
	}
}
