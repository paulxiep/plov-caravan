package structure

import (
	"reflect"
	"slices"
	"testing"

	"github.com/paulxiep/caravan/internal/display"
)

// TestFormerWords: the sources are asked about each word that the older format had, with
// the whole value and the pointer of the word. The hint is then theirs, and the code and
// the message are as they were. Of any other row no source is asked.
func TestFormerWords(t *testing.T) {
	target := func(s string) string { return `"targets":{"cloud":{` + s + `}}` }
	for _, c := range []struct {
		members, pointer string
		asked            bool
	}{
		{`"resources":{"x":{"type":"stream"}}`, "/resources/x/type", true},
		{`"resources":{"x":{"type":"llm"}}`, "/resources/x/type", true},
		{`"entries":{"web":{"triggers":[{"stream":{}}]}}`, "/entries/web/triggers/0/stream", true},
		{target(`"runtime":"aws","entries":{"web":"lambda"}`), "/targets/cloud/entries/web", true},
		{target(`"runtime":"aws","entries":{"web":"batch"}`), "/targets/cloud/entries/web", true},
		{`"resources":{"x":{"type":"cache","composition":"by-id"}}`, "/resources/x/composition", true},
		{target(`"runtime":"aws","default_composition":"by-id"`), "/targets/cloud/default_composition", true},
		{target(`"runtime":"aws","composition":{"x":"by-id"}`), "/targets/cloud/composition/x", true},
		{target(`"runtime":"aws","composition":{"x":{"mode":"by-id"}}`), "/targets/cloud/composition/x/mode", true},
		{target(`"runtime":"fargate"`), "/targets/cloud/runtime", true},
		{target(`"runtime":"aws","seams":{"Billing":"lambda"}`), "/targets/cloud/seams/Billing", true},

		// The older format did not have these, or has them again in a later version.
		{target(`"runtime":"aws","entries":{"web":"function"}`), "/targets/cloud/entries/web", false},
		{target(`"runtime":"aws","dns_zone":"x"`), "/targets/cloud/dns_zone", false},
		{`"entries":{"web":{"triggers":[{"http":{"public":true}}]}}`, "/entries/web/triggers/0/http/public", false},
		// What is wrong here is that the trigger has two keys.
		{`"entries":{"web":{"triggers":[{"http":{},"stream":{}}]}}`, "/entries/web/triggers/0/stream", false},
	} {
		v := with(t, c.members)
		var asked []Asked
		knows := func(q Asked) (string, string) { asked = append(asked, q); return "what became of it", "" }
		knowsNothing := func(Asked) (string, string) { return "", "" }

		alone := advised(definition(t).Diagnose(v, Given{View: display.Built()}))
		if len(alone) != 1 || alone[0].Exact != c.pointer {
			t.Fatalf("%s: got %+v", c.members, alone)
		}
		if got := advised(definition(t).Diagnose(v, Given{View: display.Built(), KeyHints: []KeyHint{knowsNothing}})); !slices.Equal(got, alone) {
			t.Errorf("%s: with a source that knows nothing, got %+v, want %+v", c.members, got, alone)
		}
		for _, plain := range []bool{true, false} {
			asked = nil
			given := Given{View: display.Built(), KeyHints: []KeyHint{knows}, Plain: func(p string, _ bool) bool { return plain || p != c.pointer }}
			got := advised(definition(t).Diagnose(v, given))
			if len(got) != 1 {
				t.Fatalf("%s: got %+v", c.members, got)
			}
			if !c.asked {
				if len(asked) != 0 || got[0].Hint == "what became of it" {
					t.Errorf("%s: a source was asked, for %+v", c.members, got[0])
				}
				continue
			}
			if len(asked) != 1 || asked[0].Pointer != c.pointer || asked[0].Advise != plain || !reflect.DeepEqual(asked[0].Value, v) {
				t.Errorf("%s: asked %+v", c.members, asked)
			}
			want := alone[0]
			want.Hint, want.Withheld = "what became of it", !plain
			if got[0] != want {
				t.Errorf("%s: got %+v, want %+v", c.members, got[0], want)
			}
		}
	}
}
