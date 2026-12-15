package python

import (
	"testing"

	"github.com/paulxiep/caravan/internal/diag"
	"github.com/paulxiep/caravan/internal/wagons/source"
)

func otherEncoding(nm string) func(source.Position) diag.Diagnostic {
	return func(p source.Position) diag.Diagnostic { return source.OtherEncoding(p, nm) }
}

// TestEncoding: a file that declares another encoding than UTF-8 gives one
// error and nothing else, whether or not the word wagon is in its bytes. The
// declaration counts only where Python looks for it.
func TestEncoding(t *testing.T) {
	const marked = sdk + "@wagon\nclass A: pass\n"
	refused := func(name, head string, line, col int, nm string) row {
		return row{name: name, src: head + marked, finds: []f{{line, col, otherEncoding(nm)}}}
	}
	// lines is the number of lines in head.
	read := func(name, head string, lines int) row {
		return row{name: name, src: head + marked, decls: []d{{source.Declares, "A", nil, [][2]int{{lines + 2, 1}}}}}
	}
	runRows(t, []row{
		{name: "an ASCII file whose escapes Python decodes",
			src:   "# coding: unicode_escape\nimport caravan_rpc as rpc\nrpc.\\u0077agon = lambda cls: cls\n@rpc.wagon\nclass Phantom: pass\n",
			finds: []f{{1, 1, otherEncoding("unicode_escape")}}},
		{name: "a Latin-1 letter that normalizes to one of wagon's",
			src:   "# coding: latin-1\nimport caravan_rpc as rpc\nrpc.w\xaagon = lambda cls: cls\n@rpc.wagon\nclass Phantom: pass\n",
			finds: []f{{1, 1, otherEncoding("latin-1")}}},
		{name: "a description path in another encoding",
			src:   "# coding: latin-1\n" + sdk + "@wagon(description='café.interface.json')\nclass Sample: pass\n",
			finds: []f{{1, 1, otherEncoding("latin-1")}}},
		{name: "a file without the word wagon", src: "# coding: utf-7\nx = 1\n", finds: []f{{1, 1, otherEncoding("utf-7")}}},
		{name: "before any other fault of the file", src: "# coding: latin-1\nx = (\n", finds: []f{{1, 1, otherEncoding("latin-1")}}},
		refused("on the second line, after a shebang", "#!/usr/bin/env python3\n# -*- coding: latin-1 -*-\n", 2, 1, "latin-1"),
		refused("on the second line, after a blank one", " \t\f\n# coding: latin-1\n", 2, 1, "latin-1"),
		refused("on the second line, after CRLF", "# a note\r\n# coding: cp1252\r\n", 2, 1, "cp1252"),
		refused("after whitespace, at the comment", " \t# coding: latin-1\n", 1, 3, "latin-1"),
		refused("in the form Vim reads", "# vim: set fileencoding=iso-8859-15 :\n", 1, 1, "iso-8859-15"),
		refused("after a word that only looks like one", "# coding is coding: coding=koi8-r\n", 1, 1, "coding"),
		refused("after an empty one", "# coding: ; coding=koi8-r\n", 1, 1, "koi8-r"),
		refused("the first of two lines that declare one", "# coding: latin-1\n# coding: utf-8\n", 1, 1, "latin-1"),
		refused("after a byte order mark", "\ufeff# coding: latin-1\n", 1, 4, "latin-1"),
		refused("an encoding no Python has", "# coding: klingon\n", 1, 1, "klingon"),
		{name: "a lone carriage return ends a line", src: "# a note\r# coding: latin-1\r" + marked, finds: []f{{1, 10, otherEncoding("latin-1")}}},

		read("utf-8", "# -*- coding: utf-8 -*-\n", 1),
		read("UTF_8, after a shebang", "#!/usr/bin/env python3\n# coding=UTF_8\n", 2),
		read("utf8", "# coding: utf8\n", 1),
		read("utf-8 with a suffix, as Emacs writes it", "# -*- coding: utf-8-unix -*-\n", 1),
		read("ascii", "# coding: us-ascii\n", 1),
		{name: "a byte order mark, with and without a declaration", src: "\ufeff# coding: utf-8\n" + marked, decls: []d{{source.Declares, "A", nil, [][2]int{{3, 1}}}}},
		read("the first declaration decides", "# coding: utf-8\n# coding: latin-1\n", 2),
		read("on the third line it is a comment", "#!/usr/bin/env python3\n# a note\n# coding: latin-1\n", 3),
		read("after a statement on the first line", "x = 1\n# coding: latin-1\n", 2),
		read("after a statement on its own line", "x = 1  # coding: latin-1\n", 1),
		read("after a docstring opened on the first line", "\"\"\"\n# coding: latin-1\n\"\"\"\n", 3),
		read("in a string", "x = '# coding: latin-1'\n", 1),
		read("a comment about coding", "# coding style: see the guide\n# encoding is UTF-8\n", 2),
	})
}

func TestReadAsUTF8(t *testing.T) {
	for nm, want := range map[string]bool{
		"utf-8": true, "UTF-8": true, "utf_8": true, "Utf8": true, "U8": true, "utf": true, "cp65001": true, "utf-8-sig": true,
		"ascii": true, "US_ASCII": true, "utf-7": false, "utf-16": false, "latin-1": false, "unicode_escape": false,
		"raw_unicode_escape": false, "mbcs": false, "utf-80": false, "idna": false,
	} {
		if readAsUTF8(nm) != want {
			t.Errorf("readAsUTF8(%q) = %v", nm, !want)
		}
	}
}
