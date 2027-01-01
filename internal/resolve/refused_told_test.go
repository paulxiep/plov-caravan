package resolve

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/paulxiep/caravan/internal/diag"
)

// refusedOn writes the findings about what one target cannot do. Each has its code, the
// target, what it is about, and the part of the definition it stands at, which is the key
// that decided what is refused. Every test takes the places from here.
type refusedOn string

// told writes one finding. The rest of a code is without its area.
func (on refusedOn) told(code string, about Kind, id, part, pointer string) string {
	return wrote("target."+code, string(on), about, id, part, pointer)
}

// wrote writes a finding as "code@target kind id (part) pointer".
func wrote(code, target string, about Kind, id, part, pointer string) string {
	if target != "" {
		code += "@" + target
	}
	return fmt.Sprintf("%s %s %s (%s) %s", code, about, id, part, pointer)
}

func (on refusedOn) part(rest string) string { return "/targets/" + string(on) + rest }

func (on refusedOn) externalEntry(id string) string {
	return on.told("external", OfEntry, id, "placement", on.part("/entries/"+id))
}

// wagon is for the codes that are about where a wagon is placed.
func (on refusedOn) wagon(code string) string {
	return on.told(code, OfWagon, "Billing", "placement", on.part("/seams/Billing"))
}

func (on refusedOn) interfaceUnread() string {
	return on.told("across-code-sets", OfWagon, "Billing", "interface", "/seams/Billing/interface")
}

func (on refusedOn) store(secret string) string {
	return on.told("secret-store", OfSecret, secret, "from", "/secrets/"+secret+"/from")
}

func (on refusedOn) undelivered(entry string, i int, secret string) string {
	return on.told("secret-not-delivered", OfEntry, entry, "uses "+secret, item("/entries/"+entry+"/uses", i))
}

// access takes the resource with the access, as in "jobs consumer".
func (on refusedOn) access(entry string, i int, use string) string {
	return on.told("access-level", OfEntry, entry, "uses "+use, item("/entries/"+entry+"/uses", i)+"/access")
}

func (on refusedOn) http(entry string, i int) string {
	return on.told("http-trigger", OfTrigger, entry, "http", item("/entries/"+entry+"/triggers", i)+"/http")
}

func (on refusedOn) cron(entry string, i int, path string) string {
	return on.told("cron", OfTrigger, entry, "cron "+path, item("/entries/"+entry+"/triggers", i)+"/cron")
}

func (on refusedOn) batch(entry string, i int, queue string) string {
	return on.told("queue-batch", OfTrigger, entry, "queue "+queue, item("/entries/"+entry+"/triggers", i)+"/queue/batch")
}

func (on refusedOn) singleton(entry string) string {
	return on.told("singleton", OfEntry, entry, "singleton", "/entries/"+entry+"/singleton")
}

// noType is for a volume and a kv.
func (on refusedOn) noType(code, resource string) string {
	return on.told(code, OfResource, resource, "type", "/resources/"+resource+"/type")
}

func (on refusedOn) property(resource, key string) string {
	return on.told("resource-property", OfResource, resource, key, "/resources/"+resource+"/"+key)
}

// overridden is for a variant that the target's own override states.
func (on refusedOn) overridden(resource string) string {
	return on.told("resource-property", OfResource, resource, "variant", on.part("/composition/"+resource+"/variant"))
}

// localEngine takes the key that decided the mode. Where none did, that is the resource.
func (on refusedOn) localEngine(resource, decided string) string {
	return on.told("local-engine", OfResource, resource, "composition", decided)
}

// selectors takes the type of what the entry cannot have together.
func (on refusedOn) selectors(entry, kind string) string {
	return on.told("selector-conflict", OfEntry, entry, "selector "+kind, "/entries/"+entry)
}

func (on refusedOn) noEntry() string {
	return on.told("no-entry", OfTarget, string(on), "entries", on.part("/entries"))
}

func (on refusedOn) backend() string {
	return on.told("state-backend-required", OfTarget, string(on), "backend", on.part(""))
}

// noSDK is the warning about the language of an entry.
func noSDK(entry string) string {
	return wrote("definition.language-no-sdk", "", OfEntry, entry, "language", "/entries/"+entry+"/language")
}

// toldWhole writes all that is compared of some findings.
func toldWhole(found []Finding) []string {
	var out []string
	for _, f := range found {
		out = append(out, wrote(f.Code.String(), f.Target, f.Subject.Kind, f.Subject.ID, f.Subject.Part, f.Pointer))
	}
	return out
}

func isRefusal(told string) bool { return strings.HasPrefix(told, "target.") }

// sameTold compares all findings with what is expected.
func sameTold(t *testing.T, found []Finding, want []string) {
	t.Helper()
	got := toldWhole(found)
	slices.Sort(got)
	want = slices.Sorted(slices.Values(want))
	if !slices.Equal(got, want) {
		t.Errorf("got\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

// refusedCase is a definition with all its findings.
type refusedCase struct {
	name, text string
	files      fstest.MapFS
	// compose is the compose file. When empty there is one with a service for each entry.
	compose string
	want    []string
	// states has the state of some targets, as givenState writes it.
	states map[string]string
	// noEdit are those of want that offer nothing to do.
	noEdit []string
}

func (c refusedCase) check(t *testing.T) Result {
	t.Helper()
	d := loaded(t, head+c.text)
	in := Inputs{Compose: composeFor(d)}
	if c.compose != "" {
		in.Compose.Data = []byte(c.compose)
	}
	if c.files != nil {
		in.Source = c.files
	}
	return Check(d, in, EveryTarget())
}

// judge compares the findings and the states. It also looks at what offers nothing
// to do.
func (c refusedCase) judge(t *testing.T, r Result) {
	t.Helper()
	sameTold(t, r.Findings, c.want)
	for _, one := range c.noEdit {
		if !slices.Contains(c.want, one) {
			t.Errorf("the case does not expect %s", one)
		}
	}
	for i, f := range r.Findings {
		if one := toldWhole(r.Findings[i : i+1])[0]; slices.Contains(c.noEdit, one) && len(f.Fixes) > 0 {
			t.Errorf("%s offers %+v", one, f.Fixes)
		}
	}
	for _, target := range slices.Sorted(maps.Keys(c.states)) {
		got, want := givenState(r, target), c.states[target]
		if got != want {
			t.Errorf("%s is %q, and not %q", target, got, want)
		}
	}
}

func judgeRefused(t *testing.T, cases []refusedCase) {
	t.Helper()
	names := map[string]bool{}
	for _, c := range cases {
		if names[c.name] {
			t.Errorf("two cases are named %q", c.name)
		}
		names[c.name] = true
		t.Run(c.name, func(t *testing.T) {
			r := c.check(t)
			c.judge(t, r)
			if t.Failed() {
				t.Log(c.text)
			}
		})
	}
}

// Every code that these tests expect is one that a target can refuse something with.
func TestRefusedCodesAreKnown(t *testing.T) {
	for row := range rowKinds {
		code, _, _ := strings.Cut(row, " ")
		if _, ok := diag.Lookup(code); !ok {
			t.Errorf("there is no code %s", code)
		}
	}
}
