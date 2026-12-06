package notification

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/guinav"
	"github.com/google/uuid"
)

// HubResolver resolves target Hub endpoints based on audience type and IDs.
type HubResolver interface {
	// AllHubs returns all registered and active Hub endpoints.
	AllHubs(ctx context.Context) ([]HubEndpoint, error)
	// HubsByIDs returns Hub endpoints for the given Hub IDs.
	HubsByIDs(ctx context.Context, hubIDs []string) ([]HubEndpoint, error)
	// HubsByTenantPairs returns Hub endpoints derived from "hub_id:tenant_id" pairs.
	// The returned endpoints correspond to the unique Hub IDs extracted from the pairs.
	HubsByTenantPairs(ctx context.Context, pairs []string) ([]HubEndpoint, error)
}

// hubCascade is the publish and revoke side effect. *CascadeService implements it.
type hubCascade interface {
	DispatchToHubs(ctx context.Context, notif *Notification, targetHubs []HubEndpoint) error
	DispatchRevoke(ctx context.Context, notifID string, targetHubs []HubEndpoint) error
}

// ScheduledDispatchOwner is the HA gate for the due-draft promoter.
// One live node starts a send. Before the Hub push it writes a dispatch
// lease and replicates that lease, so a node that becomes owner while the
// push is still running leaves the draft alone. DispatchLease is how long
// that fence lasts; after it, a dead sender can be taken over. An empty
// DispatchIdentity means this process has no peer database to fence.
type ScheduledDispatchOwner interface {
	OwnsScheduledDispatch() bool
	DispatchIdentity() string
	DispatchLease() time.Duration
}

// Service implements HubCenter notification business logic.
type Service struct {
	store      Store
	cascade    hubCascade
	resolver   HubResolver
	sync       SyncRecorder
	owner      ScheduledDispatchOwner
	translator Translator
	// sending is the in-process attempt for a draft. The row stays a draft
	// until that attempt finishes, so the next tick must not start another.
	sending sync.Map
}

// SyncRecorder records notification state changes for HubCenter HA.
type SyncRecorder interface {
	AppendNotification(ctx context.Context, item *Notification)
	DeleteNotification(ctx context.Context, id string)
}

// NewService creates a new HubCenter notification service.
func NewService(store Store, cascade *CascadeService, resolver HubResolver) *Service {
	svc := &Service{
		store:    store,
		resolver: resolver,
	}
	if cascade != nil {
		svc.cascade = cascade
	}
	return svc
}

func (s *Service) SetSyncRecorder(recorder SyncRecorder) {
	if s == nil {
		return
	}
	s.sync = recorder
}

func (s *Service) SetDispatchOwner(owner ScheduledDispatchOwner) {
	if s == nil {
		return
	}
	s.owner = owner
}

// SetTranslator installs the model-service translator used when an admin
// publishes a notice. The translated locales cascade to Hubs with the notice.
func (s *Service) SetTranslator(tr Translator) {
	if s == nil {
		return
	}
	s.translator = tr
}

func (s *Service) localesForCreate(ctx context.Context, req CreateRequest) (string, map[string]LocaleCopy) {
	if len(req.Locales) > 0 {
		return NormalizeNotificationLang(req.SourceLang), cloneLocales(req.Locales)
	}
	var tr Translator
	if s != nil {
		tr = s.translator
	}
	return fillNotificationLocales(ctx, req.SourceLang, req.TargetLangs, LocaleCopy{
		Title:      strings.TrimSpace(req.Title),
		Content:    strings.TrimSpace(req.Content),
		ButtonText: strings.TrimSpace(req.ButtonText),
	}, tr)
}

// Validation errors.
var (
	ErrTitleRequired       = errors.New("title is required")
	ErrTitleTooLong        = errors.New("title exceeds 100 characters")
	ErrContentRequired     = errors.New("content is required")
	ErrContentTooLong      = errors.New("content exceeds 2000 characters")
	ErrInvalidCategory     = errors.New("invalid category")
	ErrInvalidAudience     = errors.New("invalid audience type")
	ErrInvalidPriority     = errors.New("invalid priority")
	ErrInvalidStatus       = errors.New("invalid notification status")
	ErrAudienceIDsRequired = errors.New("audience_ids required for hub/hub_tenant audience")
	ErrNotFound            = errors.New("notification not found")
	ErrCannotRevoke        = errors.New("only published notifications can be revoked")
	ErrCannotDelete        = errors.New("published notifications must be revoked before delete")
	// Pinned-card validation errors.
	ErrLinkURLInvalid    = errors.New("link_url must be an http(s) URL or a maclaw://nav feature link")
	ErrLinkURLTooLong    = errors.New("link_url exceeds 500 characters")
	ErrButtonTextTooLong = errors.New("button_text exceeds 20 characters")
)

// validatePinnedFields validates the pinned-card extras and applies defaults:
// an empty button label falls back to the source language's "View details",
// the link must be http(s) or a maclaw://nav feature link, and both stay
// within caps. A feature link is stored in canonical form.
func validatePinnedFields(req *CreateRequest) error {
	req.LinkURL = strings.TrimSpace(req.LinkURL)
	if req.LinkURL != "" {
		canonical, ok := guinav.Canonical(req.LinkURL)
		if !ok {
			return ErrLinkURLInvalid
		}
		if len([]rune(canonical)) > 500 {
			return ErrLinkURLTooLong
		}
		req.LinkURL = canonical
	}
	req.ButtonText = strings.TrimSpace(req.ButtonText)
	if req.ButtonText == "" && (req.Pinned || req.PinnedForever) {
		req.ButtonText = DefaultPinnedButtonForLang(req.SourceLang)
	}
	if len([]rune(req.ButtonText)) > 20 {
		return ErrButtonTextTooLong
	}
	if req.PinnedForever {
		// A permanent pin is still a pin; keep the flag pair consistent.
		req.Pinned = true
	}
	repeat, cycle, limit, err := normalizePinnedSchedule(req.DisplayRepeat, req.DisplayCycle, req.DisplayLimit, req.Pinned || req.PinnedForever, true)
	if err != nil {
		return err
	}
	req.DisplayRepeat = repeat
	req.DisplayCycle = cycle
	req.DisplayLimit = limit
	return nil
}

// CreateNotification validates the request, persists the notification, and triggers
// cascade dispatch to target Hubs. The cascade dispatch is done asynchronously
// (fire and forget with status recording).
func (s *Service) CreateNotification(ctx context.Context, req CreateRequest) (*Notification, error) {
	if err := validateCreateRequest(req); err != nil {
		return nil, err
	}
	if err := validatePinnedFields(&req); err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	sourceLang, locales := s.localesForCreate(ctx, req)
	notif := &Notification{
		ID:            uuid.New().String(),
		Title:         strings.TrimSpace(req.Title),
		Content:       strings.TrimSpace(req.Content),
		Category:      req.Category,
		Priority:      req.Priority,
		AudienceType:  req.AudienceType,
		AudienceIDs:   req.AudienceIDs,
		Status:        StatusPublished,
		IMPush:        req.IMPush,
		Pinned:        req.Pinned,
		PinnedForever: req.PinnedForever,
		LinkURL:       req.LinkURL,
		ButtonText:    req.ButtonText,
		DisplayRepeat: req.DisplayRepeat,
		DisplayCycle:  req.DisplayCycle,
		DisplayLimit:  req.DisplayLimit,
		SourceLang:    sourceLang,
		Locales:       locales,
		CreatedBy:     req.CreatedBy,
		PublishAt:     req.PublishAt,
		ExpireAt:      req.ExpireAt,
		CreatedAt:     now,
		UpdatedAt:     now,
	}

	if req.Status == StatusDraft {
		notif.Status = StatusDraft
	}
	// If publish_at is in the future, save as draft instead.
	if notif.Status == StatusPublished && req.PublishAt != nil && req.PublishAt.After(now) {
		notif.Status = StatusDraft
	}

	// Default priority to normal if not specified.
	if notif.Priority == "" {
		notif.Priority = PriorityNormal
	}

	if err := s.store.Create(ctx, notif); err != nil {
		return nil, fmt.Errorf("persist notification: %w", err)
	}
	if s.sync != nil {
		s.sync.AppendNotification(ctx, notif)
	}

	// If published immediately, trigger cascade dispatch asynchronously.
	if notif.Status == StatusPublished {
		go s.dispatchCascade(notif)
	}

	return notif, nil
}

// PublishDue releases drafts whose publish_at has arrived. A publish request
// with a future time is stored as a draft; this is what sends it. A draft
// with no publish_at is left alone. A due draft that has already expired is
// marked expired and is not cascaded.
//
// Each HA node has its own database, so a local claim does not stop a peer
// from cascading the same draft. Only the node ScheduledDispatchOwner names
// may start a send. The row stays a draft until the cascade attempt
// finishes, then it is claimed and replicated. Before that push, the sender
// writes a dispatch lease and replicates it. A peer that becomes owner
// while the lease is current leaves the draft alone. A crash or a resolve
// failure leaves the draft; the lease expires so another owner can send.
// Two nodes that cannot see each other past the probe grace can still both
// send. That window is the partition itself.
func (s *Service) PublishDue(ctx context.Context, now time.Time) error {
	if s == nil || s.store == nil {
		return nil
	}
	if s.owner != nil && !s.owner.OwnsScheduledDispatch() {
		return nil
	}
	now = now.UTC()
	self, leaseFor := "", time.Duration(0)
	if s.owner != nil {
		self = strings.TrimSpace(s.owner.DispatchIdentity())
		leaseFor = s.owner.DispatchLease()
	}
	due, err := s.store.ListDueDrafts(ctx, now)
	if err != nil {
		return err
	}
	for _, item := range due {
		if item == nil || item.ID == "" {
			continue
		}
		if _, busy := s.sending.Load(item.ID); busy {
			continue
		}
		if dispatchLeaseHeldByOther(item, self, now) {
			continue
		}
		if item.ExpireAt != nil && !item.ExpireAt.After(now) {
			s.expireDueDraft(ctx, item, now)
			continue
		}
		if _, loaded := s.sending.LoadOrStore(item.ID, struct{}{}); loaded {
			continue
		}
		cp := *item
		if self != "" && leaseFor > 0 {
			until := now.Add(leaseFor)
			ok, err := s.store.ClaimDispatch(ctx, cp.ID, self, until, now)
			if err != nil {
				log.Printf("[notification] lease due draft %s: %v", cp.ID, err)
				s.sending.Delete(cp.ID)
				continue
			}
			if !ok {
				s.sending.Delete(cp.ID)
				continue
			}
			cp.DispatchNode = self
			cp.DispatchUntil = &until
			cp.UpdatedAt = now
			if s.sync != nil {
				s.sync.AppendNotification(ctx, &cp)
			}
		}
		if s.cascade == nil || s.resolver == nil {
			s.finishScheduledSend(&cp)
			continue
		}
		go s.finishScheduledSend(&cp)
	}
	return nil
}

// dispatchLeaseHeldByOther reports that a different node already started
// this send and its fence has not expired. The holder may renew. A missing
// or elapsed lease is free to claim.
func dispatchLeaseHeldByOther(item *Notification, self string, now time.Time) bool {
	if item == nil || item.DispatchUntil == nil || !item.DispatchUntil.After(now) {
		return false
	}
	holder := strings.TrimSpace(item.DispatchNode)
	return holder != "" && holder != strings.TrimSpace(self)
}

func (s *Service) expireDueDraft(ctx context.Context, item *Notification, now time.Time) {
	ok, err := s.store.ClaimDraft(ctx, item.ID, StatusExpired, now)
	if err != nil {
		log.Printf("[notification] claim due draft %s: %v", item.ID, err)
		return
	}
	if !ok {
		return
	}
	fresh := item
	fresh.Status = StatusExpired
	fresh.UpdatedAt = now
	got, err := s.store.GetByID(ctx, item.ID)
	if err != nil {
		log.Printf("[notification] reload due draft %s: %v", item.ID, err)
	} else if got == nil {
		return
	} else {
		fresh = got
	}
	if s.sync != nil {
		s.sync.AppendNotification(ctx, fresh)
	}
}

func (s *Service) finishScheduledSend(n *Notification) {
	if s == nil || n == nil {
		return
	}
	defer s.sending.Delete(n.ID)
	if err := s.dispatchCascade(n); err != nil {
		log.Printf("[notification] cascade due draft %s: %v", n.ID, err)
		return
	}
	claimedAt := time.Now().UTC()
	ok, err := s.store.ClaimDraft(context.Background(), n.ID, StatusPublished, claimedAt)
	if err != nil {
		log.Printf("[notification] claim due draft %s: %v", n.ID, err)
		return
	}
	if !ok {
		return
	}
	fresh := n
	fresh.Status = StatusPublished
	fresh.UpdatedAt = claimedAt
	got, err := s.store.GetByID(context.Background(), n.ID)
	if err != nil {
		log.Printf("[notification] reload due draft %s: %v", n.ID, err)
	} else if got != nil {
		fresh = got
	}
	if s.sync != nil {
		s.sync.AppendNotification(context.Background(), fresh)
	}
}

// RunScheduledPublisher releases due drafts once a minute until ctx ends.
func (s *Service) RunScheduledPublisher(ctx context.Context) {
	if s == nil {
		return
	}
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		if err := s.PublishDue(ctx, time.Now()); err != nil {
			log.Printf("[notification] publish due: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// ListNotifications returns a paginated list of notifications with cascade results.
func (s *Service) ListNotifications(ctx context.Context, filter ListFilter) ([]*NotificationWithCascade, int, error) {
	notifications, total, err := s.store.List(ctx, filter)
	if err != nil {
		return nil, 0, fmt.Errorf("list notifications: %w", err)
	}

	results := make([]*NotificationWithCascade, 0, len(notifications))
	for _, n := range notifications {
		cascadeResults, _ := s.store.GetCascadeResults(ctx, n.ID)
		results = append(results, &NotificationWithCascade{
			Notification:   n,
			CascadeResults: cascadeResults,
		})
	}

	return results, total, nil
}

// GetByID retrieves a notification by ID along with its cascade results.
func (s *Service) GetByID(ctx context.Context, id string) (*NotificationWithCascade, error) {
	notif, err := s.store.GetByID(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("get notification: %w", err)
	}
	if notif == nil {
		return nil, ErrNotFound
	}

	cascadeResults, _ := s.store.GetCascadeResults(ctx, id)
	return &NotificationWithCascade{
		Notification:   notif,
		CascadeResults: cascadeResults,
	}, nil
}

// RevokeNotification sets a notification's status to revoked and cascades
// the revoke signal to all Hubs that received this notification.
func (s *Service) RevokeNotification(ctx context.Context, id string) error {
	notif, err := s.store.GetByID(ctx, id)
	if err != nil {
		return fmt.Errorf("get notification: %w", err)
	}
	if notif == nil {
		return ErrNotFound
	}
	if notif.Status != StatusPublished {
		return ErrCannotRevoke
	}

	now := time.Now().UTC()
	if err := s.store.UpdateStatus(ctx, id, StatusRevoked, now); err != nil {
		return fmt.Errorf("update status: %w", err)
	}
	notif.Status = StatusRevoked
	notif.UpdatedAt = now
	if s.sync != nil {
		s.sync.AppendNotification(ctx, notif)
	}

	// Cascade revoke to all Hubs that received this notification (async).
	go s.dispatchRevoke(notif)

	return nil
}

// DeleteNotification permanently removes a notification that is no longer
// active. Published notifications must be revoked first so every target Hub
// receives the cascade revoke before HubCenter cleans up the history entry.
func (s *Service) DeleteNotification(ctx context.Context, id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return ErrNotFound
	}
	notif, err := s.store.GetByID(ctx, id)
	if err != nil {
		return fmt.Errorf("get notification: %w", err)
	}
	if notif == nil {
		return ErrNotFound
	}
	if notif.Status == StatusPublished {
		return ErrCannotDelete
	}
	if err := s.store.Delete(ctx, id); err != nil {
		return fmt.Errorf("delete notification: %w", err)
	}
	if s.sync != nil {
		s.sync.DeleteNotification(ctx, id)
	}
	return nil
}

// CascadeAttemptBudget bounds one Hub push. HA waits out a probe interval
// plus this budget before another node may release the same draft, so a
// single missed probe cannot overlap the owner that is still sending.
const CascadeAttemptBudget = 60 * time.Second

// dispatchCascade resolves target Hubs and dispatches the notification.
// A resolve error leaves a scheduled draft unclaimed. An empty audience is
// a finished attempt.
func (s *Service) dispatchCascade(notif *Notification) error {
	if s == nil || s.cascade == nil || s.resolver == nil || notif == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), CascadeAttemptBudget)
	defer cancel()

	targetHubs, err := s.resolveAudience(ctx, notif.AudienceType, notif.AudienceIDs)
	if err != nil {
		fmt.Printf("[notification] dispatchCascade: resolve audience failed for %s: %v\n", notif.ID, err)
		return err
	}
	if len(targetHubs) == 0 {
		return nil
	}

	return s.cascade.DispatchToHubs(ctx, notif, targetHubs)
}

// dispatchRevoke resolves target Hubs and sends revoke signals asynchronously.
func (s *Service) dispatchRevoke(notif *Notification) {
	if s == nil || s.cascade == nil || s.resolver == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), CascadeAttemptBudget)
	defer cancel()

	targetHubs, err := s.resolveAudience(ctx, notif.AudienceType, notif.AudienceIDs)
	if err != nil {
		// Log but do not propagate — async fire-and-forget.
		fmt.Printf("[notification] dispatchRevoke: resolve audience failed for %s: %v\n", notif.ID, err)
		return
	}
	if len(targetHubs) == 0 {
		return
	}

	_ = s.cascade.DispatchRevoke(ctx, notif.ID, targetHubs)
}

// resolveAudience determines which Hub endpoints should receive the notification
// based on the audience type:
//   - "all" → all registered Hub URLs
//   - "hub" → specific Hub URLs from audience_ids
//   - "hub_tenant" → Hub URLs extracted from "hub_id:tenant_id" pairs in audience_ids
func (s *Service) resolveAudience(ctx context.Context, audienceType AudienceType, audienceIDs []string) ([]HubEndpoint, error) {
	switch audienceType {
	case AudienceAll:
		return s.resolver.AllHubs(ctx)
	case AudienceHub:
		return s.resolver.HubsByIDs(ctx, audienceIDs)
	case AudienceHubTenant:
		return s.resolver.HubsByTenantPairs(ctx, audienceIDs)
	default:
		return nil, fmt.Errorf("unknown audience type: %s", audienceType)
	}
}

// validateCreateRequest validates all fields of a CreateRequest.
func validateCreateRequest(req CreateRequest) error {
	// Title validation.
	title := strings.TrimSpace(req.Title)
	if title == "" {
		return ErrTitleRequired
	}
	if len([]rune(title)) > 100 {
		return ErrTitleTooLong
	}

	// Content validation.
	content := strings.TrimSpace(req.Content)
	if content == "" {
		return ErrContentRequired
	}
	if len([]rune(content)) > 2000 {
		return ErrContentTooLong
	}

	// Category validation.
	if !ValidCategory(req.Category) {
		return ErrInvalidCategory
	}

	// Priority validation (empty defaults to normal, non-empty must be valid).
	if req.Priority != "" && !ValidPriority(req.Priority) {
		return ErrInvalidPriority
	}
	if req.Status != "" && req.Status != StatusDraft && req.Status != StatusPublished {
		return ErrInvalidStatus
	}

	// Audience validation.
	if !ValidAudienceType(req.AudienceType) {
		return ErrInvalidAudience
	}
	// "hub" and "hub_tenant" require audience_ids.
	if (req.AudienceType == AudienceHub || req.AudienceType == AudienceHubTenant) && len(req.AudienceIDs) == 0 {
		return ErrAudienceIDsRequired
	}

	return nil
}
