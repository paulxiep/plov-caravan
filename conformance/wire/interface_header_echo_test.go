package wire

import (
	"strings"
	"testing"
)

// identityTokens counts occurrences of tok in s that are tokens of their own:
// each is bounded on both sides by the ends of s or a byte outside letters,
// digits and "@", ".", "_", "-", "+". It is written apart from the code under
// test so the two can disagree.
func identityTokens(s, tok string) int {
	const set = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789@._-+"
	n := 0
	for i := 0; i+len(tok) <= len(s); i++ {
		if s[i:i+len(tok)] != tok {
			continue
		}
		before := i == 0 || !strings.ContainsRune(set, rune(s[i-1]))
		after := i+len(tok) == len(s) || !strings.ContainsRune(set, rune(s[i+len(tok)]))
		if before && after {
			n++
		}
	}
	return n
}

// Every sentence a described provider can answer, with the provider's
// identity as %s.
const (
	sentenceMissing  = "missing X-Caravan-Rpc-Interface header; provider serves %s"
	sentenceBadOwn   = "provider version is not M.n.p; provider serves %s"
	sentenceMismatch = "interface mismatch: provider serves %s"
	sentenceBadCall  = "caller version is not M.n.p; provider serves %s"
	sentenceTooNew   = "incompatible caller version %s; provider serves %s"
)

func sentenceWith(format string, args ...string) string {
	for _, a := range args {
		format = strings.Replace(format, "%s", a, 1)
	}
	return format
}

type echoCase struct {
	name            string
	providerVersion string
	header          string
	want            string
}

func echoCases() []echoCase {
	const identity = "Conformance@1.2.0"
	mismatch := sentenceWith(sentenceMismatch, identity)
	badOwn := sentenceWith(sentenceBadOwn, "Conformance@1.2")

	var cases []echoCase
	// A header that is one whole word of a sentence the provider answers
	// gives the identity alone.
	for _, w := range []string{"interface", "mismatch", "provider", "serves"} {
		cases = append(cases, echoCase{"mismatch word " + w, "1.2.0", w, identity})
	}
	for _, w := range []string{"provider", "version", "is", "not", "M.n.p", "serves"} {
		cases = append(cases, echoCase{"own version word " + w, "1.2", w, "Conformance@1.2"})
	}
	// A word of a sentence this header does not produce changes nothing: the
	// sentence it does produce does not contain it.
	for _, w := range []string{"missing", "header", "X-Caravan-Rpc-Interface", "incompatible", "caller"} {
		cases = append(cases, echoCase{"other sentence word " + w, "1.2.0", w, mismatch})
	}
	// A header that is part of a word, or a piece of punctuation inside one,
	// is not a token and keeps the whole sentence.
	for _, p := range []string{"serve", "provide", "mismatc", "nterface", "erves"} {
		cases = append(cases, echoCase{"part of a word " + p, "1.2.0", p, mismatch})
	}
	cases = append(cases,
		echoCase{"colon", "1.2.0", ":", mismatch},
		echoCase{"semicolon", "1.2", ";", badOwn},
		echoCase{"semicolon, described version", "1.2.0", ";", mismatch},
		echoCase{"bare name", "1.2.0", "Conformance", mismatch},
		echoCase{"wrong name and a version", "1.2.0", "Other@1.2.0", mismatch},
		echoCase{"name, no version after the at sign", "1.2.0", "Conformance@", sentenceWith(sentenceBadCall, identity)},
		echoCase{"unparsable version", "1.2.0", "Conformance@1.2", sentenceWith(sentenceBadCall, identity)},
		echoCase{"unparsable version, four parts", "1.2.0", "Conformance@1.2.0.1", sentenceWith(sentenceBadCall, identity)},
		echoCase{"identity as the tail of a longer name", "1.2.0", "xConformance@1.2.0", mismatch},
		echoCase{"identity as the head of a longer version", "1.2.0", "Conformance@1.2.0.1", sentenceWith(sentenceBadCall, identity)},
		echoCase{"identity repeated", "1.2.0", "Conformance@Conformance@1.2.0", sentenceWith(sentenceBadCall, identity)},
		echoCase{"newer minor: the caller's version alone may appear", "1.2.0", "Conformance@1.3.0", sentenceWith(sentenceTooNew, "1.3.0", identity)},
		echoCase{"other major", "1.2.0", "Conformance@2.0.0", sentenceWith(sentenceTooNew, "2.0.0", identity)},
		echoCase{"missing header", "1.2.0", "", sentenceWith(sentenceMissing, identity)},
		echoCase{"missing header, unparsable own version", "1.2", "", sentenceWith(sentenceMissing, "Conformance@1.2")},
		echoCase{"unparsable own version, any header", "1.2", "Conformance@1.2.0", badOwn},
	)
	return cases
}

func TestDescribedRefusalNeverEchoesHeader(t *testing.T) {
	cases := echoCases()
	if len(cases) < 30 {
		t.Fatalf("table has %d cases, want at least 30", len(cases))
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := checkInterfaceHeader(tc.header, "Conformance", tc.providerVersion)
			if err == nil {
				t.Fatalf("header %q was served, want a refusal", tc.header)
			}
			got := err.Error()
			if got != tc.want {
				t.Fatalf("header %q: got %q, want %q", tc.header, got, tc.want)
			}
			identity := "Conformance@" + tc.providerVersion
			if n := identityTokens(got, identity); n != 1 {
				t.Fatalf("header %q: %q names %s %d times as a token, want once", tc.header, got, identity, n)
			}
			if tc.header != "" {
				rest := strings.Replace(got, identity, " ", 1)
				if n := identityTokens(rest, tc.header); n != 0 {
					t.Fatalf("header %q: %q repeats it as a token of its own", tc.header, got)
				}
			}
		})
	}
}

// A served header is not a refusal, and the bare provider keeps its wording
// whatever the header says.
func TestInterfaceHeaderServedAndBare(t *testing.T) {
	for _, h := range []string{"Conformance@1.2.0", "Conformance@1.1.9", "Conformance@1.0.0"} {
		if err := checkInterfaceHeader(h, "Conformance", "1.2.0"); err != nil {
			t.Errorf("header %q: got %v, want served", h, err)
		}
	}
	bare := map[string]string{
		"":                  "missing X-Caravan-Rpc-Interface header",
		"serves":            "expected X-Caravan-Rpc-Interface: Conformance",
		"expected":          "expected X-Caravan-Rpc-Interface: Conformance",
		"Conformance@1.2.0": "expected X-Caravan-Rpc-Interface: Conformance",
	}
	for h, want := range bare {
		err := checkInterfaceHeader(h, "Conformance", "")
		if err == nil || err.Error() != want {
			t.Errorf("bare, header %q: got %v, want %q", h, err, want)
		}
	}
	if err := checkInterfaceHeader("Conformance", "Conformance", ""); err != nil {
		t.Errorf("bare name: got %v, want served", err)
	}
}
