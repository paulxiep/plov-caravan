package fate

import (
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/resolve"
)

// An entry that a map left out brings what it asks for when it is listed. A target that could be
// used can then be refused, which no offer wrote, and the offer says so.
func TestListingAnEntryTellsWhatItBrings(t *testing.T) {
	const triggers, all = "; its triggers and whatever else it asks for then count on this target too, and are refused where they are not supported yet", "; whatever it asks for then counts on this target too, and is refused where it is not supported yet"
	for _, c := range []struct {
		name, entry, says string
		refused           []string // on the target, once the entry is listed
	}{
		{"several messages", "uses: [jobs], triggers: [{queue: {from: jobs, batch: 10}}]", triggers, []string{"target.queue-batch"}},
		{"a schedule", "uses: [jobs], triggers: [{cron: {schedule: '0 9 * * 1', path: /daily}}]", triggers, []string{"target.cron"}},
		{"one message", "uses: [jobs], triggers: [{queue: {from: jobs}}]", triggers, nil},
		{"no trigger", "uses: [jobs]", all, nil},
		{"two engines", "uses: [jobs, mail]", all, []string{"target.selector-conflict"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			text := "name: shop\nresources: {jobs: {type: queue}, mail: {type: queue, variant: rabbitmq}}\nentries: {api: {" + c.entry + "}, web: {}}\ntargets: {dev: {runtime: docker-compose, entries: {web: container}}}\n"
			s := checked(t, text)
			i := slices.IndexFunc(s.found, func(f finding) bool { return f.row.id == "entry-left-out" })
			if hint := s.told[i].hint(); !strings.Contains(hint, c.says) {
				t.Errorf("the hint is %s", hint)
			}
			after := s.next(t, s.told[i].offers[0].edits)
			refused := func(s step) (out []string) {
				r, loads := resultOf(t, s)
				if !loads {
					t.Fatal("the file does not load")
				}
				for _, f := range r.Findings {
					if strings.HasPrefix(f.Code.String(), "target.") {
						out = append(out, f.Code.String())
					}
				}
				return out
			}
			if got := refused(s); len(got) > 0 {
				t.Errorf("refused before: %v", got)
			}
			if got := refused(after); !slices.Equal(got, c.refused) {
				t.Errorf("refused after: %v, and not %v", got, c.refused)
			}
			// The check of a migration catches an offer that does not say it.
			_, wrong, _ := judged(t, text, []step{s, after})
			quiet := s
			quiet.told = slices.Clone(s.told)
			mute := *s.told[i].hit.row
			mute.advise = func(f *file, h hit) advice {
				a := s.told[i].hit.row.advise(f, h)
				a.after = phraseOf(func() string { return " to keep them" })
				return a
			}
			quiet.told[i].hit.row = &mute
			_, silent, _ := judged(t, text, []step{quiet, after})
			if len(wrong) > 0 || len(silent) != len(c.refused) {
				t.Errorf("told of it: %v; told nothing: %v", wrong, silent)
			}
		})
	}
	// Where the file before does not load, its map says that the entry was not there.
	way := []step{{tree: map[string]any{"targets": map[string]any{"dev": map[string]any{"entries": map[string]any{}}}, "other": 1}},
		{tree: map[string]any{"targets": map[string]any{"dev": map[string]any{"entries": map[string]any{"api": "container"}}}}}}
	if toldOfAll(t, way, resolve.Finding{Target: "dev", Subject: resolve.Subject{Kind: resolve.OfEntry, ID: "api"}}, resolve.Result{}) {
		t.Error("an entry that is new on the target is not noticed in a file that does not load")
	}
}
