package nilda

import "time"

// CORE'S OWN EVENTS (owner decision D10; EventUserEmailVerified, the one already named, is in accountviews.go): what Core itself publishes, by the names it publishes them under, for a
// plugin that subscribes (the `events` capability, returned at Init). A plugin spelling them by hand guessed both the
// names and the data; `coreevents_test.go` holds this list to Core's `events.KnownEvents` when Core is beside the SDK.
const (
	EventContentCreated     = "content.created"
	EventContentUpdated     = "content.updated"
	EventContentPublished   = "content.published"
	EventContentUnpublished = "content.unpublished"
	EventContentTrashed     = "content.trashed"
	EventContentRestored    = "content.restored"
	EventContentDeleted     = "content.deleted"
	EventContentImported    = "content.imported"
	EventFormSubmitted      = "form.submitted"
	EventFormSubscribe      = "form.subscribe"
	// EventUserErased is the push half of a privacy erasure: a person's account was erased (a right-to-be-forgotten
	// request, or the person deleting their own account). Its subject is the account id. A plugin keeping something
	// per account takes it out here instead of asking Core about every account on a schedule.
	EventUserErased = "user.erased"
	// EventEmailSuppressed: an address is newly on the site's email suppression list, or its reason got stronger (from
	// v0.90.0, marketingsuppressions.go). Its data is a CoreEventData — entity_kind "email_suppression", entity_id the
	// change's cursor, Reason and Source — and NEVER the address: read the list after your cursor
	// (Core.MarketingSuppressions, `marketing_suppressions`) to learn which.
	EventEmailSuppressed = "email.suppressed"
)

// CoreEventData is the data of one of Core's own events, as a plugin is handed it in HandleEvent: the entity it is
// about and when, beside the event's own fields. EventOf(ctx).Subject is EntityID too. Decode the event's data into
// it (json.Unmarshal); a field an event does not carry stays empty.
type CoreEventData struct {
	// EntityID is the id of what the event is about: a content item's, a form's, an account's.
	EntityID string `json:"entity_id"`
	// EntityKind names what that is: "content", "form", "user".
	EntityKind string `json:"entity_kind"`
	// OccurredAt is when the change was committed.
	OccurredAt time.Time `json:"occurred_at"`
	// Type is a content event's content type key ("page", "post", a plugin's own type); "" for other events.
	Type string `json:"type,omitempty"`
	// Slug is a content event's address slug; "" for other events.
	Slug string `json:"slug,omitempty"`
	// Reason and Source are EventEmailSuppressed's: why the address is on the list (SuppressionReasons) and where it
	// came from, as Core announces it to every plugin alike (SuppressedByLink, SuppressedByProvider,
	// SuppressedByWithdrawal, SuppressedByPlugin — never a plugin's key, your own included: read the list for that);
	// "" for other events.
	Reason string `json:"reason,omitempty"`
	Source string `json:"source,omitempty"`
	// Lifted is EventEmailSuppressed's: the change is a lift of the address's unsubscribe (MarketingSuppression.Lifted).
	Lifted bool `json:"lifted,omitempty"`
}
