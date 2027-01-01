package naming

// Region says whose region a unit is given.
type Region uint8

const (
	// NoRegion says that Caravan gives none.
	NoRegion Region = iota
	// RegionOfTarget is the one that the target states.
	RegionOfTarget
	// RegionOfCaller is the one that whoever runs the target supplies.
	RegionOfCaller
	// RegionOfEngine is the fixed one of the local bucket engine.
	RegionOfEngine
)

// RegionFacts are what the region of a unit follows from.
type RegionFacts struct {
	// Compose says that the target is a compose file, and Passthrough that it hands the
	// credentials of whoever runs it to the containers.
	Compose, Passthrough bool
	// Stated says that the target states a region.
	Stated bool
	// Anything says that Caravan gives the unit any other setting, or that Caravan
	// derived the unit.
	Anything bool
	// LocalBucket says that the unit uses a bucket of a local engine, and ManagedQueue
	// that it uses a queue which is managed, by "uses" or by a trigger.
	LocalBucket, ManagedQueue bool
}

// Regions are the regions of a unit.
type Regions struct {
	// Own is the one that the target gives the unit, whatever buckets it uses, under
	// RegionSetting. A bucket whose region has that name too adds nothing to it.
	Own Region
	// Bucket is the one that the "region" of each bucket stands for under any other name,
	// and under RegionSetting where Own is NoRegion.
	Bucket Region
}

// RegionSetting is the setting that a client of the cloud provider reads its region from,
// and the name of the region of the only bucket of a definition.
const RegionSetting = "AWS_REGION"

// RegionsOf decides which region a unit gets.
//
// The region of the local bucket engine is that of no queue. So a unit that has both is
// given the region of the target, or that of whoever supplies the queue, and the one of the
// engine goes by the name of the bucket alone.
func RegionsOf(f RegionFacts) Regions {
	switch {
	case !f.Compose:
		return Regions{Bucket: RegionOfTarget}
	case f.Passthrough && f.Anything:
		return Regions{Own: RegionOfTarget, Bucket: RegionOfTarget}
	case f.Passthrough || !f.LocalBucket:
		return Regions{}
	case !f.ManagedQueue:
		return Regions{Bucket: RegionOfEngine}
	case f.Stated:
		return Regions{Own: RegionOfTarget, Bucket: RegionOfEngine}
	}
	return Regions{Own: RegionOfCaller, Bucket: RegionOfEngine}
}
