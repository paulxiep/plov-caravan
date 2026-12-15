package python

import (
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/wagons/source"
)

// TestNormalizedIdentifiers: Python knows an identifier by its NFKC form, so
// two spellings of one name are one name wherever an identifier stands.
// Keywords, strings and comments are what is written. The letters ｗ, ｒ and
// the like are full-width; each is one character of three bytes.
func TestNormalizedIdentifiers(t *testing.T) {
	const imported = "import caravan_rpc as rpc\n"
	phantom := func(name, code string, line, col int, root string) row {
		return row{name: name, src: imported + sdk + code + "\n@" + map[bool]string{true: "wagon", false: root + ".wagon"}[root == "wagon"] + "\nclass Phantom: pass\n",
			finds: []f{{line, col, notBound(root)}}}
	}
	ledger := func(name, code string, line int) row {
		return row{name: name, src: code + "\nclass Ledger: pass\n", decls: []d{{source.Declares, "Ledger", nil, [][2]int{{line, 1}}}}}
	}
	runRows(t, []row{
		// A row the SDK would not register.
		phantom("a write of the attribute in another spelling", "rpc.ｗagon = None", 3, 1, "rpc"),
		phantom("a write through the alias in another spelling", "ｒpc.wagon = None", 3, 1, "rpc"),
		phantom("a deletion in another spelling, in parentheses", "del (ｒpc).ｗａｇｏｎ", 3, 1, "rpc"),
		phantom("the marker reassigned", "ｗagon = None", 3, 1, "wagon"),
		phantom("the marker bound by a def", "def ｗagon(): pass", 3, 1, "wagon"),
		phantom("the marker bound by a class", "class ｗagon: pass", 3, 1, "wagon"),
		phantom("the marker bound by a for", "for ｗagon in (): pass", 3, 1, "wagon"),
		phantom("the marker bound by an import", "import trains as ｗagon", 3, 1, "wagon"),
		phantom("the marker bound from another module", "from trains import ｗagon", 3, 1, "wagon"),
		phantom("the marker bound by a walrus in a function", "def f():\n    (ｗagon := 1)", 4, 5, "wagon"),
		phantom("the marker named by a global", "def f():\n    global ｗagon", 4, 5, "wagon"),
		phantom("the marker captured by a case", "match x:\n    case [ｗagon]: pass", 4, 5, "wagon"),
		phantom("the marker in mathematical letters", "𝓌𝒶𝑔𝑜𝓃 = None", 3, 1, "wagon"),

		// A row the SDK registers.
		ledger("the marker imported and used in another spelling", "from caravan_rpc import ｗagon\n@ｗagon", 2),
		ledger("the marker imported in another spelling", "from caravan_rpc import ｗagon\n@wagon", 2),
		ledger("every letter of every use, so that no byte of wagon is in the file", "from caravan_rpc import ｗａｇｏｎ\n@ｗａｇｏｎ", 2),
		ledger("the module in another spelling", "from ｃaravan_rpc import wagon\n@wagon", 2),
		ledger("as the marker's own name in another spelling is no rename", "from caravan_rpc import wagon as ｗagon\n@wagon", 2),
		ledger("the alias in another spelling", "import caravan_rpc as ｒpc\n@rpc.wagon", 2),
		ledger("the alias and the attribute, used in another spelling", "import caravan_rpc as rpc\n@ｒpc.ｗagon()", 2),
		ledger("the package in another spelling", "import ｃaravan_rpc\n@caravan_rpc.wagon", 2),
		ledger("the keyword in another spelling", "from caravan_rpc import wagon\n@wagon(ｄescription=None)", 2),
		{name: "the retired keyword in another spelling", src: sdk + "@wagon(ｌocal=True)\nclass A: pass\n", finds: []f{{2, 1, retired("local")}}},
		{name: "an unknown keyword is quoted as written", src: sdk + "@wagon(ｃolor=1)\nclass A: pass\n", finds: []f{{2, 1, unknown("ｃolor")}}},
		{name: "a renamed marker is warned under the name Python binds", src: "from caravan_rpc import ｗagon as ｓeam\n", finds: []f{{1, 1, renamed("seam")}}},

		// The name a row states.
		{name: "__name__ in another spelling", src: sdk + "class Draft: pass\nDraft.__ｎame__ = 'Ledger'\nwagon(Draft)\n",
			decls: []d{{source.Declares, "Ledger", nil, [][2]int{{4, 1}}}}},
		{name: "a class called by another spelling", src: sdk + "class Draft: pass\nｄraft = 1\nＤraft.__name__ = 'Ledger'\nwagon(Ｄraft)\n",
			decls: []d{{source.Declares, "Ledger", nil, [][2]int{{5, 1}}}}},
		{name: "a class bound twice, once in another spelling", src: sdk + "class Draft: pass\nＤraft = 1\nwagon(Draft)\n", finds: []f{{4, 1, otherCall}}},
		{name: "a class name outside ASCII, without a description, is the one written", src: sdk + "@wagon\nclass Ｆold: pass\n",
			decls: []d{{source.Declares, "Ｆold", nil, [][2]int{{2, 1}}}}},
		{name: "a class name outside ASCII, with a description, is the one the SDK registers", src: sdk + "@wagon(description='a.interface.json')\nclass Ｆold: pass\n",
			decls: []d{{source.Declares, "Fold", desc("a.interface.json"), [][2]int{{2, 1}}}}},
		{name: "a string on a class name outside ASCII", src: sdk + "class Ｆold: pass\nFold.__name__ = 'Fold'\nwagon(Ｆold)\n",
			decls: []d{{source.Declares, "Fold", nil, [][2]int{{4, 1}}}}},

		// The pin.
		{name: "a pin in another spelling", src: sdk + "@wagon\nclass Caller:\n    __caravan_ｐin__ = ('a', 'b', 'c')\n",
			decls: []d{{source.Calls, "Caller", nil, [][2]int{{2, 1}}}}},
		{name: "a pin's constant in another spelling", src: sdk + "NAME = 'a'\n@wagon\nclass Caller:\n    __caravan_pin__ = (ＮAME, 'b', 'c')\n",
			decls: []d{{source.Calls, "Caller", nil, [][2]int{{3, 1}}}}},
		{name: "a pin's constant rebound in another spelling", src: sdk + "NAME = 'a'\nＮAME = 'x'\n@wagon\nclass Caller:\n    __caravan_pin__ = (NAME, 'b', 'c')\n",
			finds: []f{{4, 1, reserved}}},
		{name: "a pin set from outside in another spelling", src: sdk + "@wagon\nclass X: pass\nＸ.__caravan_ｐin__ = ('a', 'b', 'c')\n", finds: []f{{2, 1, reserved}}},

		// What is not the same name, and what is no identifier.
		ledger("a Cyrillic letter is another letter", "import caravan_rpc as rpc\nrpc.w\u0430gon = None\n@rpc.wagon", 3),
		ledger("a string and a comment are what is written", "import caravan_rpc as rpc\nnote = 'rpc.ｗagon = None'  # rpc.ｗagon = None\n@rpc.wagon", 3),
		{name: "a string is not normalized", src: sdk + "class A: pass\nA.__name__ = 'Ｌedger'\nwagon(description='ｌ.interface.json')(A)\n",
			decls: []d{{source.Declares, "Ｌedger", desc("ｌ.interface.json"), [][2]int{{4, 1}}}}},
		ledger("a keyword in another spelling is no keyword", "from caravan_rpc import wagon\nｉf = ｄel = 1\n@wagon", 3),
		{name: "positions count the bytes written", src: sdk + "class A: ...\nｘ = [ｗagon(A)]\n", finds: []f{{3, 8, otherCall}}},
	})
	if got := recognize([]byte("ｗａｇｏｎ = (\n")); len(got.Findings) != 1 || len(got.Declarations) != 0 {
		t.Errorf("a malformed file in another spelling: %s", render(got))
	}
	long := "ｗ" + strings.Repeat("\u0301", 10000)
	if got := recognize([]byte(sdk + long + " = 1\n@wagon\nclass A: pass\n")); len(got.Declarations) != 1 || len(got.Findings) != 0 {
		t.Errorf("a name of many marks: %s", render(got))
	}
}
