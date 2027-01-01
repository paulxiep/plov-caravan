package resolve

import "strings"

// rowKinds has each thing that a target can refuse, by what tells it in a finding, with
// the kinds of targets that refuse it.
var rowKinds = func() map[string][]string {
	all, aws := []string{"compose", "passthrough", "aws"}, []string{"aws"}
	compose, creates := all[:2], all[1:]
	return map[string][]string{
		"target.external": all, "target.external beside another": all,
		"target.secret-store": all, "target.secret-not-delivered": compose,
		"target.access-level read": all, "target.access-level consumer": all, "target.access-level": all,
		"target.http-trigger": aws, "target.cron": all, "target.queue-batch": all, "target.singleton": aws,
		"target.volume": all, "target.kv": all, "target.local-engine": aws, "target.no-entry": aws, "target.selector-conflict": compose,
		"target.python-provider-apart": all, "target.provider-apart": all, "target.function-provider": aws, "target.provider-no-sdk": all,
		"target.across-code-sets": all, "target.across-code-sets interface": all, "target.function-caller": aws, "target.caller-no-sdk": all,
		"target.resource-property": all, "target.state-backend-required": creates,
	}
}()

// sweepRows writes each row with each of its kinds, as "what on kind".
func sweepRows() []string {
	var out []string
	for _, what := range sortedKeys(rowKinds) {
		for _, kind := range rowKinds[what] {
			out = append(out, what+" on "+kind)
		}
	}
	return out
}

// refusedRows tells the rows that findings come from, as sweepRows writes them.
func refusedRows(c sweepCase, found []Finding) map[string]bool {
	kinds := map[string]string{}
	for _, t := range c.sweepTargets() {
		kinds[t.id] = t.kind
	}
	type thing struct{ target, id string }
	external, others, out := map[thing]bool{}, map[thing]bool{}, map[string]bool{}
	for _, f := range found {
		what, at := f.Code.String(), thing{f.Target, f.Subject.ID}
		if !isRefusal(what) {
			continue
		}
		switch what {
		case "target.external":
			external[at] = true
		case "target.access-level":
			if access := f.Subject.Part[strings.LastIndex(f.Subject.Part, " ")+1:]; access == "read" || access == "consumer" {
				what += " " + access
			}
		case "target.across-code-sets":
			if f.Subject.Part == "interface" {
				what += " interface"
			}
		}
		if f.Code.String() != "target.external" {
			others[at] = true
		}
		out[what+" on "+kinds[f.Target]] = true
	}
	// A thing that is placed external and is refused for another reason has both.
	for at := range external {
		if others[at] {
			out["target.external beside another on "+kinds[at.target]] = true
		}
	}
	return out
}
