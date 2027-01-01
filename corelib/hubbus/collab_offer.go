package hubbus

// HubBus action names for cross-Hub MBot capability directory sync and
// controlled Top-K RFP collaboration offers (mounted on TopicDirectory and TopicCollab).
const (
	ActionDirectoryCapabilitySync = "directory.capability_sync"

	ActionCollabOffer  = "collab.offer"
	ActionCollabBid    = "collab.bid"
	ActionCollabAward  = "collab.award"
	ActionCollabCancel = "collab.cancel"
)

// CapabilityTagSummary is one public (visibility="collab") capability tag
// synced across Hubs over HubBus. Private owner auth_scope tags are never
// included in cross-Hub directory sync payloads.
type CapabilityTagSummary struct {
	Kind  string `json:"kind"` // "runtime" | "tool" | "device"
	Name  string `json:"name"`
	Scope string `json:"scope,omitempty"`
}

// DirectoryCapabilitySyncPayload advertises a shared guest bot's non-sensitive
// capabilities and live availability over TopicDirectory.
type DirectoryCapabilitySyncPayload struct {
	CollabID    string                 `json:"collab_id"`
	BotID       string                 `json:"bot_id"`
	OSFamily    string                 `json:"os_family"`
	FormFactor  string                 `json:"form_factor"`
	DesktopMode string                 `json:"desktop_mode"`
	DesktopType string                 `json:"desktop_type"`
	Arch        string                 `json:"arch,omitempty"`
	HasGUI      bool                   `json:"has_gui"`
	HasBrowser  bool                   `json:"has_browser"`
	Online      bool                   `json:"online"`
	ActiveRuns  int                    `json:"active_runs"`
	QueuedRuns  int                    `json:"queued_runs"`
	HealthState string                 `json:"health_state"`
	Tags        []CapabilityTagSummary `json:"tags,omitempty"`
	UpdatedAt   int64                  `json:"updated_at"`
}

// CollabOfferPayload invites a pre-screened candidate bot to perform a
// read-only evaluation of a dynamic collaboration requirement.
type CollabOfferPayload struct {
	OfferID        string `json:"offer_id"`
	CollabID       string `json:"collab_id,omitempty"`
	FromBotID      string `json:"from_bot_id"`
	CandidateBotID string `json:"candidate_bot_id"`
	DynamicCheck   string `json:"dynamic_check"`
	OrderSummary   string `json:"order_summary"`
	ReadOnlyEval   bool   `json:"read_only_eval"`
	ExpiresAtUnix  int64  `json:"expires_at_unix"`
}

// CollabBidPayload carries one candidate's read-only evaluation verdict.
type CollabBidPayload struct {
	OfferID        string `json:"offer_id"`
	CollabID       string `json:"collab_id,omitempty"`
	CandidateBotID string `json:"candidate_bot_id"`
	Decision       string `json:"decision"`              // "accept" | "decline"
	MatchLevel     string `json:"match_level,omitempty"` // "exact" | "compatible"
	Confidence     int    `json:"confidence,omitempty"`  // 0..100
	Caveat         string `json:"caveat,omitempty"`
}

// CollabAwardPayload notifies the single CAS-selected winner of an offer.
type CollabAwardPayload struct {
	OfferID     string `json:"offer_id"`
	CollabID    string `json:"collab_id,omitempty"`
	WinnerBotID string `json:"winner_bot_id"`
	NoteID      string `json:"note_id,omitempty"`
}

// CollabCancelPayload notifies non-winning candidates that an offer closed.
type CollabCancelPayload struct {
	OfferID        string `json:"offer_id"`
	CollabID       string `json:"collab_id,omitempty"`
	CandidateBotID string `json:"candidate_bot_id"`
	Reason         string `json:"reason"`
}
