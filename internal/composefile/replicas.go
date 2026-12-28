package composefile

import "slices"

// Replicas is what the bytes show of how many replicas a service runs.
type Replicas struct {
	State  ReplicasState
	Count  int    // the number, for ReplicasOne and ReplicasOther
	Reason Reason // why the count is not settled, for ReplicasUnsettled
	Shared bool   // a number the count comes from is Shared, see Port.Shared
	// At is where the number is written, or what leaves the count open, or the service
	// when nothing is stated.
	At Place
}

// ReplicasState is one of four answers, of which exactly one holds.
type ReplicasState int

const (
	ReplicasUnsettled ReplicasState = iota // the bytes do not show it
	ReplicasOne                            // shown to be one
	ReplicasOther                          // shown to be another number, 0 included
	ReplicasNotStated                      // neither a number nor a mode but replicated is stated, so it is one
)

// Reason says why the bytes do not settle something.
type Reason int

const (
	ReasonNone       Reason = iota
	ReasonVariable          // a variable: in Mode, or else in the one of DeployReplicas and Scale that is stated
	ReasonGlobal            // deploy.mode is global or global-job, which is one task on every node
	ReasonMode              // deploy.mode is another word than replicated and these two
	ReasonBothStated        // scale and deploy.replicas are both stated, and not both are numbers
	ReasonExtends           // the service has extends, and what it brings in could decide it
	ReasonInclude           // the file includes another, which could state it for the service too
)

// Replicas returns what is shown of the count.
//
// Docker Compose takes scale before deploy.replicas. So a number above one is shown
// whatever else is open where scale states it, and under deploy.replicas only where
// nothing can state a scale: the service states none, not as a variable either, and has
// no other source, see below. A number that is there and is not shown still leaves the
// count unsettled, which is reason enough to refuse a singleton, and is no evidence of
// what the count is. Any other number, or none, is shown only when the mode is settled
// too: replicated, or not stated. scale and deploy.replicas as two different numbers are
// a finding, so where both are numbers they are one.
//
// Where the service has another source, see OtherSource, one or none is shown only when
// the service itself states all three: scale and deploy.replicas as the same number, and
// deploy.mode as replicated. The other source can supply any key that the service leaves
// out, and a count under either key goes for the service. That Docker Compose refuses two
// counts that differ is no help, since it does not always: it lets them pass for a service
// that a profile switches off, also when it is asked for that service by name.
func (s Service) Replicas() Replicas {
	f := s.fields()
	numbers, open := []Number{}, []Number{}
	for _, n := range []Number{f.replicas, f.scale} {
		switch {
		case n.Settled:
			numbers = append(numbers, n)
		case n.Stated:
			open = append(open, n)
		}
	}
	shown := func(state ReplicasState) Replicas {
		shared := slices.ContainsFunc(numbers, func(n Number) bool { return n.Shared })
		return Replicas{State: state, Count: numbers[0].Value, Shared: shared, At: numbers[0].At}
	}
	source, sourceAt, other := s.OtherSource()
	if len(numbers) > 0 && numbers[0].Value > 1 && (f.scale.Settled || !other && !f.scale.Stated) {
		return shown(ReplicasOther)
	}
	unsettled := func(r Reason, at Place) Replicas { return Replicas{Reason: r, At: at} }
	switch {
	case f.mode.Stated && !f.mode.Literal:
		return unsettled(ReasonVariable, f.mode.At)
	case f.mode.Text == "global" || f.mode.Text == "global-job":
		return unsettled(ReasonGlobal, f.mode.At)
	case f.mode.Stated && f.mode.Text != "replicated":
		return unsettled(ReasonMode, f.mode.At)
	case len(open) > 0 && f.replicas.Stated && f.scale.Stated:
		return unsettled(ReasonBothStated, open[0].At)
	case len(open) > 0:
		return unsettled(ReasonVariable, open[0].At)
	case other && !(len(numbers) == 2 && f.mode.Stated):
		return unsettled(source, sourceAt)
	case len(numbers) == 0:
		return Replicas{State: ReplicasNotStated, At: f.at}
	case numbers[0].Value == 1:
		return shown(ReplicasOne)
	}
	return shown(ReplicasOther)
}
