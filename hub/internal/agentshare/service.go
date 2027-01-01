package agentshare

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

var (
	ErrInvalidInput  = errors.New("invalid agent share input")
	ErrSelfShare     = errors.New("cannot share with yourself")
	ErrUserNotFound  = errors.New("target user not found")
	ErrNotFound      = errors.New("agent share not found")
	ErrForbidden     = errors.New("forbidden")
	ErrRateLimited   = errors.New("too many agent share requests")
	ErrInvalidState  = errors.New("invalid agent share state transition")
	ErrAlreadyExists = errors.New("agent share request already exists")
)

const maxRequestsPerHour = 20

// UserInfo is the resolved user identity returned by UserLookup.
type UserInfo struct {
	UserID  string
	Contact string
	Name    string
}

// UserLookup resolves a user by email/phone or user ID within a tenant.
type UserLookup interface {
	LookupByContact(ctx context.Context, tenantID, contact string) (*UserInfo, error)
	LookupByID(ctx context.Context, tenantID, userID string) (*UserInfo, error)
}

// Notifier pushes bell/OS notifications and settles resolved invite notices.
type Notifier interface {
	NotifyRequest(ctx context.Context, rel *Relation)
	SettleRequest(ctx context.Context, rel *Relation)
	NotifyResult(ctx context.Context, rel *Relation, action string)
	NotifyRevoked(ctx context.Context, rel *Relation)
}

// EventBroadcaster pushes real-time structured WS events to all online machines of a user.
type EventBroadcaster interface {
	BroadcastToUser(ctx context.Context, userID string, msgType string, payload any)
}

const tokenCacheTTL = 30 * time.Second

type cachedTokenEntry struct {
	rel          *Relation
	modelsLoaded bool
	expiresAt    time.Time
}

// Service implements Agent Share control-plane logic on Hub.
type Service struct {
	store     *Store
	users     UserLookup
	notifier  Notifier
	broadcast EventBroadcaster
	now       func() time.Time

	tokenCacheMu     sync.RWMutex
	tokenCacheByHash map[string]cachedTokenEntry
	tokenHashByShare map[string]string
}

// NewService constructs a Hub Agent Share service.
func NewService(store *Store, users UserLookup, notifier Notifier, broadcast EventBroadcaster) *Service {
	return &Service{
		store:            store,
		users:            users,
		notifier:         notifier,
		broadcast:        broadcast,
		now:              time.Now,
		tokenCacheByHash: make(map[string]cachedTokenEntry),
		tokenHashByShare: make(map[string]string),
	}
}

func (s *Service) invalidateShareTokenCache(shareID string) {
	if s == nil || shareID == "" {
		return
	}
	s.tokenCacheMu.Lock()
	if h, ok := s.tokenHashByShare[shareID]; ok {
		delete(s.tokenCacheByHash, h)
		delete(s.tokenHashByShare, shareID)
	}
	s.tokenCacheMu.Unlock()
}

func (s *Service) nowMs() int64 {
	if s != nil && s.now != nil {
		return s.now().UnixMilli()
	}
	return time.Now().UnixMilli()
}

// CreateRequest creates a pending Agent Share request from consumerUserID to target contact (email or phone).
func (s *Service) CreateRequest(ctx context.Context, tenantID, consumerUserID, contact, note string) (*Relation, error) {
	return s.CreateRequestFromMachine(ctx, tenantID, consumerUserID, "", contact, note)
}

// CreateRequestFromMachine creates a pending Agent Share request tagged with the requesting instance's machine ID.
// Same-account cross-instance sharing is allowed (e.g., Machine B consuming from Machine A of the same account).
func (s *Service) CreateRequestFromMachine(ctx context.Context, tenantID, consumerUserID, consumerMachineID, contact, note string) (*Relation, error) {
	contact = strings.TrimSpace(contact)
	note = strings.TrimSpace(note)
	consumerMachineID = strings.TrimSpace(consumerMachineID)
	if consumerUserID == "" || contact == "" {
		return nil, ErrInvalidInput
	}
	if len([]rune(note)) > 200 {
		note = string([]rune(note)[:200])
	}
	if s.users == nil {
		return nil, ErrUserNotFound
	}
	target, err := s.users.LookupByContact(ctx, tenantID, contact)
	if err != nil || target == nil || strings.TrimSpace(target.UserID) == "" {
		return nil, ErrUserNotFound
	}
	sameAccount := strings.TrimSpace(target.UserID) == strings.TrimSpace(consumerUserID)
	if sameAccount && consumerMachineID == "" {
		// Legacy caller without machine identity cannot distinguish instances.
		return nil, ErrSelfShare
	}

	// Idempotent check for existing non-revoked relation:
	// - cross-account: one active/pending relation per (consumer, provider)
	// - same-account multi-instance: one active/pending relation per consumer machine instance
	var existing *Relation
	if sameAccount {
		existing, err = s.store.FindLatestPairByConsumerMachine(ctx, tenantID, consumerUserID, target.UserID, consumerMachineID)
	} else {
		existing, err = s.store.FindLatestPair(ctx, tenantID, consumerUserID, target.UserID)
	}
	if err != nil {
		return nil, err
	}
	if existing != nil {
		switch existing.Status {
		case StatusPending:
			if s.notifier != nil {
				s.notifier.NotifyRequest(ctx, existing)
			}
			return existing, nil
		case StatusActive, StatusPaused:
			return existing, ErrAlreadyExists
		}
	}

	// Rate limit new requests per consumer per hour.
	sinceMs := s.nowMs() - int64(time.Hour/time.Millisecond)
	recent, err := s.store.CountRecentRequests(ctx, tenantID, consumerUserID, sinceMs)
	if err != nil {
		return nil, err
	}
	if recent >= maxRequestsPerHour {
		return nil, ErrRateLimited
	}

	consumer, _ := s.users.LookupByID(ctx, tenantID, consumerUserID)
	consumerContact := consumerUserID
	consumerName := ""
	if consumer != nil {
		if strings.TrimSpace(consumer.Contact) != "" {
			consumerContact = strings.TrimSpace(consumer.Contact)
		}
		consumerName = strings.TrimSpace(consumer.Name)
	}
	providerContact := contact
	if strings.TrimSpace(target.Contact) != "" {
		providerContact = strings.TrimSpace(target.Contact)
	}

	now := s.nowMs()
	if existing != nil && (existing.Status == StatusRejected || existing.Status == StatusIgnored) {
		existing.Status = StatusPending
		existing.Note = note
		existing.ConsumerContact = consumerContact
		existing.ConsumerName = consumerName
		existing.ConsumerMachineID = consumerMachineID
		existing.ProviderContact = providerContact
		existing.ProviderName = strings.TrimSpace(target.Name)
		existing.ProviderMachineID = ""
		existing.UpdatedAt = now
		existing.RespondedAt = 0
		if err := s.store.UpdateRelation(ctx, existing); err != nil {
			return nil, err
		}
		if s.notifier != nil {
			s.notifier.NotifyRequest(ctx, existing)
		}
		s.pushStatusChanged(ctx, existing.ProviderUserID, "provider", existing, "")
		return existing, nil
	}

	id, err := generateID("as_")
	if err != nil {
		return nil, err
	}
	rel := &Relation{
		ID:                id,
		TenantID:          tenantID,
		ConsumerUserID:    consumerUserID,
		ConsumerContact:   consumerContact,
		ConsumerName:      consumerName,
		ConsumerMachineID: consumerMachineID,
		ProviderUserID:    target.UserID,
		ProviderContact:   providerContact,
		ProviderName:      strings.TrimSpace(target.Name),
		Note:              note,
		Status:            StatusPending,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	if err := s.store.InsertRelation(ctx, rel); err != nil {
		return nil, err
	}
	if s.notifier != nil {
		s.notifier.NotifyRequest(ctx, rel)
	}
	s.pushStatusChanged(ctx, rel.ProviderUserID, "provider", rel, "")
	return rel, nil
}

// CreateSelfShare creates (or immediately activates) a same-instance loopback Agent Share
// without requiring approval or bell notifications, so Cloud Agent and MBot can reach
// an intranet LLM API via this machine's public Hub/localrelay tunnel.
func (s *Service) CreateSelfShare(ctx context.Context, tenantID, userID, machineID, note string) (*Relation, error) {
	userID = strings.TrimSpace(userID)
	machineID = strings.TrimSpace(machineID)
	note = strings.TrimSpace(note)
	if userID == "" {
		return nil, ErrInvalidInput
	}
	if machineID == "" {
		return nil, ErrSelfShare
	}
	if len([]rune(note)) > 200 {
		note = string([]rune(note)[:200])
	}
	existing, err := s.store.FindLatestPairByConsumerMachine(ctx, tenantID, userID, userID, machineID)
	if err != nil {
		return nil, err
	}
	if existing != nil && (existing.Status == StatusActive || existing.Status == StatusPaused) {
		// Ensure provider_machine_id stays pinned to this machine and return token for immediate local sync.
		if strings.TrimSpace(existing.ProviderMachineID) == "" {
			existing.ProviderMachineID = machineID
			existing.UpdatedAt = s.nowMs()
			if err := s.store.UpdateRelation(ctx, existing); err != nil {
				return nil, err
			}
			s.invalidateShareTokenCache(existing.ID)
		}
		if existing.TokenCiphertext != "" {
			if tok, decErr := s.store.DecryptToken(existing.TokenCiphertext); decErr == nil {
				existing.Token = tok
			}
		}
		return existing, nil
	}

	userContact := userID
	userName := ""
	if s.users != nil {
		if u, uerr := s.users.LookupByID(ctx, tenantID, userID); uerr == nil && u != nil {
			if strings.TrimSpace(u.Contact) != "" {
				userContact = strings.TrimSpace(u.Contact)
			}
			userName = strings.TrimSpace(u.Name)
		}
	}

	tok, err := generateShareToken()
	if err != nil {
		return nil, err
	}
	ct, err := s.store.EncryptToken(tok)
	if err != nil {
		return nil, err
	}
	prefix := tok
	if len(tok) >= 12 {
		prefix = tok[:12]
	}
	now := s.nowMs()

	if existing != nil && (existing.Status == StatusPending || existing.Status == StatusIgnored || existing.Status == StatusRejected) {
		existing.Status = StatusActive
		existing.Note = note
		existing.ConsumerContact = userContact
		existing.ConsumerName = userName
		existing.ConsumerMachineID = machineID
		existing.ProviderContact = userContact
		existing.ProviderName = userName
		existing.ProviderMachineID = machineID
		existing.TokenHash = HashToken(tok)
		existing.TokenCiphertext = ct
		existing.TokenPrefix = prefix
		existing.RespondedAt = now
		existing.PausedAt = 0
		existing.UpdatedAt = now
		if err := s.store.UpdateRelation(ctx, existing); err != nil {
			return nil, err
		}
		s.invalidateShareTokenCache(existing.ID)
		if s.notifier != nil {
			s.notifier.SettleRequest(ctx, existing)
		}
		existing.Token = tok
		s.pushStatusChanged(ctx, existing.ConsumerUserID, "consumer", existing, tok)
		s.pushStatusChanged(ctx, existing.ProviderUserID, "provider", existing, "")
		return existing, nil
	}

	id, err := generateID("as_")
	if err != nil {
		return nil, err
	}
	rel := &Relation{
		ID:                id,
		TenantID:          tenantID,
		ConsumerUserID:    userID,
		ConsumerContact:   userContact,
		ConsumerName:      userName,
		ConsumerMachineID: machineID,
		ProviderUserID:    userID,
		ProviderContact:   userContact,
		ProviderName:      userName,
		ProviderMachineID: machineID,
		Note:              note,
		Status:            StatusActive,
		TokenHash:         HashToken(tok),
		TokenCiphertext:   ct,
		TokenPrefix:       prefix,
		CreatedAt:         now,
		UpdatedAt:         now,
		RespondedAt:       now,
	}
	if err := s.store.InsertRelation(ctx, rel); err != nil {
		return nil, err
	}
	rel.Token = tok
	s.pushStatusChanged(ctx, rel.ConsumerUserID, "consumer", rel, tok)
	s.pushStatusChanged(ctx, rel.ProviderUserID, "provider", rel, "")
	return rel, nil
}

// RespondRequest handles accept / reject / ignore from the provider user.
func (s *Service) RespondRequest(ctx context.Context, tenantID, providerUserID, providerMachineID, shareID, action string) (*Relation, error) {
	action = strings.ToLower(strings.TrimSpace(action))
	if action != "accept" && action != "reject" && action != "ignore" {
		return nil, ErrInvalidInput
	}
	rel, err := s.store.GetByID(ctx, shareID)
	if err != nil {
		return nil, err
	}
	if rel == nil || rel.TenantID != tenantID {
		return nil, ErrNotFound
	}
	if rel.ProviderUserID != providerUserID {
		return nil, ErrForbidden
	}
	if rel.Status != StatusPending && rel.Status != StatusIgnored {
		return nil, ErrInvalidState
	}

	now := s.nowMs()
	var plainToken string
	switch action {
	case "accept":
		tok, err := generateShareToken()
		if err != nil {
			return nil, err
		}
		ct, err := s.store.EncryptToken(tok)
		if err != nil {
			return nil, err
		}
		plainToken = tok
		rel.Status = StatusActive
		rel.TokenHash = HashToken(tok)
		rel.TokenCiphertext = ct
		if len(tok) >= 12 {
			rel.TokenPrefix = tok[:12]
		}
		if strings.TrimSpace(providerMachineID) != "" {
			rel.ProviderMachineID = strings.TrimSpace(providerMachineID)
		}
		rel.RespondedAt = now
		rel.UpdatedAt = now
	case "reject":
		rel.Status = StatusRejected
		rel.RespondedAt = now
		rel.UpdatedAt = now
	case "ignore":
		rel.Status = StatusIgnored
		rel.RespondedAt = now
		rel.UpdatedAt = now
	}

	if err := s.store.UpdateRelation(ctx, rel); err != nil {
		return nil, err
	}
	s.invalidateShareTokenCache(rel.ID)
	if s.notifier != nil {
		s.notifier.SettleRequest(ctx, rel)
		if action == "accept" || action == "reject" {
			s.notifier.NotifyResult(ctx, rel, action)
		}
	}
	if action == "accept" || action == "reject" {
		s.pushStatusChanged(ctx, rel.ConsumerUserID, "consumer", rel, plainToken)
	}
	s.pushStatusChanged(ctx, rel.ProviderUserID, "provider", rel, "")
	return rel, nil
}

// PauseGrant pauses an active Agent Share grant and notifies the consumer in real time.
func (s *Service) PauseGrant(ctx context.Context, tenantID, providerUserID, shareID string) (*Relation, error) {
	rel, err := s.store.GetByID(ctx, shareID)
	if err != nil {
		return nil, err
	}
	if rel == nil || rel.TenantID != tenantID {
		return nil, ErrNotFound
	}
	if rel.ProviderUserID != providerUserID {
		return nil, ErrForbidden
	}
	if rel.Status != StatusActive && rel.Status != StatusPaused {
		return nil, ErrInvalidState
	}
	now := s.nowMs()
	rel.Status = StatusPaused
	rel.PausedAt = now
	rel.UpdatedAt = now
	if err := s.store.UpdateRelation(ctx, rel); err != nil {
		return nil, err
	}
	s.invalidateShareTokenCache(rel.ID)
	s.pushStatusChanged(ctx, rel.ConsumerUserID, "consumer", rel, "")
	s.pushStatusChanged(ctx, rel.ProviderUserID, "provider", rel, "")
	return rel, nil
}

// ResumeGrant resumes a paused Agent Share grant and notifies the consumer in real time.
func (s *Service) ResumeGrant(ctx context.Context, tenantID, providerUserID, providerMachineID, shareID string) (*Relation, error) {
	rel, err := s.store.GetByID(ctx, shareID)
	if err != nil {
		return nil, err
	}
	if rel == nil || rel.TenantID != tenantID {
		return nil, ErrNotFound
	}
	if rel.ProviderUserID != providerUserID {
		return nil, ErrForbidden
	}
	if rel.Status != StatusPaused && rel.Status != StatusActive {
		return nil, ErrInvalidState
	}
	now := s.nowMs()
	rel.Status = StatusActive
	rel.PausedAt = 0
	if strings.TrimSpace(providerMachineID) != "" {
		rel.ProviderMachineID = strings.TrimSpace(providerMachineID)
	}
	rel.UpdatedAt = now
	if err := s.store.UpdateRelation(ctx, rel); err != nil {
		return nil, err
	}
	s.invalidateShareTokenCache(rel.ID)
	s.pushStatusChanged(ctx, rel.ConsumerUserID, "consumer", rel, "")
	s.pushStatusChanged(ctx, rel.ProviderUserID, "provider", rel, "")
	return rel, nil
}

// DeleteGrant revokes a grant from the provider side, wipes the token, notifies the consumer
// ("Agent Share 已停用"), and broadcasts revocation so the consumer deletes its local provider.
func (s *Service) DeleteGrant(ctx context.Context, tenantID, providerUserID, shareID string) (*Relation, error) {
	rel, err := s.store.GetByID(ctx, shareID)
	if err != nil {
		return nil, err
	}
	if rel == nil || rel.TenantID != tenantID {
		return nil, ErrNotFound
	}
	if rel.ProviderUserID != providerUserID {
		return nil, ErrForbidden
	}
	prevStatus := rel.Status
	now := s.nowMs()
	rel.Status = StatusRevoked
	rel.TokenHash = ""
	rel.TokenCiphertext = ""
	rel.TokenPrefix = ""
	rel.RevokedAt = now
	rel.RevokedBy = "provider"
	rel.UpdatedAt = now
	if err := s.store.UpdateRelation(ctx, rel); err != nil {
		return nil, err
	}
	s.invalidateShareTokenCache(rel.ID)
	_ = s.store.ReplaceExposedModels(ctx, rel.ID, nil)
	if s.notifier != nil {
		s.notifier.SettleRequest(ctx, rel)
		if prevStatus == StatusActive || prevStatus == StatusPaused {
			s.notifier.NotifyRevoked(ctx, rel)
		}
	}
	s.pushStatusChanged(ctx, rel.ConsumerUserID, "consumer", rel, "")
	s.pushStatusChanged(ctx, rel.ProviderUserID, "provider", rel, "")
	return rel, nil
}

// DeleteConsumed cancels a pending request or unbinds an active/paused share from the consumer side.
func (s *Service) DeleteConsumed(ctx context.Context, tenantID, consumerUserID, shareID string) (*Relation, error) {
	rel, err := s.store.GetByID(ctx, shareID)
	if err != nil {
		return nil, err
	}
	if rel == nil || rel.TenantID != tenantID {
		return nil, ErrNotFound
	}
	if rel.ConsumerUserID != consumerUserID {
		return nil, ErrForbidden
	}
	now := s.nowMs()
	rel.Status = StatusRevoked
	rel.TokenHash = ""
	rel.TokenCiphertext = ""
	rel.TokenPrefix = ""
	rel.RevokedAt = now
	rel.RevokedBy = "consumer"
	rel.UpdatedAt = now
	if err := s.store.UpdateRelation(ctx, rel); err != nil {
		return nil, err
	}
	s.invalidateShareTokenCache(rel.ID)
	_ = s.store.ReplaceExposedModels(ctx, rel.ID, nil)
	if s.notifier != nil {
		s.notifier.SettleRequest(ctx, rel)
	}
	s.pushStatusChanged(ctx, rel.ProviderUserID, "provider", rel, "")
	s.pushStatusChanged(ctx, rel.ConsumerUserID, "consumer", rel, "")
	return rel, nil
}

// SyncExposedModels updates the provider's exposed model catalog for shareID and pushes updates to the consumer.
func (s *Service) SyncExposedModels(ctx context.Context, tenantID, providerUserID, providerMachineID, shareID string, models []ExposedModel) (*Relation, error) {
	rel, err := s.store.GetByID(ctx, shareID)
	if err != nil {
		return nil, err
	}
	if rel == nil || rel.TenantID != tenantID {
		return nil, ErrNotFound
	}
	if rel.ProviderUserID != providerUserID {
		return nil, ErrForbidden
	}
	if rel.Status != StatusActive && rel.Status != StatusPaused {
		return nil, ErrInvalidState
	}
	if err := s.store.ReplaceExposedModels(ctx, shareID, models); err != nil {
		return nil, err
	}
	if strings.TrimSpace(providerMachineID) != "" && rel.ProviderMachineID != strings.TrimSpace(providerMachineID) {
		rel.ProviderMachineID = strings.TrimSpace(providerMachineID)
	}
	rel.UpdatedAt = s.nowMs()
	if err := s.store.UpdateRelation(ctx, rel); err != nil {
		return nil, err
	}
	s.invalidateShareTokenCache(rel.ID)
	updatedModels, err := s.store.ListExposedModels(ctx, shareID)
	if err != nil {
		return nil, err
	}
	rel.Models = updatedModels
	if s.broadcast != nil {
		s.broadcast.BroadcastToUser(ctx, rel.ConsumerUserID, "agent_share.models_updated", map[string]any{
			"share_id": rel.ID,
			"models":   updatedModels,
		})
	}
	return rel, nil
}

// ListProviderRelations returns all incoming requests and grants for providerUserID.
func (s *Service) ListProviderRelations(ctx context.Context, tenantID, providerUserID, statusFilter string) ([]*Relation, error) {
	return s.store.ListByProvider(ctx, tenantID, providerUserID, statusFilter)
}

// ListConsumerRelations returns pending/active/paused shares for consumerUserID,
// with decrypted share tokens populated for active/paused shares so offline devices can reconcile.
func (s *Service) ListConsumerRelations(ctx context.Context, tenantID, consumerUserID string) ([]*Relation, error) {
	rels, err := s.store.ListByConsumer(ctx, tenantID, consumerUserID)
	if err != nil {
		return nil, err
	}
	for _, rel := range rels {
		if (rel.Status == StatusActive || rel.Status == StatusPaused) && rel.TokenCiphertext != "" {
			if tok, decErr := s.store.DecryptToken(rel.TokenCiphertext); decErr == nil {
				rel.Token = tok
			}
		}
	}
	return rels, nil
}

// AuthenticateShareToken resolves a bearer token (including exposed models) for OpenAI endpoints,
// reusing the short-lived in-memory cache when models are already populated.
func (s *Service) AuthenticateShareToken(ctx context.Context, rawToken string) (*Relation, error) {
	rawToken = strings.TrimSpace(rawToken)
	if rawToken == "" {
		return nil, ErrNotFound
	}
	tokenHash := HashToken(rawToken)
	now := time.Now()
	if s.now != nil {
		now = s.now()
	}
	s.tokenCacheMu.RLock()
	entry, ok := s.tokenCacheByHash[tokenHash]
	s.tokenCacheMu.RUnlock()
	if ok && entry.modelsLoaded && now.Before(entry.expiresAt) && entry.rel != nil {
		cp := *entry.rel
		cp.Models = append([]ExposedModel(nil), entry.rel.Models...)
		return &cp, nil
	}

	rel, err := s.store.GetByTokenHash(ctx, tokenHash)
	if err != nil {
		return nil, err
	}
	if rel == nil {
		return nil, ErrNotFound
	}
	s.putTokenCache(tokenHash, rel, true, now)
	return rel, nil
}

// AuthenticateShareTokenLite resolves a bearer token for hot chat/completions forwarding without
// loading exposed models, backed by a short-lived in-memory cache invalidated on any grant mutation.
func (s *Service) AuthenticateShareTokenLite(ctx context.Context, rawToken string) (*Relation, error) {
	rawToken = strings.TrimSpace(rawToken)
	if rawToken == "" {
		return nil, ErrNotFound
	}
	tokenHash := HashToken(rawToken)
	now := time.Now()
	if s.now != nil {
		now = s.now()
	}

	s.tokenCacheMu.RLock()
	entry, ok := s.tokenCacheByHash[tokenHash]
	s.tokenCacheMu.RUnlock()
	if ok && now.Before(entry.expiresAt) && entry.rel != nil {
		cp := *entry.rel
		return &cp, nil
	}

	rel, err := s.store.GetByTokenHashLite(ctx, tokenHash)
	if err != nil {
		return nil, err
	}
	if rel == nil {
		return nil, ErrNotFound
	}

	s.putTokenCache(tokenHash, rel, false, now)
	return rel, nil
}

func (s *Service) putTokenCache(tokenHash string, rel *Relation, modelsLoaded bool, now time.Time) {
	s.tokenCacheMu.Lock()
	defer s.tokenCacheMu.Unlock()
	if s.tokenCacheByHash == nil {
		s.tokenCacheByHash = make(map[string]cachedTokenEntry)
		s.tokenHashByShare = make(map[string]string)
	}
	const maxTokenCacheEntries = 4096
	if len(s.tokenCacheByHash) >= maxTokenCacheEntries {
		for h, e := range s.tokenCacheByHash {
			if !now.Before(e.expiresAt) {
				delete(s.tokenCacheByHash, h)
				if e.rel != nil && s.tokenHashByShare[e.rel.ID] == h {
					delete(s.tokenHashByShare, e.rel.ID)
				}
			}
		}
		if len(s.tokenCacheByHash) >= maxTokenCacheEntries {
			s.tokenCacheByHash = make(map[string]cachedTokenEntry)
			s.tokenHashByShare = make(map[string]string)
		}
	}
	if oldHash, exists := s.tokenHashByShare[rel.ID]; exists && oldHash != tokenHash {
		delete(s.tokenCacheByHash, oldHash)
	}
	cachedCopy := *rel
	if modelsLoaded {
		cachedCopy.Models = append([]ExposedModel(nil), rel.Models...)
	}
	s.tokenCacheByHash[tokenHash] = cachedTokenEntry{
		rel:          &cachedCopy,
		modelsLoaded: modelsLoaded,
		expiresAt:    now.Add(tokenCacheTTL),
	}
	s.tokenHashByShare[rel.ID] = tokenHash
}

func (s *Service) pushStatusChanged(ctx context.Context, targetUserID, role string, rel *Relation, plainToken string) {
	if s.broadcast == nil || strings.TrimSpace(targetUserID) == "" || rel == nil {
		return
	}
	payload := map[string]any{
		"role":                role,
		"share_id":            rel.ID,
		"status":              rel.Status,
		"consumer_user_id":    rel.ConsumerUserID,
		"consumer_contact":    rel.ConsumerContact,
		"consumer_name":       rel.ConsumerName,
		"consumer_machine_id": rel.ConsumerMachineID,
		"provider_user_id":    rel.ProviderUserID,
		"provider_contact":    rel.ProviderContact,
		"provider_name":       rel.ProviderName,
		"provider_machine_id": rel.ProviderMachineID,
		"provider_hub_url":    rel.ProviderHubURL,
		"revoked_by":          rel.RevokedBy,
		"models":              rel.Models,
		"updated_at":          rel.UpdatedAt,
	}
	if plainToken != "" {
		payload["token"] = plainToken
	}
	s.broadcast.BroadcastToUser(ctx, targetUserID, "agent_share.status_changed", payload)
}

// PeerLabel returns a friendly label for display.
func PeerLabel(name, contact string) string {
	name = strings.TrimSpace(name)
	contact = strings.TrimSpace(contact)
	if name != "" && contact != "" && !strings.EqualFold(name, contact) {
		return fmt.Sprintf("%s (%s)", name, contact)
	}
	if name != "" {
		return name
	}
	return contact
}

// GetRelation returns one relation by ID (including exposed models).
func (s *Service) GetRelation(ctx context.Context, shareID string) (*Relation, error) {
	return s.store.GetByID(ctx, shareID)
}

// UpdateRelationPeerInfo persists the provider identity resolved from a remote Hub during cross-Hub request creation.
func (s *Service) UpdateRelationPeerInfo(ctx context.Context, shareID, providerUserID, providerName, providerContact string) error {
	rel, err := s.store.GetByID(ctx, shareID)
	if err != nil || rel == nil {
		return err
	}
	if strings.TrimSpace(providerUserID) != "" {
		rel.ProviderUserID = strings.TrimSpace(providerUserID)
	}
	if strings.TrimSpace(providerName) != "" {
		rel.ProviderName = strings.TrimSpace(providerName)
	}
	if strings.TrimSpace(providerContact) != "" {
		rel.ProviderContact = strings.TrimSpace(providerContact)
	}
	rel.UpdatedAt = s.nowMs()
	return s.store.UpdateRelation(ctx, rel)
}

// DecryptRelationToken decrypts the stored Share Token ciphertext for authorized Hub-to-Hub sync.
func (s *Service) DecryptRelationToken(rel *Relation) string {
	if rel == nil || strings.TrimSpace(rel.TokenCiphertext) == "" {
		return ""
	}
	tok, err := s.store.DecryptToken(rel.TokenCiphertext)
	if err != nil {
		return ""
	}
	return tok
}

// CreateFederatedRequestOut stores a pending outgoing cross-Hub request on the consumer's Hub.
func (s *Service) CreateFederatedRequestOut(
	ctx context.Context,
	tenantID, consumerUserID, providerContact, note, consumerHubURL, providerHubURL, providerTenantID, federationSecret string,
) (*Relation, error) {
	providerContact = strings.TrimSpace(providerContact)
	note = strings.TrimSpace(note)
	if consumerUserID == "" || providerContact == "" || providerHubURL == "" || len(federationSecret) < 32 {
		return nil, ErrInvalidInput
	}
	if len([]rune(note)) > 200 {
		note = string([]rune(note)[:200])
	}
	consumer, _ := s.users.LookupByID(ctx, tenantID, consumerUserID)
	consumerContact := consumerUserID
	consumerName := ""
	if consumer != nil {
		if strings.TrimSpace(consumer.Contact) != "" {
			consumerContact = strings.TrimSpace(consumer.Contact)
		}
		consumerName = strings.TrimSpace(consumer.Name)
	}
	id, err := generateID("as_")
	if err != nil {
		return nil, err
	}
	now := s.nowMs()
	rel := &Relation{
		ID:               id,
		TenantID:         tenantID,
		ConsumerUserID:   consumerUserID,
		ConsumerContact:  consumerContact,
		ConsumerName:     consumerName,
		ProviderUserID:   "remote:" + providerContact,
		ProviderContact:  providerContact,
		ProviderName:     providerContact,
		Note:             note,
		Status:           StatusPending,
		ConsumerHubURL:   strings.TrimRight(strings.TrimSpace(consumerHubURL), "/"),
		ProviderHubURL:   strings.TrimRight(strings.TrimSpace(providerHubURL), "/"),
		ProviderTenantID: strings.TrimSpace(providerTenantID),
		FederationSecret: federationSecret,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	if err := s.store.InsertRelation(ctx, rel); err != nil {
		return nil, err
	}
	return rel, nil
}

// ReceiveFederatedRequest stores an incoming cross-Hub request on the provider's Hub
// and triggers the local bell/OS notification and WS push.
func (s *Service) ReceiveFederatedRequest(ctx context.Context, in Relation) (*Relation, error) {
	in.ID = strings.TrimSpace(in.ID)
	in.ProviderUserID = strings.TrimSpace(in.ProviderUserID)
	in.ConsumerHubURL = strings.TrimRight(strings.TrimSpace(in.ConsumerHubURL), "/")
	in.ProviderHubURL = strings.TrimRight(strings.TrimSpace(in.ProviderHubURL), "/")
	if in.ID == "" || in.ProviderUserID == "" || in.ConsumerHubURL == "" || len(in.FederationSecret) < 32 {
		return nil, ErrInvalidInput
	}
	existing, err := s.store.GetByID(ctx, in.ID)
	if err != nil {
		return nil, err
	}
	now := s.nowMs()
	if existing != nil {
		existing.Status = StatusPending
		existing.Note = in.Note
		existing.ConsumerContact = in.ConsumerContact
		existing.ConsumerName = in.ConsumerName
		existing.ConsumerHubURL = in.ConsumerHubURL
		existing.ProviderHubURL = in.ProviderHubURL
		existing.FederationSecret = in.FederationSecret
		existing.UpdatedAt = now
		existing.RespondedAt = 0
		if err := s.store.UpdateRelation(ctx, existing); err != nil {
			return nil, err
		}
		if s.notifier != nil {
			s.notifier.NotifyRequest(ctx, existing)
		}
		s.pushStatusChanged(ctx, existing.ProviderUserID, "provider", existing, "")
		return existing, nil
	}
	rel := &Relation{
		ID:               in.ID,
		TenantID:         in.TenantID,
		ConsumerUserID:   in.ConsumerUserID,
		ConsumerContact:  in.ConsumerContact,
		ConsumerName:     in.ConsumerName,
		ProviderUserID:   in.ProviderUserID,
		ProviderContact:  in.ProviderContact,
		ProviderName:     in.ProviderName,
		Note:             in.Note,
		Status:           StatusPending,
		ConsumerHubURL:   in.ConsumerHubURL,
		ProviderHubURL:   in.ProviderHubURL,
		ProviderTenantID: in.TenantID,
		FederationSecret: in.FederationSecret,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	if err := s.store.InsertRelation(ctx, rel); err != nil {
		return nil, err
	}
	if s.notifier != nil {
		s.notifier.NotifyRequest(ctx, rel)
	}
	s.pushStatusChanged(ctx, rel.ProviderUserID, "provider", rel, "")
	return rel, nil
}

// ApplyFederatedEvent updates a relation from a verified remote Hub event and fans out
// local notifications + WS events to the affected user's online devices.
func (s *Service) ApplyFederatedEvent(
	ctx context.Context,
	shareID, event, providerUserID, providerName, providerContact, plainToken string,
	models []ExposedModel,
) (*Relation, error) {
	rel, err := s.store.GetByID(ctx, shareID)
	if err != nil {
		return nil, err
	}
	if rel == nil {
		return nil, ErrNotFound
	}
	defer s.invalidateShareTokenCache(rel.ID)
	now := s.nowMs()
	if strings.TrimSpace(providerUserID) != "" {
		rel.ProviderUserID = strings.TrimSpace(providerUserID)
	}
	if strings.TrimSpace(providerName) != "" {
		rel.ProviderName = strings.TrimSpace(providerName)
	}
	if strings.TrimSpace(providerContact) != "" {
		rel.ProviderContact = strings.TrimSpace(providerContact)
	}

	switch strings.ToLower(strings.TrimSpace(event)) {
	case "accept":
		rel.Status = StatusActive
		rel.RespondedAt = now
		if tok := strings.TrimSpace(plainToken); tok != "" {
			ct, err := s.store.EncryptToken(tok)
			if err != nil {
				return nil, err
			}
			rel.TokenHash = HashToken(tok)
			rel.TokenCiphertext = ct
			if len(tok) >= 12 {
				rel.TokenPrefix = tok[:12]
			}
		}
		rel.UpdatedAt = now
		if err := s.store.UpdateRelation(ctx, rel); err != nil {
			return nil, err
		}
		if len(models) > 0 {
			if err := s.store.ReplaceExposedModels(ctx, rel.ID, models); err == nil {
				rel.Models = models
			}
		}
		if s.notifier != nil {
			s.notifier.NotifyResult(ctx, rel, "accept")
		}
		s.pushStatusChanged(ctx, rel.ConsumerUserID, "consumer", rel, plainToken)
		return rel, nil

	case "reject":
		rel.Status = StatusRejected
		rel.RespondedAt = now
		rel.UpdatedAt = now
		if err := s.store.UpdateRelation(ctx, rel); err != nil {
			return nil, err
		}
		if s.notifier != nil {
			s.notifier.NotifyResult(ctx, rel, "reject")
		}
		s.pushStatusChanged(ctx, rel.ConsumerUserID, "consumer", rel, "")
		return rel, nil

	case "pause":
		rel.Status = StatusPaused
		rel.PausedAt = now
		rel.UpdatedAt = now
		if err := s.store.UpdateRelation(ctx, rel); err != nil {
			return nil, err
		}
		s.pushStatusChanged(ctx, rel.ConsumerUserID, "consumer", rel, "")
		return rel, nil

	case "resume":
		rel.Status = StatusActive
		rel.PausedAt = 0
		rel.UpdatedAt = now
		if err := s.store.UpdateRelation(ctx, rel); err != nil {
			return nil, err
		}
		s.pushStatusChanged(ctx, rel.ConsumerUserID, "consumer", rel, "")
		return rel, nil

	case "revoke", "revoke_by_provider":
		prevStatus := rel.Status
		rel.Status = StatusRevoked
		rel.TokenHash = ""
		rel.TokenCiphertext = ""
		rel.TokenPrefix = ""
		rel.RevokedAt = now
		rel.RevokedBy = "provider"
		rel.UpdatedAt = now
		if err := s.store.UpdateRelation(ctx, rel); err != nil {
			return nil, err
		}
		_ = s.store.ReplaceExposedModels(ctx, rel.ID, nil)
		if s.notifier != nil && (prevStatus == StatusActive || prevStatus == StatusPaused) {
			s.notifier.NotifyRevoked(ctx, rel)
		}
		s.pushStatusChanged(ctx, rel.ConsumerUserID, "consumer", rel, "")
		return rel, nil

	case "revoke_by_consumer":
		rel.Status = StatusRevoked
		rel.TokenHash = ""
		rel.TokenCiphertext = ""
		rel.TokenPrefix = ""
		rel.RevokedAt = now
		rel.RevokedBy = "consumer"
		rel.UpdatedAt = now
		if err := s.store.UpdateRelation(ctx, rel); err != nil {
			return nil, err
		}
		_ = s.store.ReplaceExposedModels(ctx, rel.ID, nil)
		if s.notifier != nil {
			s.notifier.SettleRequest(ctx, rel)
		}
		s.pushStatusChanged(ctx, rel.ProviderUserID, "provider", rel, "")
		return rel, nil

	case "models_updated":
		if err := s.store.ReplaceExposedModels(ctx, rel.ID, models); err != nil {
			return nil, err
		}
		rel.UpdatedAt = now
		if err := s.store.UpdateRelation(ctx, rel); err != nil {
			return nil, err
		}
		updated, err := s.store.ListExposedModels(ctx, rel.ID)
		if err != nil {
			return nil, err
		}
		rel.Models = updated
		if s.broadcast != nil {
			s.broadcast.BroadcastToUser(ctx, rel.ConsumerUserID, "agent_share.models_updated", map[string]any{
				"share_id": rel.ID,
				"models":   updated,
			})
		}
		return rel, nil

	default:
		return nil, ErrInvalidInput
	}
}
