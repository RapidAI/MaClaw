package botmgmt

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	cb "github.com/RapidAI/CodeClaw/corelib/hubbus"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

const (
	DefaultCollabOfferTTL        = 30 * time.Second
	EarlyStopConfidenceThreshold = 80
)

var (
	ErrCollabOfferNotFound   = errors.New("collab offer not found")
	ErrCollabOfferClosed     = errors.New("collab offer is no longer open")
	ErrCollabOfferNotInvited = errors.New("bot was not invited to this collab offer")
)

// CrossHubCollabOfferFunc emits Phase 2 RFP offer/award/cancel envelopes over
// HubBus without introducing an import cycle with hub/internal/hubbus.
type CrossHubCollabOfferFunc func(ctx context.Context, tenantID, remoteHubID, action string, payload any)

var crossHubOfferHook struct {
	mu sync.RWMutex
	fn CrossHubCollabOfferFunc
}

// RegisterCrossHubCollabOfferHook installs the HubBus RFP offer dispatcher.
func RegisterCrossHubCollabOfferHook(fn CrossHubCollabOfferFunc) {
	crossHubOfferHook.mu.Lock()
	defer crossHubOfferHook.mu.Unlock()
	crossHubOfferHook.fn = fn
}

func emitCrossHubCollabOffer(ctx context.Context, tenantID, remoteHubID, action string, payload any) {
	if strings.TrimSpace(remoteHubID) == "" {
		return
	}
	crossHubOfferHook.mu.RLock()
	fn := crossHubOfferHook.fn
	crossHubOfferHook.mu.RUnlock()
	if fn != nil {
		fn(ctx, tenantID, remoteHubID, action, payload)
	}
}

// CollabOfferResolution summarizes the outcome of resolving a controlled RFP.
type CollabOfferResolution struct {
	OfferID     string                  `json:"offer_id"`
	Status      string                  `json:"status"` // "open" | "awarded" | "expired" | "cancelled"
	WinnerBotID string                  `json:"winner_bot_id,omitempty"`
	MatchLevel  string                  `json:"match_level,omitempty"`
	Confidence  int                     `json:"confidence,omitempty"`
	Caveat      string                  `json:"caveat,omitempty"`
	Bids        []store.CollabOfferBidRow `json:"bids,omitempty"`
}

// StartCollabOffer pre-screens at most DefaultMaxMatchTopK (3) eligible
// candidates, persists an open collab_offers row with a 30s TTL, and dispatches
// read-only evaluation invitations (via HubBus for remote collaborators).
func (s *Service) StartCollabOffer(ctx context.Context, tenantID, ownerUserID, fromBotID, rootNoteID, parentRunID string, req CollabRequirements, orderSummary string, ttl time.Duration) (store.CollabOfferRow, []MatchedCandidate, error) {
	if s == nil {
		return store.CollabOfferRow{}, nil, ErrSettingsUnavailable
	}
	repo := s.collabMatchRepo()
	if repo == nil {
		return store.CollabOfferRow{}, nil, ErrSettingsUnavailable
	}
	if ttl <= 0 {
		ttl = DefaultCollabOfferTTL
	}
	res, err := s.MatchCollaborator(ctx, tenantID, ownerUserID, fromBotID, rootNoteID, req)
	if err != nil {
		return store.CollabOfferRow{}, nil, err
	}
	cands := res.Candidates
	if len(cands) == 0 && len(res.Alternatives) > 0 {
		cands = res.Alternatives
	}
	if len(cands) == 0 {
		return store.CollabOfferRow{}, nil, fmt.Errorf("%w: %s", ErrNoMatchingCollaborator, res.GapReason)
	}
	if len(cands) > DefaultMaxMatchTopK {
		cands = cands[:DefaultMaxMatchTopK]
	}

	now := s.now().UTC()
	offer := store.CollabOfferRow{
		OfferID:       newCollabOfferID(),
		TenantID:      strings.TrimSpace(tenantID),
		OwnerUserID:   strings.TrimSpace(ownerUserID),
		FromBotID:     strings.TrimSpace(fromBotID),
		ParentRunID:   strings.TrimSpace(parentRunID),
		Status:        "open",
		MaxCandidates: len(cands),
		ExpiresAt:     now.Add(ttl).Unix(),
		CreatedAt:     now.Unix(),
	}
	candIDs := make([]string, 0, len(cands))
	for _, c := range cands {
		candIDs = append(candIDs, c.BotID)
	}
	if err := repo.CreateCollabOffer(ctx, offer, candIDs); err != nil {
		return store.CollabOfferRow{}, nil, err
	}
	for _, c := range cands {
		if strings.TrimSpace(c.RemoteHubID) != "" {
			emitCrossHubCollabOffer(ctx, offer.TenantID, c.RemoteHubID, cb.ActionCollabOffer, cb.CollabOfferPayload{
				OfferID:        offer.OfferID,
				CollabID:       c.CollabID,
				FromBotID:      offer.FromBotID,
				CandidateBotID: c.BotID,
				DynamicCheck:   strings.TrimSpace(req.DynamicCheck),
				OrderSummary:   strings.TrimSpace(orderSummary),
				ReadOnlyEval:   true,
				ExpiresAtUnix:  offer.ExpiresAt,
			})
		}
	}
	return offer, cands, nil
}

// SubmitCollabOfferBid records one invited candidate's read-only bid and
// triggers early-stop or final CAS resolution when criteria are met.
func (s *Service) SubmitCollabOfferBid(ctx context.Context, offerID, candidateBotID, decision, matchLevel string, confidence int, caveat string) (CollabOfferResolution, error) {
	if s == nil {
		return CollabOfferResolution{}, ErrSettingsUnavailable
	}
	repo := s.collabMatchRepo()
	if repo == nil {
		return CollabOfferResolution{}, ErrSettingsUnavailable
	}
	offerID = strings.TrimSpace(offerID)
	candidateBotID = strings.TrimSpace(candidateBotID)
	decision = strings.ToLower(strings.TrimSpace(decision))
	if offerID == "" || candidateBotID == "" || (decision != "accept" && decision != "decline") {
		return CollabOfferResolution{}, ErrInvalidInput
	}
	if confidence < 0 {
		confidence = 0
	}
	if confidence > 100 {
		confidence = 100
	}

	offer, ok, err := repo.GetCollabOffer(ctx, offerID)
	if err != nil {
		return CollabOfferResolution{}, err
	}
	if !ok || offer == nil {
		return CollabOfferResolution{}, ErrCollabOfferNotFound
	}
	nowUnix := s.now().UTC().Unix()
	if offer.Status != "open" {
		return CollabOfferResolution{OfferID: offer.OfferID, Status: offer.Status, WinnerBotID: offer.WinnerBotID}, ErrCollabOfferClosed
	}
	if nowUnix >= offer.ExpiresAt {
		return s.ResolveCollabOffer(ctx, offerID)
	}

	bids, err := repo.ListCollabOfferBids(ctx, offerID)
	if err != nil {
		return CollabOfferResolution{}, err
	}
	invited := false
	for _, b := range bids {
		if b.CandidateBotID == candidateBotID {
			invited = true
			break
		}
	}
	if !invited {
		return CollabOfferResolution{}, ErrCollabOfferNotInvited
	}

	level := strings.ToLower(strings.TrimSpace(matchLevel))
	if level != MatchLevelExact && level != MatchLevelCompatible {
		level = MatchLevelCompatible
	}
	if err := repo.UpsertCollabOfferBid(ctx, store.CollabOfferBidRow{
		OfferID:        offerID,
		CandidateBotID: candidateBotID,
		Decision:       decision,
		MatchLevel:     level,
		Confidence:     confidence,
		Caveat:         strings.TrimSpace(caveat),
		RespondedAt:    nowUnix,
	}); err != nil {
		return CollabOfferResolution{}, err
	}

	// Early-stop: first exact accept with high confidence immediately resolves.
	if decision == "accept" && level == MatchLevelExact && confidence >= EarlyStopConfidenceThreshold {
		return s.ResolveCollabOffer(ctx, offerID)
	}
	// Resolve as soon as all candidates have responded.
	updatedBids, err := repo.ListCollabOfferBids(ctx, offerID)
	if err != nil {
		return CollabOfferResolution{}, err
	}
	for _, b := range updatedBids {
		if b.Decision == "pending" {
			return CollabOfferResolution{OfferID: offerID, Status: "open", Bids: updatedBids}, nil
		}
	}
	return s.ResolveCollabOffer(ctx, offerID)
}

// ResolveCollabOffer performs single-master SQLite CAS resolution of an open
// offer, awarding at most one winner and cancelling all remaining candidates.
func (s *Service) ResolveCollabOffer(ctx context.Context, offerID string) (CollabOfferResolution, error) {
	if s == nil {
		return CollabOfferResolution{}, ErrSettingsUnavailable
	}
	repo := s.collabMatchRepo()
	if repo == nil {
		return CollabOfferResolution{}, ErrSettingsUnavailable
	}
	offer, ok, err := repo.GetCollabOffer(ctx, strings.TrimSpace(offerID))
	if err != nil {
		return CollabOfferResolution{}, err
	}
	if !ok || offer == nil {
		return CollabOfferResolution{}, ErrCollabOfferNotFound
	}
	bids, err := repo.ListCollabOfferBids(ctx, offer.OfferID)
	if err != nil {
		return CollabOfferResolution{}, err
	}
	if offer.Status != "open" {
		return CollabOfferResolution{
			OfferID:     offer.OfferID,
			Status:      offer.Status,
			WinnerBotID: offer.WinnerBotID,
			Bids:        bids,
		}, nil
	}

	var accepted []store.CollabOfferBidRow
	for _, b := range bids {
		if b.Decision == "accept" {
			accepted = append(accepted, b)
		}
	}
	nowUnix := s.now().UTC().Unix()
	if len(accepted) == 0 {
		if nowUnix >= offer.ExpiresAt {
			_, _ = repo.ExpireOpenCollabOffers(ctx, nowUnix)
			updatedBids, _ := repo.ListCollabOfferBids(ctx, offer.OfferID)
			return CollabOfferResolution{OfferID: offer.OfferID, Status: "expired", Bids: updatedBids}, nil
		}
		// All candidates explicitly declined before expiry.
		allDone := true
		for _, b := range bids {
			if b.Decision == "pending" {
				allDone = false
				break
			}
		}
		if allDone {
			_ = repo.CancelCollabOffer(ctx, offer.OfferID)
			return CollabOfferResolution{OfferID: offer.OfferID, Status: "cancelled", Bids: bids}, nil
		}
		return CollabOfferResolution{OfferID: offer.OfferID, Status: "open", Bids: bids}, nil
	}

	sort.Slice(accepted, func(i, j int) bool {
		ri := bidMatchRank(accepted[i].MatchLevel)
		rj := bidMatchRank(accepted[j].MatchLevel)
		if ri != rj {
			return ri > rj
		}
		if accepted[i].Confidence != accepted[j].Confidence {
			return accepted[i].Confidence > accepted[j].Confidence
		}
		return accepted[i].CandidateBotID < accepted[j].CandidateBotID
	})
	winner := accepted[0]
	won, err := repo.AwardCollabOfferCAS(ctx, offer.OfferID, winner.CandidateBotID, nowUnix)
	if err != nil {
		return CollabOfferResolution{}, err
	}
	if !won {
		// Another concurrent resolver already won the CAS; return canonical winner.
		latest, _, _ := repo.GetCollabOffer(ctx, offer.OfferID)
		latestBids, _ := repo.ListCollabOfferBids(ctx, offer.OfferID)
		status, wID := "closed", ""
		if latest != nil {
			status, wID = latest.Status, latest.WinnerBotID
		}
		res := CollabOfferResolution{OfferID: offer.OfferID, Status: status, WinnerBotID: wID, Bids: latestBids}
		for _, b := range latestBids {
			if b.CandidateBotID == wID {
				res.MatchLevel = b.MatchLevel
				res.Confidence = b.Confidence
				res.Caveat = b.Caveat
				break
			}
		}
		return res, nil
	}

	// Notify remote HubBus participants of award/cancel if applicable.
	profiles, _ := repo.ListCapabilityProfiles(ctx, offer.TenantID, offer.OwnerUserID)
	remoteByBot := map[string]store.BotCapabilityProfileRow{}
	for _, p := range profiles {
		if p.RemoteHubID != "" {
			remoteByBot[p.BotID] = p
		}
	}
	if rp, ok := remoteByBot[winner.CandidateBotID]; ok {
		emitCrossHubCollabOffer(ctx, offer.TenantID, rp.RemoteHubID, cb.ActionCollabAward, cb.CollabAwardPayload{
			OfferID:     offer.OfferID,
			CollabID:    rp.CollabID,
			WinnerBotID: winner.CandidateBotID,
		})
	}
	for _, b := range bids {
		if b.CandidateBotID == winner.CandidateBotID {
			continue
		}
		if rp, ok := remoteByBot[b.CandidateBotID]; ok {
			emitCrossHubCollabOffer(ctx, offer.TenantID, rp.RemoteHubID, cb.ActionCollabCancel, cb.CollabCancelPayload{
				OfferID:        offer.OfferID,
				CollabID:       rp.CollabID,
				CandidateBotID: b.CandidateBotID,
				Reason:         "awarded_to_another_candidate",
			})
		}
	}

	finalBids, _ := repo.ListCollabOfferBids(ctx, offer.OfferID)
	return CollabOfferResolution{
		OfferID:     offer.OfferID,
		Status:      "awarded",
		WinnerBotID: winner.CandidateBotID,
		MatchLevel:  winner.MatchLevel,
		Confidence:  winner.Confidence,
		Caveat:      winner.Caveat,
		Bids:        finalBids,
	}, nil
}

// ApplyDirectoryCapabilitySync ingests a cross-Hub directory.capability_sync
// HubBus payload into SQLite, strictly enforcing the cross-user privacy
// boundary (auth_scope tags are rejected; all synced tags are stored with
// visibility="collab").
func (s *Service) ApplyDirectoryCapabilitySync(ctx context.Context, tenantID, ownerUserID, remoteHubID string, payload cb.DirectoryCapabilitySyncPayload) error {
	repo := s.collabMatchRepo()
	if repo == nil {
		return nil
	}
	if strings.TrimSpace(payload.BotID) == "" || strings.TrimSpace(payload.CollabID) == "" {
		return ErrInvalidInput
	}
	nowUnix := payload.UpdatedAt
	if nowUnix <= 0 {
		nowUnix = s.now().UTC().Unix()
	}
	if err := repo.UpsertCapabilityProfile(ctx, store.BotCapabilityProfileRow{
		TenantID:    strings.TrimSpace(tenantID),
		BotID:       strings.TrimSpace(payload.BotID),
		OwnerUserID: strings.TrimSpace(ownerUserID),
		ScopeKind:   "collab_guest",
		CollabID:    strings.TrimSpace(payload.CollabID),
		RemoteHubID: strings.TrimSpace(remoteHubID),
		OSFamily:    strings.ToLower(strings.TrimSpace(payload.OSFamily)),
		FormFactor:  strings.ToLower(strings.TrimSpace(payload.FormFactor)),
		DesktopMode: strings.ToLower(strings.TrimSpace(payload.DesktopMode)),
		DesktopType: strings.ToLower(strings.TrimSpace(payload.DesktopType)),
		Arch:        strings.ToLower(strings.TrimSpace(payload.Arch)),
		HasGUI:      payload.HasGUI,
		HasBrowser:  payload.HasBrowser,
		Online:      payload.Online,
		ActiveRuns:  payload.ActiveRuns,
		QueuedRuns:  payload.QueuedRuns,
		HealthState: firstNonEmptyString(strings.ToLower(strings.TrimSpace(payload.HealthState)), HealthStateHealthy),
		UpdatedAt:   nowUnix,
	}); err != nil {
		return err
	}
	for _, tag := range payload.Tags {
		kind := strings.ToLower(strings.TrimSpace(tag.Kind))
		// Cross-Hub privacy boundary: never import private auth_scope tags.
		if kind == "" || kind == "auth_scope" || strings.TrimSpace(tag.Name) == "" {
			continue
		}
		_ = repo.UpsertCapabilityTag(ctx, store.BotCapabilityTagRow{
			TenantID:    strings.TrimSpace(tenantID),
			RemoteHubID: strings.TrimSpace(remoteHubID),
			BotID:       strings.TrimSpace(payload.BotID),
			TagKind:     kind,
			TagName:     strings.ToLower(strings.TrimSpace(tag.Name)),
			TagScope:    strings.ToLower(strings.TrimSpace(tag.Scope)),
			Visibility:  "collab",
			VerifiedAt:  nowUnix,
		})
	}
	return nil
}

func bidMatchRank(level string) int {
	if level == MatchLevelExact {
		return 2
	}
	return 1
}

func newCollabOfferID() string {
	var raw [8]byte
	_, _ = rand.Read(raw[:])
	return "offer_" + hex.EncodeToString(raw[:])
}
