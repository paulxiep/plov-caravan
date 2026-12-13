package description_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/conformance/wire/description"
)

func TestParseVersion(t *testing.T) {
	good := map[string]description.Version{
		"0.0.0":                {},
		"1.2.3":                {Major: 1, Minor: 2, Patch: 3},
		"10.20.30":             {Major: 10, Minor: 20, Patch: 30},
		"1.2.9007199254740991": {Major: 1, Minor: 2, Patch: 9007199254740991},
		"9007199254740991.0.0": {Major: 9007199254740991},
		"0.9007199254740991.0": {Minor: 9007199254740991},
		"1.0.0":                {Major: 1},
	}
	for in, want := range good {
		got, err := description.ParseVersion(in)
		if err != nil || got != want {
			t.Errorf("ParseVersion(%q) = %v, %v; want %v", in, got, err, want)
		}
		if got.String() != in {
			t.Errorf("Version(%q).String() = %q", in, got.String())
		}
	}
	bad := []string{
		"", "1", "1.2", "1.2.3.4", "01.2.0", "1.02.0", "1.2.00", "1.2.0-rc1", "+1.2.0", "1.+2.0",
		"-1.2.0", "1_0.2.0", "1.2.0 ", " 1.2.0", "1. 2.0", "1..0", ".1.2", "1.2.", "1.2.0\n",
		"1.2.١", "１.2.0", "1.2.9007199254740992", "1.2.99999999999999999999",
		"9007199254740992.0.0", "0.9007199254740992.0", "1.2.18446744073709551616", "a.b.c", "1.2.0x1",
	}
	for _, in := range bad {
		if v, err := description.ParseVersion(in); err == nil {
			t.Errorf("ParseVersion(%q) = %v, want an error", in, v)
		}
	}
}

func TestVersionServes(t *testing.T) {
	p := description.Version{Major: 1, Minor: 2, Patch: 0}
	cases := map[description.Version]bool{
		{Major: 1, Minor: 2, Patch: 0}:                true,
		{Major: 1, Minor: 2, Patch: 7}:                true,
		{Major: 1, Minor: 1, Patch: 9}:                true,
		{Major: 1, Minor: 0, Patch: 0}:                true,
		{Major: 1, Minor: 3, Patch: 0}:                false,
		{Major: 2, Minor: 0, Patch: 0}:                false,
		{Major: 0, Minor: 2, Patch: 0}:                false,
		{Major: 1, Minor: 2, Patch: 9007199254740991}: true,
	}
	for c, want := range cases {
		if got := p.Serves(c); got != want {
			t.Errorf("1.2.0 serves %v = %v, want %v", c, got, want)
		}
	}
}

// TestVersionBoundInFile is the version bound on the patch component, for a
// description file: 2^53−1 is accepted and 2^53 refused as version-grammar.
func TestVersionBoundInFile(t *testing.T) {
	base := string(mustRead(t, canonicalDir+"/accept/minimal.interface.json"))
	if !strings.Contains(base, `"version": "1.0.0"`) {
		t.Fatalf("minimal.interface.json no longer has version 1.0.0")
	}
	ok := strings.Replace(base, `"1.0.0"`, `"1.2.9007199254740991"`, 1)
	d, err := description.Read([]byte(ok))
	if err != nil {
		t.Fatalf("patch 9007199254740991 refused: %v", err)
	}
	if d.Identity() != "Sample@1.2.9007199254740991" {
		t.Fatalf("identity %q", d.Identity())
	}
	over := strings.Replace(base, `"1.0.0"`, `"1.2.9007199254740992"`, 1)
	_, err = description.Read([]byte(over))
	var diag *description.Diagnostic
	if !errors.As(err, &diag) || diag.Rule != description.RuleVersionGrammar || diag.Line != 11 || diag.Column != 14 {
		t.Fatalf("patch 9007199254740992: %v, want version-grammar at 11:14", err)
	}
}
