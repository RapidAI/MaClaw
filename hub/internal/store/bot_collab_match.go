package store

import "context"

// BotCapabilityProfileRow is one normalized row in bot_capability_profiles.
type BotCapabilityProfileRow struct {
	TenantID    string
	BotID       string
	OwnerUserID string
	ScopeKind   string // "own_cloud" | "own_local" | "collab_guest"
	CollabID    string
	RemoteHubID string
	OSFamily    string // "linux" | "windows" | "macos" | "android" | "ios" | "none"
	FormFactor  string // "desktop" | "tablet" | "phone" | "headless"
	DesktopMode string // "isolated" | "shared" | "none"
	DesktopType string // "" (linux) | "windows" | "android_tablet" | "android_phone"
	Arch        string
	HasGUI      bool
	HasBrowser  bool
	Online      bool
	ActiveRuns  int
	QueuedRuns  int
	HealthState string // "healthy" | "degraded" | "auth_blocked" | "offline"
	UpdatedAt   int64
}

// BotCapabilityTagRow is one normalized row in bot_capability_tags.
type BotCapabilityTagRow struct {
	TenantID    string
	RemoteHubID string
	BotID       string
	TagKind     string // "runtime" | "auth_scope" | "tool" | "device"
	TagName     string
	TagScope    string
	Visibility  string // "owner" | "collab"
	VerifiedAt  int64
}

// BotDelegationMatchRow records one capability-matched delegation decision.
type BotDelegationMatchRow struct {
	NoteID              string
	TenantID            string
	ParentRunID         string
	ReqFingerprint      string
	FromBotID           string
	MatchedBotID        string
	HopCount            int
	MatchLevel          string // "direct" | "exact" | "compatible" | "rfp_awarded"
	CompatPolicy        string
	RequestedOS         string
	RequestedForm       string
	MatchedOS           string
	MatchedForm         string
	SubstitutionSummary string
	CreatedAt           int64
}

// CollabOfferRow is one Phase 2 controlled RFP offer record in collab_offers.
type CollabOfferRow struct {
	OfferID       string
	TenantID      string
	OwnerUserID   string
	FromBotID     string
	ParentRunID   string
	Status        string // "open" | "awarded" | "expired" | "cancelled"
	WinnerBotID   string
	MaxCandidates int
	ExpiresAt     int64
	CreatedAt     int64
	AwardedAt     int64
}

// CollabOfferBidRow is one candidate's bid in collab_offer_bids.
type CollabOfferBidRow struct {
	OfferID        string
	CandidateBotID string
	Decision       string // "pending" | "accept" | "decline" | "timeout" | "cancelled"
	MatchLevel     string // "exact" | "compatible"
	Confidence     int    // 0..100
	Caveat         string
	RespondedAt    int64
}

// BotCollabMatchRepository persists normalized MBot capability profiles,
// capability tags, delegation match/chain records, and controlled RFP offers.
type BotCollabMatchRepository interface {
	UpsertCapabilityProfile(ctx context.Context, row BotCapabilityProfileRow) error
	ListCapabilityProfiles(ctx context.Context, tenantID, ownerUserID string) ([]BotCapabilityProfileRow, error)
	DeleteCapabilityProfilesForCollab(ctx context.Context, tenantID, collabID string) error

	UpsertCapabilityTag(ctx context.Context, row BotCapabilityTagRow) error
	ListCapabilityTags(ctx context.Context, tenantID string, botIDs []string, includeOwnerPrivate bool) ([]BotCapabilityTagRow, error)
	DeleteRemoteBotCapabilities(ctx context.Context, tenantID, remoteHubID, botID string) error

	RecordDelegationMatch(ctx context.Context, row BotDelegationMatchRow) error
	FindDelegationMatchByIdempotency(ctx context.Context, tenantID, parentRunID, reqFingerprint string) (*BotDelegationMatchRow, bool, error)
	ListDelegationChain(ctx context.Context, rootNoteID string) ([]string, error)
	AppendDelegationChain(ctx context.Context, rootNoteID string, seq int, botID string) error

	CreateCollabOffer(ctx context.Context, offer CollabOfferRow, candidateBotIDs []string) error
	GetCollabOffer(ctx context.Context, offerID string) (*CollabOfferRow, bool, error)
	UpsertCollabOfferBid(ctx context.Context, bid CollabOfferBidRow) error
	ListCollabOfferBids(ctx context.Context, offerID string) ([]CollabOfferBidRow, error)
	AwardCollabOfferCAS(ctx context.Context, offerID, winnerBotID string, awardedAt int64) (bool, error)
	CancelCollabOffer(ctx context.Context, offerID string) error
	ExpireOpenCollabOffers(ctx context.Context, nowUnix int64) (int64, error)
}

// BotCollabMatchRepositoryProvider is implemented by SQLite-backed
// SystemSettingsRepository implementations.
type BotCollabMatchRepositoryProvider interface {
	BotCollabMatchRepository() BotCollabMatchRepository
}
