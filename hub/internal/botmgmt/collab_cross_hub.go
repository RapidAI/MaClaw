package botmgmt

import (
	"context"
	"strings"
	"sync"
	"time"

	cb "github.com/RapidAI/CodeClaw/corelib/hubbus"
)

// CrossHubCollabReportFunc is registered by httpapi to send cross-Hub collab.report
// events over HubBus without introducing a package import cycle.
type CrossHubCollabReportFunc func(ctx context.Context, tenantID string, inv CollabInvite, fromBotID, toBotID, fromLabel, replyTo, topic, state, text string)

// CrossHubRoomSayFunc emits one collab.room_say envelope scoped to inv.ID.
type CrossHubRoomSayFunc func(ctx context.Context, tenantID string, inv CollabInvite, senderUserID, targetBotID, roomID, roomName, msgID, text string)

// RemoteCollabBotsLookupFunc reads mirrored remote bots from collab_remote_bots.
type RemoteCollabBotsLookupFunc func(ctx context.Context, collabID string) []CollabBot

var crossHubCollabHook struct {
	mu      sync.RWMutex
	report  CrossHubCollabReportFunc
	roomSay CrossHubRoomSayFunc
	bots    RemoteCollabBotsLookupFunc
}

// RegisterCrossHubCollabReportHook installs the HubBus collab.report callback.
func RegisterCrossHubCollabReportHook(fn CrossHubCollabReportFunc) {
	crossHubCollabHook.mu.Lock()
	defer crossHubCollabHook.mu.Unlock()
	crossHubCollabHook.report = fn
}

// RegisterCrossHubRoomSayHook installs the HubBus collab.room_say callback.
func RegisterCrossHubRoomSayHook(fn CrossHubRoomSayFunc) {
	crossHubCollabHook.mu.Lock()
	defer crossHubCollabHook.mu.Unlock()
	crossHubCollabHook.roomSay = fn
}

// RegisterRemoteCollabBotsLookupHook installs the collab_remote_bots lookup callback.
func RegisterRemoteCollabBotsLookupHook(fn RemoteCollabBotsLookupFunc) {
	crossHubCollabHook.mu.Lock()
	defer crossHubCollabHook.mu.Unlock()
	crossHubCollabHook.bots = fn
}

func emitCrossHubCollabReport(ctx context.Context, tenantID string, inv CollabInvite, fromBotID, toBotID, fromLabel, replyTo, topic, state, text string) {
	crossHubCollabHook.mu.RLock()
	fn := crossHubCollabHook.report
	crossHubCollabHook.mu.RUnlock()
	if fn == nil || !inv.IsCrossHub() {
		return
	}
	fn(ctx, tenantID, inv, fromBotID, toBotID, fromLabel, replyTo, topic, state, text)
}

func emitCrossHubRoomSay(ctx context.Context, tenantID string, inv CollabInvite, senderUserID, targetBotID, roomID, roomName, msgID, text string) {
	crossHubCollabHook.mu.RLock()
	fn := crossHubCollabHook.roomSay
	crossHubCollabHook.mu.RUnlock()
	if fn == nil || !inv.IsCrossHub() {
		return
	}
	fn(ctx, tenantID, inv, senderUserID, targetBotID, roomID, roomName, msgID, text)
}

func lookupRemoteCollabBots(ctx context.Context, collabID string) []CollabBot {
	crossHubCollabHook.mu.RLock()
	fn := crossHubCollabHook.bots
	crossHubCollabHook.mu.RUnlock()
	if fn == nil {
		return nil
	}
	return fn(ctx, collabID)
}

// NormalizeCollabPermissionsSlice validates collaboration permissions and returns
// the canonical slice (["send"] or ["send","delegate"]).
func NormalizeCollabPermissionsSlice(perms []string) ([]string, bool) {
	if len(perms) == 0 {
		return []string{"send", "delegate"}, true
	}
	raw := strings.Join(perms, ",")
	norm, ok := cb.NormalizeCollabPermissions(raw)
	if !ok {
		return nil, false
	}
	return strings.Split(norm, ","), true
}

// CreateCrossHubCollabInvite stores a cross-Hub invitation using the exact shared
// inviteID (HubBus ScopeID) on either the initiating Hub or the receiving Hub.
// localUserID is the local account on this Hub used to load the tenant shard.
func (s *Service) CreateCrossHubCollabInvite(ctx context.Context, tenantID, inviteID, fromHubID, fromUserID, fromContact, toHubID, toUserID, toContact string, perms []string) (CollabInvite, error) {
	if s == nil {
		return CollabInvite{}, ErrSettingsUnavailable
	}
	inviteID = strings.TrimSpace(inviteID)
	fromUserID = strings.TrimSpace(fromUserID)
	toUserID = strings.TrimSpace(toUserID)
	if inviteID == "" || fromUserID == "" || toUserID == "" {
		return CollabInvite{}, ErrInvalidInput
	}
	normPerms, ok := NormalizeCollabPermissionsSlice(perms)
	if !ok {
		return CollabInvite{}, ErrInvalidInput
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// Prefer loading the full tenant record so a remote user ID cannot miss the local inviter shard.
	rec, err := s.load(ctx, tenantID)
	if err != nil {
		return CollabInvite{}, err
	}
	if existing := findCollabInvite(rec, inviteID); existing != nil {
		return *existing, nil
	}
	now := s.now().UTC().Format(time.RFC3339)
	inv := &CollabInvite{
		ID:          inviteID,
		FromUserID:  fromUserID,
		FromContact: firstNonEmptyString(strings.TrimSpace(fromContact), fromUserID),
		FromHubID:   strings.TrimSpace(fromHubID),
		ToUserID:    toUserID,
		ToContact:   firstNonEmptyString(strings.TrimSpace(toContact), toUserID),
		ToHubID:     strings.TrimSpace(toHubID),
		Status:      CollabPending,
		Permissions: normPerms,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	rec.Collabs = append(rec.Collabs, inv)
	if err := s.save(ctx, tenantID, rec); err != nil {
		return CollabInvite{}, err
	}
	return *inv, nil
}

// ApplyInboundCrossHubRespond applies an inbound collab.invite_respond event on
// the initiating Hub using the shared ScopeID.
func (s *Service) ApplyInboundCrossHubRespond(ctx context.Context, tenantID, inviteID, decision string, perms []string, sharedBotIDs []string) (CollabInvite, error) {
	if s == nil {
		return CollabInvite{}, ErrSettingsUnavailable
	}
	inviteID = strings.TrimSpace(inviteID)
	decision = strings.ToLower(strings.TrimSpace(decision))
	if inviteID == "" {
		return CollabInvite{}, ErrInvalidInput
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.load(ctx, tenantID)
	if err != nil {
		return CollabInvite{}, err
	}
	inv := findCollabInvite(rec, inviteID)
	if inv == nil {
		return CollabInvite{}, ErrNotFound
	}
	switch decision {
	case "accept", "accepted", "update":
		reqRaw := strings.Join(inv.Permissions, ",")
		accRaw := strings.Join(perms, ",")
		eff, ok := cb.EffectiveCollabPermissions(reqRaw, accRaw)
		if !ok {
			return CollabInvite{}, ErrInvalidInput
		}
		inv.Status = CollabAccepted
		inv.Permissions = strings.Split(eff, ",")
		if cleaned := cleanSharedBotIDs(sharedBotIDs); len(cleaned) > 0 {
			inv.SharedBotIDs = cleaned
		}
	case "reject", "rejected":
		inv.Status = CollabRejected
		inv.SharedBotIDs = nil
	case "ignore", "ignored":
		inv.Status = CollabIgnored
		inv.SharedBotIDs = nil
	default:
		return CollabInvite{}, ErrInvalidInput
	}
	inv.UpdatedAt = s.now().UTC().Format(time.RFC3339)
	if err := s.save(ctx, tenantID, rec); err != nil {
		return CollabInvite{}, err
	}
	return *inv, nil
}

func cleanSharedBotIDs(ids []string) []string {
	if len(ids) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(ids))
	out := make([]string, 0, len(ids))
	for _, raw := range ids {
		id := strings.TrimSpace(raw)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

// ApplyInboundCrossHubBotUpdated updates shared bot list and/or permissions on an
// accepted cross-Hub collaboration.
func (s *Service) ApplyInboundCrossHubBotUpdated(ctx context.Context, tenantID, inviteID string, perms []string, sharedBotIDs []string, fromInvitee bool) (CollabInvite, error) {
	if s == nil {
		return CollabInvite{}, ErrSettingsUnavailable
	}
	inviteID = strings.TrimSpace(inviteID)
	if inviteID == "" {
		return CollabInvite{}, ErrInvalidInput
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.load(ctx, tenantID)
	if err != nil {
		return CollabInvite{}, err
	}
	inv := findCollabInvite(rec, inviteID)
	if inv == nil {
		return CollabInvite{}, ErrNotFound
	}
	if len(perms) > 0 {
		normPerms, ok := NormalizeCollabPermissionsSlice(perms)
		if !ok {
			return CollabInvite{}, ErrInvalidInput
		}
		inv.Permissions = normPerms
	}
	if fromInvitee {
		if cleaned := cleanSharedBotIDs(sharedBotIDs); len(cleaned) > 0 {
			inv.SharedBotIDs = cleaned
			if inv.FromUserID != "" {
				sweepDeadRoomMembers(&rec, inv.FromUserID)
			}
		}
	}
	inv.UpdatedAt = s.now().UTC().Format(time.RFC3339)
	if err := s.save(ctx, tenantID, rec); err != nil {
		return CollabInvite{}, err
	}
	return *inv, nil
}

// UpdateCollabPermissions stores the normalized permissions ("send" or
// "send,delegate") on an invitation owned or accepted by userID.
func (s *Service) UpdateCollabPermissions(ctx context.Context, tenantID, userID, inviteID string, perms []string) (CollabInvite, error) {
	if s == nil {
		return CollabInvite{}, ErrSettingsUnavailable
	}
	inviteID = strings.TrimSpace(inviteID)
	userID = strings.TrimSpace(userID)
	if inviteID == "" || userID == "" {
		return CollabInvite{}, ErrInvalidInput
	}
	normPerms, ok := NormalizeCollabPermissionsSlice(perms)
	if !ok {
		return CollabInvite{}, ErrInvalidInput
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.load(ctx, tenantID)
	if err != nil {
		return CollabInvite{}, err
	}
	inv := findCollabInvite(rec, inviteID)
	if inv == nil || (inv.FromUserID != userID && inv.ToUserID != userID) {
		return CollabInvite{}, ErrNotFound
	}
	inv.Permissions = normPerms
	inv.UpdatedAt = s.now().UTC().Format(time.RFC3339)
	if err := s.save(ctx, tenantID, rec); err != nil {
		return CollabInvite{}, err
	}
	return *inv, nil
}

// DeleteCrossHubCollabInvite removes a cross-Hub invitation by ID upon inbound revoke.
func (s *Service) DeleteCrossHubCollabInvite(ctx context.Context, tenantID, inviteID string) error {
	if s == nil {
		return ErrSettingsUnavailable
	}
	inviteID = strings.TrimSpace(inviteID)
	if inviteID == "" {
		return ErrInvalidInput
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.load(ctx, tenantID)
	if err != nil {
		return err
	}
	kept := make([]*CollabInvite, 0, len(rec.Collabs))
	removed := false
	for _, inv := range rec.Collabs {
		if inv != nil && inv.ID == inviteID {
			removed = true
			continue
		}
		kept = append(kept, inv)
	}
	if !removed {
		return nil
	}
	rec.Collabs = kept
	return s.save(ctx, tenantID, rec)
}

// ApplyInboundCrossHubNote persists an inbound cross-Hub message, delegate, report,
// or room_say into the target bot's CrossNotes idempotently by envelopeID, using
// the bus-verified actor identity (no local-user lookup for the remote sender).
func (s *Service) ApplyInboundCrossHubNote(ctx context.Context, tenantID, inviteID, recipientUserID, fromBotID, toBotID, fromLabel, text, envelopeID, replyTo, topic, state string, wakeTarget bool) (BotCrossNote, bool, error) {
	if s == nil {
		return BotCrossNote{}, false, ErrSettingsUnavailable
	}
	inviteID = strings.TrimSpace(inviteID)
	recipientUserID = strings.TrimSpace(recipientUserID)
	text = CollabDisplayText(text)
	if inviteID == "" || recipientUserID == "" || text == "" {
		return BotCrossNote{}, false, ErrInvalidInput
	}
	s.mu.Lock()
	rec, err := s.loadForUser(ctx, tenantID, recipientUserID)
	if err != nil {
		s.mu.Unlock()
		return BotCrossNote{}, false, err
	}
	inv := findCollabInvite(rec, inviteID)
	if inv == nil || inv.Status != CollabAccepted {
		s.mu.Unlock()
		return BotCrossNote{}, false, ErrNotFound
	}
	targetBot := strings.TrimSpace(toBotID)
	if targetBot == "" {
		targetBot = primaryBotID(rec, recipientUserID)
	}
	if targetBot == "" || !botOwned(rec.Bots, recipientUserID, targetBot) {
		s.mu.Unlock()
		return BotCrossNote{}, false, ErrNoSuchBot
	}
	if inv.ToUserID == recipientUserID && !collabHasBot(inv, targetBot) {
		s.mu.Unlock()
		return BotCrossNote{}, false, ErrCollabIsolation
	}
	note, changed, wake := appendCollabNoteLocked(&rec, inv, recipientUserID, strings.TrimSpace(fromBotID), targetBot, firstNonEmptyString(fromLabel, "远端协作Bot"), text, envelopeID, "", replyTo, s.now(), collabNoteMeta{state: state})
	if changed {
		if topic != "" {
			for i := len(rec.CrossNotes) - 1; i >= 0; i-- {
				if rec.CrossNotes[i].ID == note.ID {
					rec.CrossNotes[i].Topic = topic
					break
				}
			}
		}
		if err := s.save(ctx, tenantID, rec); err != nil {
			s.mu.Unlock()
			return BotCrossNote{}, false, err
		}
	}
	s.mu.Unlock()
	if changed && wakeTarget && wake != "" {
		s.kickDispatch(tenantID, wake)
	}
	return note, changed, nil
}

// RecordOutboundCrossHubNote writes the local mirror note for an outbound cross-Hub
// collaboration message so the sender's thread view shows it immediately.
func (s *Service) RecordOutboundCrossHubNote(ctx context.Context, tenantID, inviteID, senderUserID, fromBotID, toBotID, fromLabel, text, envelopeID, replyTo, state string, files ...BotMailFile) (BotCrossNote, error) {
	if s == nil {
		return BotCrossNote{}, ErrSettingsUnavailable
	}
	inviteID = strings.TrimSpace(inviteID)
	senderUserID = strings.TrimSpace(senderUserID)
	text = CollabDisplayText(text)
	if inviteID == "" || senderUserID == "" || text == "" {
		return BotCrossNote{}, ErrInvalidInput
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.loadForUser(ctx, tenantID, senderUserID)
	if err != nil {
		return BotCrossNote{}, err
	}
	inv := findCollabInvite(rec, inviteID)
	if inv == nil {
		return BotCrossNote{}, ErrNotFound
	}
	now := s.now().UTC().Format(time.RFC3339)
	note := BotCrossNote{
		ID:        firstNonEmptyString(strings.TrimSpace(envelopeID), newCrossNoteID()),
		Owner:     senderUserID,
		From:      strings.TrimSpace(fromBotID),
		Target:    strings.TrimSpace(toBotID),
		Kind:      "report",
		Topic:     "collab",
		Text:      text,
		ReplyTo:   strings.TrimSpace(replyTo),
		Key:       strings.TrimSpace(envelopeID),
		CollabID:  inviteID,
		State:     firstNonEmptyString(strings.TrimSpace(state), "sent"),
		Files:     cleanMailFiles(files),
		CreatedAt: now,
	}
	for _, existing := range rec.CrossNotes {
		if note.Key != "" && existing.Key == note.Key {
			return existing, nil
		}
	}
	rec.CrossNotes = append(rec.CrossNotes, note)
	if err := s.save(ctx, tenantID, rec); err != nil {
		return BotCrossNote{}, err
	}
	return note, nil
}
