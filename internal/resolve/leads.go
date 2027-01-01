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
	// stands the id that the fix writes, or for ChangedID the name of a setting. One that ends
	// in "*" is each part that begins as it does. An empty one is the part that the finding
	// with the fix is about.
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

	// Those below are for effects, and pick out things by how they stand to the wagon in the
	// subject, before the fix or after it.

	// CallingID is a unit whose code calls the wagon: an entry, or what serves a wagon that
	// such an entry provides.
	CallingID
	// ReadID is a secret that the provider of the wagon uses.
	ReadID

	// Those below pick out things by how they stand to an entry in the subject.

	// CodeOfID is a unit with the code of the entry: the entry, or what serves a wagon that it
	// provides.
	CodeOfID
	// NamedID is the secret that the part of the subject names.
	NamedID
	// UsedID is a resource that the entry is tied to.
	UsedID
	// SharingID is an entry that is tied to one of those, or to the resource that the subject is or
	// that the fix writes.
	SharingID

	// Those below pick out things by what the fix makes of them, whatever the subject is.

	// EachID is any thing of its kind.
	EachID
	// ArrivedID is an entry of whose code the target has a unit after the fix that it did not
	// have before: the entry, or what serves a wagon that it provides.
	ArrivedID
	// JudgedID is a wagon of which something that its placement is judged by is otherwise on
	// the target after the fix than before: the placement, the language of the provider, whose
	// code the callers have, or the languages of those that get its address.
	JudgedID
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
	// ListedTarget is each target that the fix has in On. It is for effects alone.
	ListedTarget
)

// leadsOf has what each kind of fix can lead to. A kind that is not here leads to
// nothing.
var leadsOf = struct {
	Use, Queue, NoSingleton                     []Lead
	Provider, Caller                            []Lead
	CallersInside, CallersSpeaking              []Lead
	LeftOut                                     []Lead
	ServiceName, OtherServiceName               []Lead
	Path, Language, LanguageShown               []Lead
	Variant, OverrideVariant                    []Lead
	WagonPlacement                              []Lead
	EntryContained, WagonContained, WagonInside []Lead
	Managed, OneEngine, Entries                 []Lead
	Port                                        []Lead
	SettingName                                 []Lead
	DefaultTarget                               []Lead
	EntryRenamed, WagonRenamed, ResourceRenamed []Lead
	EntryRemoved                                []Lead
}{
	// Another resource or secret in "uses". A volume makes the entry a singleton.
	Use: []Lead{
		{diag.DefinitionDuplicateItem, OfEntry, SameID, "uses ", NoTarget},
		{diag.DefinitionAccessNotAllowed, OfEntry, SameID, "uses ", NoTarget},
		{diag.DefinitionKeyWithoutEffect, OfEntry, SameID, "singleton", NoTarget},
		{diag.ComposeReplicas, OfEntry, SameID, "replicas", AnyTarget},
		settingLead(AnyTarget),
		{diag.TargetSecretNotDelivered, OfEntry, SameID, "uses ", AnyTarget},
		{diag.TargetAccessLevel, OfEntry, SameID, "uses *", AnyTarget},
		{diag.TargetSelectorConflict, OfEntry, SameID, "selector *", AnyTarget},
	},
	// Another queue in a trigger.
	Queue: []Lead{
		{diag.DefinitionDuplicateTrigger, OfTrigger, SameID, "queue ", NoTarget}, settingLead(AnyTarget),
		{diag.TargetQueueBatch, OfTrigger, SameID, "queue ", AnyTarget},
		{diag.TargetSelectorConflict, OfEntry, SameID, "selector queue", AnyTarget},
	},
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
	}, peerLeads(SameID, ReachedID, AnyTarget), servedLeads(AnyTarget)),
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
	}, peerLeads(SameID, ReachedID, AnyTarget), servedLeads(AnyTarget)),
	// Callers that are left for their language can have other code than the provider. What is
	// said of one then stands at the list, also where none was stated before. Where none of
	// those that are left has other code, the wagon is served as below.
	CallersSpeaking: slices.Concat(peerLeads(SameID, ReachedID, AnyTarget), []Lead{
		{diag.DefinitionCallerOutsideCodeSet, OfWagon, SameID, "callers", AnyTarget},
		settingLead(AnyTarget),
	}, servedLeads(AnyTarget)),
	// An item that is taken out of "uses". What was said there of a volume is said where the
	// next item names it, and of several settings with one name those that are left are told.
	LeftOut: []Lead{settingLead(AnyTarget), {diag.ComposeReplicas, OfEntry, SameID, "replicas", AnyTarget}},
	// A wagon placed apart that has no callers outside its provider's code any more is
	// served by a service of its own.
	CallersInside: slices.Concat(peerLeads(SameID, ReachedID, AnyTarget), []Lead{settingLead(AnyTarget)}, servedLeads(AnyTarget)),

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
	Path: slices.Concat([]Lead{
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
	}, servedLeads(AnyTarget)),
	// A language where none was known. One with no SDK is felt by each wagon that the
	// entry calls.
	Language: slices.Concat([]Lead{
		{diag.DefinitionLanguageNoSDK, OfEntry, SameID, "language", NoTarget},
		{diag.DefinitionInterfaceRequired, OfWagon, CalledID, "interface", NoTarget},
	}, judgedLeads(AnyTarget)),
	// One that the files show, which has an SDK.
	LanguageShown: judgedLeads(AnyTarget),

	// A known engine has a service, whose name any wagon can have, and gives its settings.
	Variant:         []Lead{{diag.DefinitionNameCollision, OfWagon, ReachedID, "service_name", AnyTarget}, settingLead(AnyTarget), {diag.SettingsCollision, OfResource, AlikeID, "bucket", AnyTarget}, {diag.TargetSelectorConflict, OfEntry, SharingID, "selector *", AnyTarget}},
	OverrideVariant: []Lead{{diag.DefinitionNameCollision, OfWagon, ReachedID, "service_name", SameTarget}, settingLead(SameTarget), {diag.SettingsCollision, OfResource, AlikeID, "bucket", SameTarget}, {diag.TargetSelectorConflict, OfEntry, SharingID, "selector *", SameTarget}},

	// A wagon that can be placed where it is said. Apart, it needs the language of its
	// provider and of each caller. It is no longer a function, and perhaps nowhere.
	WagonPlacement: slices.Concat([]Lead{
		{diag.DefinitionLanguageRequired, OfEntry, ReachedID, "language", SameTarget},
		{diag.DefinitionKeyWithoutEffect, OfWagon, SameID, "function_stage", NoTarget},
		settingLead(SameTarget),
	}, peerLeads(SameID, ReachedID, SameTarget), servedLeads(SameTarget)),

	// An entry that Caravan runs needs a service, with the port it listens on and, for a
	// singleton, one replica.
	EntryContained: []Lead{
		{diag.ComposeRequired, OfTarget, TargetID, "compose", SameTarget},
		{diag.ComposeServiceMissing, OfEntry, SameID, "service", SameTarget},
		{diag.ComposeUndecided, OfEntry, SameID, "service", SameTarget},
		{diag.ComposeReplicas, OfEntry, SameID, "replicas", SameTarget},
		{diag.ComposePort, OfTrigger, SameID, "http", SameTarget},
		{diag.ComposeUndecided, OfTrigger, SameID, "http", SameTarget},
	},
	// A wagon that a container serves is built from the service of its provider.
	// What served the wagon had its name before, so a name that two wagons share is said of the
	// later one already.
	WagonContained: append(peerLeads(SameID, SameID, SameTarget), Lead{diag.ComposeRequired, OfTarget, TargetID, "compose", SameTarget}),
	// What served the wagon is no more. A finding about a name that it shared, or about the
	// service that it was built from, is then about another wagon.
	WagonInside: []Lead{
		{diag.ComposeUndecided, OfWagon, ReachedID, "service_name", SameTarget},
		{diag.ComposeServiceMissing, OfWagon, EachID, "service", SameTarget},
		{diag.ComposeUndecided, OfWagon, EachID, "service", SameTarget},
	},
	// What is managed gives other settings.
	Managed: []Lead{settingLead(SameTarget)},
	// Two queues or two buckets that one process can use.
	OneEngine: []Lead{
		settingLead(SameTarget),
		{diag.SettingsCollision, OfResource, EachID, "bucket", SameTarget},
	},
	// Entries on a target that had none.
	Entries: slices.Concat([]Lead{
		settingLead(SameTarget),
		{diag.DefinitionNameCollision, OfWagon, ReachedID, "service_name", SameTarget},
		{diag.ComposeRequired, OfTarget, TargetID, "compose", SameTarget},
		{diag.ComposeServiceMissing, OfEntry, ReachedID, "service", SameTarget},
		{diag.ComposeUndecided, OfEntry, ReachedID, "service", SameTarget},
		{diag.ComposeReplicas, OfEntry, ReachedID, "replicas", SameTarget},
		{diag.ComposePort, OfTrigger, EachID, "http", SameTarget},
		{diag.ComposeUndecided, OfTrigger, EachID, "http", SameTarget},
		{diag.DefinitionLanguageRequired, OfEntry, ReachedID, "language", SameTarget},
	}, heldLeads(SameTarget), servedLeads(SameTarget)),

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
	EntryRenamed: slices.Concat([]Lead{
		settingLead(SameTarget),
		{diag.DefinitionNameCollision, OfWagon, ReachedID, "service_name", SameTarget},
		{diag.ComposeRequired, OfTarget, TargetID, "compose", SameTarget},
		{diag.ComposeServiceMissing, OfEntry, WrittenID, "service", SameTarget},
		{diag.ComposeUndecided, OfEntry, WrittenID, "service", SameTarget},
		{diag.ComposeReplicas, OfEntry, WrittenID, "replicas", SameTarget},
		{diag.ComposePort, OfTrigger, WrittenID, "http", SameTarget},
		{diag.ComposeUndecided, OfTrigger, WrittenID, "http", SameTarget},
		{diag.DefinitionLanguageRequired, OfEntry, WrittenID, "language", SameTarget},
	}, heldLeads(SameTarget), servedLeads(SameTarget)),
	// A key that names nothing and is taken out can have been the only one.
	EntryRemoved: []Lead{{diag.TargetNoEntry, OfTarget, TargetID, "entries", SameTarget}},
	// The wagon ran in its callers. Apart, it needs the language of its provider and of
	// each caller.
	WagonRenamed: slices.Concat([]Lead{
		settingLead(SameTarget),
		{diag.ComposeRequired, OfTarget, TargetID, "compose", SameTarget},
		{diag.DefinitionPlacementNotLegal, OfWagon, WrittenID, "placement", SameTarget},
		{diag.DefinitionLanguageRequired, OfEntry, ReachedID, "language", SameTarget},
	}, peerLeads(WrittenID, ReachedID, SameTarget), servedLeads(SameTarget)),
	// The resource can gain a local engine, whose name any wagon can have, or lose one. It
	// then gives other settings.
	ResourceRenamed: []Lead{
		settingLead(SameTarget),
		{diag.SettingsCollision, OfResource, AlikeID, "bucket", SameTarget},
		{diag.DefinitionVariantNotLegal, OfResource, WrittenID, "variant", SameTarget},
		{diag.DefinitionPassthroughInvalid, OfTarget, TargetID, "creds_passthrough", SameTarget},
		{diag.DefinitionNameCollision, OfWagon, ReachedID, "service_name", SameTarget},
		{diag.ComposeUndecided, OfWagon, ReachedID, "service_name", SameTarget},
		{diag.TargetLocalEngine, OfResource, WrittenID, "composition", SameTarget},
		{diag.TargetResourceProperty, OfResource, WrittenID, "variant", SameTarget},
		{diag.TargetSelectorConflict, OfEntry, SharingID, "selector *", SameTarget},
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

// The leads to what is refused. Each of these is for a fact: where a fix settles or changes
// it, the rows that read it can speak of a thing for the first time.

// judgedLeads are the rows about where a wagon is placed. They read its placement, its
// provider, its callers and the languages of both.
func judgedLeads(on LeadTarget) []Lead {
	var out []Lead
	for _, r := range rows {
		lead := Lead{r.code, OfWagon, JudgedID, "placement", on}
		switch {
		case r.wagon == nil || r.refusal == externalWagon && on == AnyTarget:
			// Only another placement makes a wagon external, and that is on one target.
			continue
		case r.refusal == unreadInterface:
			lead.Part = "interface"
		}
		out = append(out, lead)
	}
	return out
}

// arrivedLeads are the rows about what an entry uses. They read which units have its code.
func arrivedLeads(on LeadTarget) []Lead {
	return []Lead{
		{diag.TargetSecretNotDelivered, OfEntry, ArrivedID, "uses *", on},
		{diag.TargetAccessLevel, OfEntry, ArrivedID, "uses *", on},
		{diag.TargetSelectorConflict, OfEntry, ArrivedID, "selector *", on},
	}
}

// heldLeads are the rows about an entry itself. They read whether the target has it.
func heldLeads(on LeadTarget) []Lead {
	return []Lead{
		{diag.TargetExternal, OfEntry, ArrivedID, "placement", on},
		{diag.TargetHTTPTrigger, OfTrigger, ArrivedID, "http", on},
		{diag.TargetCron, OfTrigger, ArrivedID, "cron *", on},
		{diag.TargetQueueBatch, OfTrigger, ArrivedID, "queue *", on},
		{diag.TargetSingleton, OfEntry, ArrivedID, "singleton", on},
	}
}

// servedLeads are the rows that read how a wagon is served: where it is placed, and what
// the unit gets that serves it.
func servedLeads(on LeadTarget) []Lead { return slices.Concat(judgedLeads(on), arrivedLeads(on)) }
