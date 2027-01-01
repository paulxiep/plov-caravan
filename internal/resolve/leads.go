package resolve

import (
	"slices"

	"github.com/paulxiep/caravan/internal/diag"
)

// Lead is a finding that may be there after a fix and was not before it: an id that
// names a thing, for one, can name one that breaks another rule. It says what the
// finding may be about and on which target, relative to the finding that has the fix.
type Lead struct {
	Code diag.Code
	// Kind and ID say which thing it is about. The kind is empty for a unit, which is an
	// entry or a wagon.
	Kind Kind
	ID   LeadID
	// Part is the part of the thing, as Subject has it. After one that ends in a space
	// stands the id that the fix writes, or for ChangedID the name of a setting. An empty
	// one is the part that the finding with the fix is about.
	Part   string
	Target LeadTarget
}

// LeadID says which thing of its kind a lead is about.
type LeadID int

const (
	// SameID is the id in the subject of the finding that has the fix.
	SameID LeadID = iota + 1
	// WrittenID is the id that the fix writes: the one the author chooses, or the new
	// name of a member. Another text that a fix writes, such as a placement, is no id.
	WrittenID
	// TargetID is the id of the target that the finding with the fix is about.
	TargetID
	// ReachedID is an id that the fix has in Reaches, or the one that it writes.
	ReachedID

	// Those below are for a fix that writes a value of the author's choice, and pick out
	// wagons by how they stand to the subject before the fix and after it. A finding
	// with such a fix has no list of them: each entry could need one as long as the
	// definition has wagons.

	// CalledID is a wagon that the entry in the subject calls and that needs its
	// interface stated once the entry has a language, and did not need it before.
	CalledID
	// DividedID is a wagon whose callers all had its provider's code before the fix, and
	// after it do not, where the entry in the subject is the provider or a caller with
	// other code.
	DividedID
	// JoinedID is a wagon whose callers all have its provider's code after the fix, and
	// before it did not, where the entry in the subject was the provider or a caller with
	// other code.
	JoinedID
	// JoinedNameID is a wagon whose service has the name of the one that a wagon of
	// JoinedID has on the target after the fix, and which is later in order than that.
	JoinedNameID
	// DividedNameID is a wagon whose service has the name of the one that a wagon of
	// DividedID had on the target before the fix, and which is later in order than that.
	DividedNameID
	// DividedProviderID is a wagon with the provider of a wagon of DividedID that had a
	// service on the target before the fix, and which is later in order than that.
	DividedProviderID
	// WrittenNameID is a wagon whose service has the name that the fix writes for the
	// wagon in the subject, and which is later in order than that, on a target where that
	// one has a service.
	WrittenNameID
	// ChangedID is a unit, an entry or what serves a wagon, that has other settings under a
	// name on the target after the fix than before.
	ChangedID
	// AlikeID is a wagon or a resource whose name comes to the same, as suffixOf and
	// localBucket have it, as that of the one in the subject or of the one the fix writes.
	AlikeID
)

// LeadTarget says which target a lead is about.
type LeadTarget int

const (
	// NoTarget is for a finding about the definition alone.
	NoTarget LeadTarget = iota + 1
	// SameTarget is the target of the finding that has the fix.
	SameTarget
	// AnyTarget is any target, for an edit of a part that all targets read.
	AnyTarget
	// WrittenTarget is the target whose id the fix writes, which a call then selects that
	// names none. A lead with it says nothing else: each finding of that target may be
	// there that a check of the target gave before the fix, and no other.
	WrittenTarget
)

// leadsOf has what each kind of fix can lead to. A kind that is not here leads to
// nothing.
var leadsOf = struct {
	Use, Access, Queue, NoSingleton             []Lead
	Provider, Caller, CallersInside             []Lead
	ServiceName, OtherServiceName               []Lead
	Path, Language                              []Lead
	Variant, OverrideVariant                    []Lead
	WagonPlacement                              []Lead
	Port                                        []Lead
	SettingName                                 []Lead
	DefaultTarget                               []Lead
	EntryRenamed, WagonRenamed, ResourceRenamed []Lead
}{
	// Another resource or secret in "uses". A volume makes the entry a singleton.
	Use: []Lead{
		{diag.DefinitionDuplicateItem, OfEntry, SameID, "uses ", NoTarget},
		{diag.DefinitionAccessNotAllowed, OfEntry, SameID, "uses ", NoTarget},
		{diag.DefinitionKeyWithoutEffect, OfEntry, SameID, "singleton", NoTarget},
		{diag.ComposeReplicas, OfEntry, SameID, "replicas", AnyTarget},
		settingLead(AnyTarget),
	},
	// Another access to the same resource, or none.
	Access: []Lead{{diag.DefinitionDuplicateItem, OfEntry, SameID, "", NoTarget}},
	// Another queue in a trigger.
	Queue: []Lead{{diag.DefinitionDuplicateTrigger, OfTrigger, SameID, "queue ", NoTarget}, settingLead(AnyTarget)},
	// The entry no longer says that it is no singleton.
	NoSingleton: []Lead{{diag.ComposeReplicas, OfEntry, SameID, "replicas", AnyTarget}},

	// Once the provider is known, so is how the wagon is served. What serves it apart has
	// the settings of the provider.
	Provider: slices.Concat([]Lead{
		settingLead(AnyTarget),
		{diag.SettingsCollision, OfWagon, AlikeID, "suffix", NoTarget},
		{diag.DefinitionInterfaceRequired, OfWagon, SameID, "interface", NoTarget},
		{diag.DefinitionCallerOutsideCodeSet, OfWagon, SameID, "callers", AnyTarget},
		{diag.DefinitionLanguageNoSDK, OfEntry, WrittenID, "language", NoTarget},
		{diag.DefinitionLanguageRequired, OfEntry, WrittenID, "language", AnyTarget},
	}, peerLeads(SameID, ReachedID, AnyTarget)),
	// The callers are known only when each item of the list is an entry. So the last
	// item to be mended brings in the language of every caller in the list.
	Caller: slices.Concat([]Lead{
		settingLead(AnyTarget),
		{diag.SettingsCollision, OfWagon, AlikeID, "suffix", NoTarget},
		{diag.DefinitionDuplicateItem, OfWagon, SameID, "callers ", NoTarget},
		{diag.DefinitionInterfaceRequired, OfWagon, SameID, "interface", NoTarget},
		{diag.DefinitionCallerOutsideCodeSet, OfWagon, SameID, "callers", AnyTarget},
		{diag.DefinitionLanguageNoSDK, OfEntry, ReachedID, "language", NoTarget},
		{diag.DefinitionLanguageRequired, OfEntry, ReachedID, "language", AnyTarget},
	}, peerLeads(SameID, ReachedID, AnyTarget)),
	// A wagon placed apart that has no callers outside its provider's code any more is
	// served by a service of its own.
	CallersInside: append(peerLeads(SameID, ReachedID, AnyTarget), settingLead(AnyTarget)),

	// A name where there was none. Another wagon can have the same one, and the finding
	// is about the later of the two.
	ServiceName: []Lead{
		{diag.DefinitionNameCollision, OfWagon, SameID, "service_name", AnyTarget},
		{diag.DefinitionNameCollision, OfWagon, WrittenNameID, "service_name", AnyTarget},
		{diag.ComposeUndecided, OfWagon, SameID, "service_name", AnyTarget},
	},
	// A name that no other service has. The one it had is left to any other wagon that
	// shared it, and then an included file can still have that one.
	OtherServiceName: []Lead{{diag.ComposeUndecided, OfWagon, ReachedID, "service_name", AnyTarget}},

	// Another directory is another code set. A wagon that the entry provides or calls can
	// then be called from outside its provider's code, or no longer be.
	//
	// One that no longer is gets a service of its own where it is placed apart. One that
	// comes to be loses that service. An included file can then still have the name that it
	// shared with a later wagon. And where the service of the provider is not shown, the
	// finding about it is at the first wagon that is served from it, which is then a later
	// one.
	Path: []Lead{
		{diag.SourcePathUnreadable, OfEntry, SameID, "path", NoTarget},
		{diag.SourceLanguageAmbiguous, OfEntry, SameID, "language", NoTarget},
		{diag.SourceLanguageConflict, OfEntry, SameID, "language", NoTarget},
		{diag.DefinitionLanguageRequired, OfEntry, SameID, "language", AnyTarget},
		{diag.DefinitionInterfaceRequired, OfWagon, DividedID, "interface", NoTarget},
		{diag.DefinitionCallerOutsideCodeSet, OfWagon, DividedID, "callers", AnyTarget},
		{diag.DefinitionNameCollision, OfWagon, JoinedID, "service_name", AnyTarget},
		{diag.DefinitionNameCollision, OfWagon, JoinedNameID, "service_name", AnyTarget},
		{diag.ComposeUndecided, OfWagon, JoinedID, "service_name", AnyTarget},
		{diag.ComposeUndecided, OfWagon, DividedNameID, "service_name", AnyTarget},
		{diag.ComposeServiceMissing, OfWagon, JoinedID, "service", AnyTarget},
		{diag.ComposeServiceMissing, OfWagon, DividedProviderID, "service", AnyTarget},
		{diag.ComposeUndecided, OfWagon, JoinedID, "service", AnyTarget},
		{diag.ComposeUndecided, OfWagon, DividedProviderID, "service", AnyTarget},
		settingLead(AnyTarget),
	},
	// A language where none was known. One with no SDK is felt by each wagon that the
	// entry calls.
	Language: []Lead{
		{diag.DefinitionLanguageNoSDK, OfEntry, SameID, "language", NoTarget},
		{diag.DefinitionInterfaceRequired, OfWagon, CalledID, "interface", NoTarget},
	},

	// A known engine has a service, whose name any wagon can have, and gives its settings.
	Variant:         []Lead{{diag.DefinitionNameCollision, OfWagon, ReachedID, "service_name", AnyTarget}, settingLead(AnyTarget), {diag.SettingsCollision, OfResource, AlikeID, "bucket", AnyTarget}},
	OverrideVariant: []Lead{{diag.DefinitionNameCollision, OfWagon, ReachedID, "service_name", SameTarget}, settingLead(SameTarget), {diag.SettingsCollision, OfResource, AlikeID, "bucket", SameTarget}},

	// A wagon that can be placed where it is said. Apart, it needs the language of its
	// provider and of each caller. It is no longer a function, and perhaps nowhere.
	WagonPlacement: slices.Concat([]Lead{
		{diag.DefinitionCallerOutsideCodeSet, OfWagon, SameID, "callers", SameTarget},
		{diag.DefinitionLanguageRequired, OfEntry, ReachedID, "language", SameTarget},
		{diag.DefinitionKeyWithoutEffect, OfWagon, SameID, "function_stage", NoTarget},
		settingLead(SameTarget),
	}, peerLeads(SameID, ReachedID, SameTarget)),

	// A port of the author's choice in a trigger, where a variable or "extends" leaves open
	// which ports the service has. The file may not show the number, and every target
	// that runs the entry as a container reads the same trigger.
	Port: []Lead{{diag.ComposeUndecided, OfTrigger, SameID, "", AnyTarget}},

	// Another name for a setting. Where three went by the old one, two still do, and the
	// finding about them can be at another of the two.
	SettingName: []Lead{settingLead(AnyTarget)},

	// The id of a target in "default_target". A call that names no target then checks that
	// one, whose rules did not run before.
	DefaultTarget: []Lead{{Target: WrittenTarget}},

	// A key of a target that names an entry, a wagon or a resource where it named
	// nothing. The entry is on the target from then on, with its settings and its name.
	EntryRenamed: []Lead{
		settingLead(SameTarget),
		{diag.DefinitionNameCollision, OfWagon, ReachedID, "service_name", SameTarget},
		{diag.ComposeRequired, OfTarget, TargetID, "compose", SameTarget},
		{diag.ComposeServiceMissing, OfEntry, WrittenID, "service", SameTarget},
		{diag.ComposeUndecided, OfEntry, WrittenID, "service", SameTarget},
		{diag.ComposeReplicas, OfEntry, WrittenID, "replicas", SameTarget},
		{diag.ComposePort, OfTrigger, WrittenID, "http", SameTarget},
		{diag.ComposeUndecided, OfTrigger, WrittenID, "http", SameTarget},
		{diag.DefinitionLanguageRequired, OfEntry, WrittenID, "language", SameTarget},
	},
	// The wagon ran in its callers. Apart, it needs the language of its provider and of
	// each caller.
	WagonRenamed: slices.Concat([]Lead{
		settingLead(SameTarget),
		{diag.ComposeRequired, OfTarget, TargetID, "compose", SameTarget},
		{diag.DefinitionPlacementNotLegal, OfWagon, WrittenID, "placement", SameTarget},
		{diag.DefinitionLanguageRequired, OfEntry, ReachedID, "language", SameTarget},
	}, peerLeads(WrittenID, ReachedID, SameTarget)),
	// The resource can gain a local engine, whose name any wagon can have, or lose one. It
	// then gives other settings.
	ResourceRenamed: []Lead{
		settingLead(SameTarget),
		{diag.SettingsCollision, OfResource, AlikeID, "bucket", SameTarget},
		{diag.DefinitionVariantNotLegal, OfResource, WrittenID, "variant", SameTarget},
		{diag.DefinitionPassthroughInvalid, OfTarget, TargetID, "creds_passthrough", SameTarget},
		{diag.DefinitionNameCollision, OfWagon, ReachedID, "service_name", SameTarget},
		{diag.ComposeUndecided, OfWagon, ReachedID, "service_name", SameTarget},
	},
}

// settingLead is a finding about two settings of one unit that have one name.
func settingLead(on LeadTarget) Lead {
	return Lead{diag.SettingsCollision, "", ChangedID, "setting ", on}
}

// peerLeads are the findings about a wagon that gets a service of its own. Of two
// wagons with one name the finding is about the later, whichever of them came last to
// have a service.
func peerLeads(id, other LeadID, on LeadTarget) []Lead {
	return []Lead{
		{diag.DefinitionNameCollision, OfWagon, other, "service_name", on},
		{diag.ComposeUndecided, OfWagon, id, "service_name", on},
		{diag.ComposeServiceMissing, OfWagon, id, "service", on},
		{diag.ComposeUndecided, OfWagon, id, "service", on},
	}
}
