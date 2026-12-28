package agentshare

import (
	"context"
	"errors"
	"fmt"
	"strings"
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

// Service implements Agent Share control-plane logic on Hub.
type Service struct {
	store     *Store
	users     UserLookup
	notifier  Notifier
	broadcast EventBroadcaster
	now       func() time.Time
}

// NewService constructs a Hub Agent Share service.
func NewService(store *Store, users UserLookup, notifier Notifier, broadcast EventBroadcaster) *Service {
	return &Service{
		store:     store,
		users:     users,
		notifier:  notifier,
		broadcast: broadcast,
		now:       time.Now,
	}
}

func (s *Service) nowMs() int64 {
	if s != nil && s.now != nil {
		return s.now().UnixMilli()
	}
	return time.Now().UnixMilli()
}

// CreateRequest creates a pending Agent Share request from consumerUserID to target contact (email or phone).
func (s *Service) CreateRequest(ctx context.Context, tenantID, consumerUserID, contact, note string) (*Relation, error) {
	contact = strings.TrimSpace(contact)
	note = strings.TrimSpace(note)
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
	if strings.TrimSpace(target.UserID) == strings.TrimSpace(consumerUserID) {
		return nil, ErrSelfShare
	}

	// Idempotent check for existing non-revoked relation.
	existing, err := s.store.FindLatestPair(ctx, tenantID, consumerUserID, target.UserID)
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
		existing.ProviderContact = providerContact
		existing.ProviderName = strings.TrimSpace(target.Name)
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
		ID:              id,
		TenantID:        tenantID,
		ConsumerUserID:  consumerUserID,
		ConsumerContact: consumerContact,
		ConsumerName:    consumerName,
		ProviderUserID:  target.UserID,
		ProviderContact: providerContact,
		ProviderName:    strings.TrimSpace(target.Name),
		Note:            note,
		Status:          StatusPending,
		CreatedAt:       now,
		UpdatedAt:       now,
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

// AuthenticateShareToken resolves a bearer token for OpenAI relay endpoints.
func (s *Service) AuthenticateShareToken(ctx context.Context, rawToken string) (*Relation, error) {
	rawToken = strings.TrimSpace(rawToken)
	if rawToken == "" {
		return nil, ErrNotFound
	}
	rel, err := s.store.GetByTokenHash(ctx, HashToken(rawToken))
	if err != nil {
		return nil, err
	}
	if rel == nil {
		return nil, ErrNotFound
	}
	return rel, nil
}

func (s *Service) pushStatusChanged(ctx context.Context, targetUserID, role string, rel *Relation, plainToken string) {
	if s.broadcast == nil || strings.TrimSpace(targetUserID) == "" || rel == nil {
		return
	}
	payload := map[string]any{
		"role":             role,
		"share_id":         rel.ID,
		"status":           rel.Status,
		"consumer_user_id": rel.ConsumerUserID,
		"consumer_contact": rel.ConsumerContact,
		"consumer_name":    rel.ConsumerName,
		"provider_user_id": rel.ProviderUserID,
		"provider_contact": rel.ProviderContact,
		"provider_name":    rel.ProviderName,
		"revoked_by":       rel.RevokedBy,
		"models":           rel.Models,
		"updated_at":       rel.UpdatedAt,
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
