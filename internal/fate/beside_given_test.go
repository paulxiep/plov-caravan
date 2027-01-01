package fate

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/paulxiep/caravan/internal/edit"
)

// What the advice says that an entry gets is held here to what the resolver gives it, on each
// target, before an edit that is offered and after it.

// given are the settings of each entry on each target, by "<entry>@<target>".
func given(t testing.TB, tree any) map[string]map[string]string {
	t.Helper()
	out := map[string]map[string]string{}
	for target := range mapOf(mapOf(tree)["targets"]) {
		for entry := range mapOf(mapOf(tree)["entries"]) {
			out[entry+"@"+target] = settingsNow(t, tree, target, entry)
		}
	}
	return out
}

// gained are the names that each entry gets on each target after an edit and not before it.
func gained(before, after map[string]map[string]string) map[string]string {
	out := map[string]string{}
	for at, now := range after {
		if names := lacks(before[at], now); len(names) > 0 {
			out[at] = strings.Join(names, " ")
		}
	}
	return out
}

const (
	engineKeys = "AWS_ACCESS_KEY_ID AWS_SECRET_ACCESS_KEY"
	caller     = `{"caller":true}`
	engine     = `{"literal":"us-east-1"}`
	besideKeys = "; the two access keys of its local bucket do not come back by any edit of the definition, because it also uses a managed resource"
)

func TestAdviceSaysWhatIsGiven(t *testing.T) {
	for _, c := range []struct {
		name, text, row string
		// message has the end of the message, says a part of the hint, and never what it is not
		// to say.
		message, says, never string
		gained               map[string]string
	}{
		{"one entry beside a managed queue",
			"entries: {api: {uses: [assets, jobs]}}\n" + twoBuckets + onPlain, "shared-type-name",
			": S3_BUCKET and S3_ENDPOINT_URL", `to use these names for the entries that use it ("api")`, "AWS_",
			map[string]string{"api@dev": "S3_BUCKET S3_ENDPOINT_URL"}},
		{"a second entry with the bucket alone",
			"entries: {api: {uses: [assets, jobs]}, solo: {uses: [assets]}}\n" + twoBuckets + onPlain, "shared-type-name",
			": S3_BUCKET, S3_ENDPOINT_URL, AWS_REGION, AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY",
			`"AWS_ACCESS_KEY_ID" and "AWS_SECRET_ACCESS_KEY" go to the entry "solo", while the entry "api" gets none of them either way`, "on the target",
			map[string]string{"api@dev": "S3_BUCKET S3_ENDPOINT_URL", "solo@dev": engineKeys[:18] + "AWS_REGION " + engineKeys[18:] + " S3_BUCKET S3_ENDPOINT_URL"}},
		{"one entry on two targets",
			"entries: {api: {uses: [assets, jobs]}}\nresources: {assets: {type: bucket}, archive: {type: bucket}, jobs: {type: queue}}\n" +
				"targets: {dev: {runtime: docker-compose}, hybrid: {runtime: docker-compose, composition: {jobs: cloud-managed}}}", "shared-type-name",
			": S3_BUCKET, S3_ENDPOINT_URL, AWS_REGION, AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY",
			`("api"); "AWS_REGION" goes to the entry "api" on the target "dev", while the entry "api" on the target "hybrid" has the region from whoever runs the compose file under that name either way; "AWS_ACCESS_KEY_ID" and "AWS_SECRET_ACCESS_KEY" go to the entry "api" on the target "dev", while the entry "api" on the target "hybrid" gets none of them either way`, "?",
			map[string]string{"api@dev": engineKeys[:18] + "AWS_REGION " + engineKeys[18:] + " S3_BUCKET S3_ENDPOINT_URL", "api@hybrid": "S3_BUCKET S3_ENDPOINT_URL"}},
		{"two managed buckets",
			"entries: {api: {uses: [assets]}}\nresources: {assets: {type: bucket}, archive: {type: bucket}}\n" +
				"targets: {dev: {runtime: docker-compose, default_composition: cloud-managed}}", "shared-type-name",
			": S3_BUCKET", `state under "settings" of the resource "bucket" as "S3_BUCKET" to use these names`, "ENDPOINT",
			map[string]string{"api@dev": "S3_BUCKET"}},
		{"an entry that the map leaves out",
			"entries: {api: {uses: [assets, jobs]}, web: {}}\nresources: {assets: {type: bucket}, jobs: {type: queue, composition: cloud-managed}}\n" +
				"targets: {dev: {runtime: docker-compose, entries: {web: container}}}", "entry-left-out",
			"on this target", besideKeys, "?",
			map[string]string{"api@dev": "AWS_REGION CARAVAN_BLOB_BACKEND CARAVAN_QUEUE_BACKEND QUEUE_URL S3_BUCKET S3_ENDPOINT_URL"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := checked(t, "name: shop\n"+c.text)
			at := slices.IndexFunc(s.found, func(f finding) bool { return f.row.id == c.row })
			if at < 0 || len(s.told[at].offers) != 1 {
				t.Fatalf("found %q", labels(s.found))
			}
			if message, hint := s.found[at].diagnostic.Message, s.told[at].hint(); !strings.HasSuffix(message, c.message) || !strings.Contains(hint, c.says) || strings.Contains(message+hint, c.never) {
				t.Errorf("it says\n  %s\n  %s", message, hint)
			}
			before, after := given(t, s.tree), s.next(t, s.told[at].offers[0].edits)
			now := given(t, after.tree)
			if got := gained(before, now); fmt.Sprint(got) != fmt.Sprint(c.gained) {
				t.Errorf("the edit gives %v, want %v", got, c.gained)
			}
			for at, settings := range now {
				managed := strings.Contains(settings["QUEUE_URL"], "caller")
				for name, from := range settings {
					if managed && strings.Contains(from, "access_key") {
						t.Errorf("%s gets %s from %s", at, name, from)
					}
				}
				if was, there := before[at]["AWS_REGION"]; there && was != settings["AWS_REGION"] {
					t.Errorf("%s has the region from %s, and had it from %s", at, settings["AWS_REGION"], was)
				}
			}
			if _, keys, _ := ofBeside(after); keys < 0 {
				t.Errorf("the notice about the keys asks for something")
			}
		})
	}
}

// TestEditsOfANameAndOfTheRegion makes the two edits alone and in both orders.
func TestEditsOfANameAndOfTheRegion(t *testing.T) {
	for _, uses := range []string{"api: {uses: [assets, jobs]}", "api: {uses: [assets, jobs]}, solo: {uses: [assets]}"} {
		text := "name: shop\nentries: {" + uses + "}\n" + twoBuckets + onPlain
		s := checked(t, text)
		edits := map[string][]edit.Edit{}
		for i, f := range s.found {
			for _, o := range s.told[i].offers {
				edits[f.row.id] = o.edits
			}
		}
		names, region := edits["shared-type-name"], edits["bucket-region"]
		if len(names) == 0 || len(region) == 0 {
			t.Fatalf("found %q", labels(s.found))
		}
		is := func(what string, tree any, want string) string {
			t.Helper()
			all := given(t, tree)
			if got := all["api@dev"]["AWS_REGION"]; got != want {
				t.Errorf("%s: the region is from %s, want %s", what, got, want)
			}
			if got := all["api@dev"]["ASSETS_REGION"] + all["api@dev"]["AWS_ACCESS_KEY_ID"]; strings.Contains(got, "caller") {
				t.Errorf("%s: the bucket has the region of the target: %s", what, got)
			}
			return fmt.Sprint(all)
		}
		is("as it is", s.tree, caller)
		is("the names", s.next(t, names).tree, caller)
		is("the region", s.next(t, region).tree, engine)
		one := is("the names and then the region", s.next(t, names).next(t, region).tree, engine)
		other := is("the region and then the names", s.next(t, region).next(t, names).tree, engine)
		if one != other {
			t.Errorf("the two orders give\n%s\n%s", one, other)
		}
		if old := formerSettings(t, text, "dev", "api")["AWS_REGION"]; `{"literal":"`+old+`"}` != engine {
			t.Errorf("the old compiler wrote %q", old)
		}
	}
}

// TestNoticesBesideResolve: without an edit each file with one of the two notices loads, and its
// target gives what the notices say.
func TestNoticesBesideResolve(t *testing.T) {
	for _, c := range []struct{ target, region string }{
		{"runtime: docker-compose", caller},
		{"runtime: docker-compose, region: eu-west-1", `{"literal":"eu-west-1"}`},
		{"runtime: docker-compose, region: us-east-1", engine},
		{"runtime: docker-compose, creds_passthrough: true, region: eu-west-1, backend: {bucket: b, lock_table: l}", `{"literal":"eu-west-1"}`},
	} {
		for _, uses := range []string{"uses: [photos, jobs]", "uses: [photos], triggers: [{queue: {from: jobs}}]"} {
			tree := read(t, "name: shop\nentries: {api: {"+uses+"}}\nresources: {photos: {type: bucket}, jobs: {type: queue, composition: cloud-managed}}\ntargets: {dev: {"+c.target+"}}").Tree
			now := settingsNow(t, tree, "dev", "api")
			if now["AWS_REGION"] != c.region || now["AWS_ACCESS_KEY_ID"]+now["AWS_SECRET_ACCESS_KEY"] != "" || now["S3_BUCKET"] == "" {
				t.Errorf("%s, %s: %v", c.target, uses, now)
			}
		}
	}
}
