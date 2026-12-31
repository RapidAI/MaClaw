package botmgmt

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
	"github.com/RapidAI/CodeClaw/hub/internal/store"
)

const (
	CollabDesktopAccessNone     = store.CollabDesktopAccessNone
	CollabDesktopAccessView     = store.CollabDesktopAccessView
	CollabDesktopAccessTakeover = store.CollabDesktopAccessTakeover

	CollabDesktopKindLinuxIsolated = "linux_isolated"
	CollabDesktopKindAndroid       = "android"
	CollabDesktopKindHostGUI       = "host_gui"

	collabViewTokenTTL          = 30 * time.Minute
	collabTakeoverIdleTimeout   = 15 * time.Minute
	collabTakeoverMaxDuration   = 60 * time.Minute
	collabTakeoverSweepInterval = 30 * time.Second
	collabAuditRetention        = 90 * 24 * time.Hour
)

var (
	ErrCollabDesktopForbidden            = errors.New("协作桌面权限未开启")
	ErrCollabSharedDesktopForbidden      = errors.New("共享桌面模式不支持对外开放观看/接管，请切换为独立桌面")
	ErrCollabNoDesktop                   = errors.New("该协作机器人未配置桌面环境")
	ErrCollabHostTakeoverConfirmRequired = errors.New("宿主机桌面开启接管前必须完成风险确认")
	ErrCollabTakeoverBusy                = errors.New("当前桌面正在被占用，暂不可接管")
)

// CollabDesktopGrantInput is one per-bot desktop grant update request.
type CollabDesktopGrantInput struct {
	BotID           string `json:"bot_id"`
	AccessLevel     string `json:"access_level"`
	ConfirmHostRisk bool   `json:"confirm_host_risk,omitempty"`
}

// ActiveDesktopTakeover is the in-memory single-writer takeover lease for one
// (tenant_id, guest_bot_id). Restarting Hub clears all leases fail-safe.
type ActiveDesktopTakeover struct {
	TenantID      string    `json:"tenant_id"`
	CollabID      string    `json:"collab_id"`
	GuestBotID    string    `json:"guest_bot_id"`
	OwnerUserID   string    `json:"owner_user_id"`
	ViewerUserID  string    `json:"viewer_user_id"`
	ViewerContact string    `json:"viewer_contact"`
	DesktopKind   string    `json:"desktop_kind"`
	StartedAt     time.Time `json:"started_at"`
	LastHeartbeat time.Time `json:"last_heartbeat"`
}

// ActiveCollabDesktopViewer is one live collaborator viewing or taking over a
// bot's desktop, surfaced in GET /api/v1/bots/{id}/desktop for the owner's
// real-time status bar without extra polling.
type ActiveCollabDesktopViewer struct {
	ViewerContact string `json:"viewer_contact"`
	ViewerUserID  string `json:"viewer_user_id"`
	Mode          string `json:"mode"` // "takeover" | "view"
	CollabID      string `json:"collab_id"`
	Since         string `json:"since"`
}

// CollabDesktopViewResult is the structured peek response for desktop-view.
type CollabDesktopViewResult struct {
	Status           string `json:"status"` // "ready" | "sleeping" | "offline" | "busy" | "unsupported"
	DesktopKind      string `json:"desktop_kind"`
	AccessLevel      string `json:"access_level"`
	NoVNCURL         string `json:"novnc_url,omitempty"`
	CanTakeover      bool   `json:"can_takeover"`
	TakeoverHolder   string `json:"takeover_holder,omitempty"`
	TakeoverHolderMe bool   `json:"takeover_holder_me,omitempty"`
	Reason           string `json:"reason,omitempty"`
}

// CollabDesktopTakeoverResult is returned by desktop-takeover.
type CollabDesktopTakeoverResult struct {
	OK             bool   `json:"ok"`
	Action         string `json:"action"`
	DesktopKind    string `json:"desktop_kind"`
	NoVNCURL       string `json:"novnc_url,omitempty"`
	LeaseExpiresAt string `json:"lease_expires_at,omitempty"`
	LeaseMaxUntil  string `json:"lease_max_until,omitempty"`
	Active         bool   `json:"active"`
}

// CollabDesktopEvent is emitted to OnCollabDesktopEvent for real-time owner
// WebSocket notifications via botCollabNotifier.
type CollabDesktopEvent struct {
	TenantID      string
	CollabID      string
	GuestBotID    string
	BotName       string
	OwnerUserID   string
	ViewerUserID  string
	ViewerContact string
	Action        string
	Reason        string
}

func validCollabDesktopAccessLevel(level string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "", CollabDesktopAccessNone:
		return CollabDesktopAccessNone, true
	case CollabDesktopAccessView:
		return CollabDesktopAccessView, true
	case CollabDesktopAccessTakeover:
		return CollabDesktopAccessTakeover, true
	default:
		return "", false
	}
}

func collabDesktopKindOf(bot Bot) string {
	dt := strings.ToLower(strings.TrimSpace(bot.DesktopType))
	switch dt {
	case "android_phone", "android_tablet", "android":
		return CollabDesktopKindAndroid
	case "host", "host_gui", "gui", "windows", "macos", "darwin":
		return CollabDesktopKindHostGUI
	}
	if strings.HasSuffix(strings.ToLower(strings.TrimSpace(bot.ComputerNodeID)), ":gui") {
		return CollabDesktopKindHostGUI
	}
	return CollabDesktopKindLinuxIsolated
}

func collabTakeoverKey(tenantID, guestBotID string) string {
	return store.NormalizeTenantID(tenantID) + "|" + strings.TrimSpace(guestBotID)
}

func (s *Service) collabDesktopRepo() store.CollabDesktopRepository {
	if s == nil {
		return nil
	}
	if s.CollabDesktopRepo != nil {
		return s.CollabDesktopRepo
	}
	if p, ok := s.System.(store.CollabDesktopRepositoryProvider); ok && p != nil {
		if repo := p.CollabDesktopRepository(); repo != nil {
			return repo
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.collabDesktopMemRepo == nil {
		s.collabDesktopMemRepo = newMemCollabDesktopRepo()
	}
	return s.collabDesktopMemRepo
}

func (s *Service) startCollabDesktopSweeper() {
	if s == nil {
		return
	}
	s.collabDesktopSweep.Do(func() {
		go func() {
			ticker := time.NewTicker(collabTakeoverSweepInterval)
			defer ticker.Stop()
			var lastPrune time.Time
			for range ticker.C {
				s.sweepExpiredCollabTakeovers(context.Background())
				now := s.now()
				if lastPrune.IsZero() || now.Sub(lastPrune) >= 6*time.Hour {
					lastPrune = now
					if repo := s.collabDesktopRepo(); repo != nil {
						_, _ = repo.PruneAuditBefore(context.Background(), now.Add(-collabAuditRetention).Unix(), 500)
					}
				}
			}
		}()
	})
}

// sweepExpiredCollabTakeovers terminates any takeover lease past its 15m idle
// heartbeat timeout or 60m hard cap, closes T_ctrl connections, hands the
// desktop back to the bot, and logs takeover_timeout audit.
func (s *Service) sweepExpiredCollabTakeovers(ctx context.Context) {
	now := s.now()
	var expired []*ActiveDesktopTakeover
	s.mu.Lock()
	for key, lease := range s.collabTakeovers {
		if lease == nil {
			delete(s.collabTakeovers, key)
			continue
		}
		if now.Sub(lease.LastHeartbeat) >= collabTakeoverIdleTimeout || now.Sub(lease.StartedAt) >= collabTakeoverMaxDuration {
			expired = append(expired, lease)
			delete(s.collabTakeovers, key)
			s.revokeCollabHandoffsLocked(lease.TenantID, lease.CollabID, lease.GuestBotID, true)
		}
	}
	s.mu.Unlock()

	for _, lease := range expired {
		s.releaseUpstreamTakeoverBestEffort(ctx, lease.TenantID, lease.OwnerUserID, lease.GuestBotID)
		s.appendCollabDesktopAudit(ctx, store.CollabDesktopAuditRow{
			TenantID:     lease.TenantID,
			CollabID:     lease.CollabID,
			GuestBotID:   lease.GuestBotID,
			OwnerUserID:  lease.OwnerUserID,
			ViewerUserID: lease.ViewerUserID,
			Action:       "takeover_timeout",
			DesktopKind:  lease.DesktopKind,
			Result:       "ok",
			Reason:       "lease expired",
			CreatedAt:    now.Unix(),
		})
	}
}

func (s *Service) appendCollabDesktopAudit(ctx context.Context, row store.CollabDesktopAuditRow) {
	repo := s.collabDesktopRepo()
	if repo == nil {
		return
	}
	if row.CreatedAt <= 0 {
		row.CreatedAt = s.now().Unix()
	}
	_ = repo.AppendAudit(ctx, row)
}

func (s *Service) emitCollabDesktopEvent(ctx context.Context, ev CollabDesktopEvent) {
	if s == nil || s.OnCollabDesktopEvent == nil {
		return
	}
	s.OnCollabDesktopEvent(ctx, ev)
}

func (s *Service) releaseUpstreamTakeoverBestEffort(ctx context.Context, tenantID, ownerUserID, botID string) {
	if s == nil || strings.TrimSpace(ownerUserID) == "" || strings.TrimSpace(botID) == "" {
		return
	}
	bot, ok := s.findOwnedBot(ctx, tenantID, ownerUserID, botID)
	if !ok {
		return
	}
	if collabDesktopKindOf(bot) == CollabDesktopKindAndroid {
		return
	}
	dUser := desktopUserForBot(ownerUserID, bot)
	if err := s.endDesktopTakeover(ctx, tenantID, dUser, bot); err != nil && !desktopbot.IsBotScreenClosed(err) {
		// Best effort: do not block lease cleanup on transient upstream errors.
		_ = err
	}
}

// SetCollabBotDesktopGrant configures per-(collab_id, guest_bot_id) desktop
// view/takeover access. Only the invitee (bot owner) may call it, and only
// isolated desktop bots are eligible (strict botIsolated allowlist).
func (s *Service) SetCollabBotDesktopGrant(ctx context.Context, tenantID, ownerUserID, inviteID, botID, accessLevel string, confirmHostRisk bool) error {
	if s == nil {
		return ErrSettingsUnavailable
	}
	ownerUserID = strings.TrimSpace(ownerUserID)
	inviteID = strings.TrimSpace(inviteID)
	botID = strings.TrimSpace(botID)
	level, ok := validCollabDesktopAccessLevel(accessLevel)
	if !ok || ownerUserID == "" || inviteID == "" || botID == "" {
		return ErrInvalidInput
	}
	s.mu.Lock()
	rec, err := s.loadForUser(ctx, tenantID, ownerUserID)
	s.mu.Unlock()
	if err != nil {
		return err
	}
	inv := findCollabInvite(rec, inviteID)
	if inv == nil || inv.Status != CollabAccepted || inv.ToUserID != ownerUserID {
		return ErrNotFound
	}
	if !collabHasBot(inv, botID) {
		return ErrNoSuchBot
	}
	bot, found := ownedBot(rec, ownerUserID, botID)
	if !found {
		return ErrNoSuchBot
	}
	kind := collabDesktopKindOf(bot)
	if level != CollabDesktopAccessNone {
		if botNone(bot) {
			return ErrCollabNoDesktop
		}
		if !botIsolated(bot) {
			return ErrCollabSharedDesktopForbidden
		}
		if kind == CollabDesktopKindHostGUI && level == CollabDesktopAccessTakeover && !confirmHostRisk {
			return ErrCollabHostTakeoverConfirmRequired
		}
	}
	repo := s.collabDesktopRepo()
	if repo == nil {
		return ErrSettingsUnavailable
	}
	now := s.now()
	if err := repo.UpsertGrant(ctx, store.CollabDesktopGrantRow{
		TenantID:    tenantID,
		CollabID:    inv.ID,
		GuestBotID:  botID,
		OwnerUserID: ownerUserID,
		AccessLevel: level,
		UpdatedAt:   now.Unix(),
	}); err != nil {
		return err
	}
	switch level {
	case CollabDesktopAccessNone:
		s.RevokeCollabDesktopAccess(ctx, tenantID, inv.ID, botID, "permission_revoked", false)
	case CollabDesktopAccessView:
		s.RevokeCollabDesktopAccess(ctx, tenantID, inv.ID, botID, "permission_downgraded_to_view", true)
	}
	return nil
}

// GetCollabDesktopView peeks a shared bot's live desktop without waking a
// sleeping container, returning a Fail-Closed read-only ticket T_view.
func (s *Service) GetCollabDesktopView(ctx context.Context, tenantID, viewerUserID, inviteID, botID string) (CollabDesktopViewResult, error) {
	if s == nil {
		return CollabDesktopViewResult{}, ErrSettingsUnavailable
	}
	viewerUserID = strings.TrimSpace(viewerUserID)
	inviteID = strings.TrimSpace(inviteID)
	botID = strings.TrimSpace(botID)
	if viewerUserID == "" || inviteID == "" || botID == "" {
		return CollabDesktopViewResult{}, ErrInvalidInput
	}
	s.mu.Lock()
	rec, err := s.loadForUser(ctx, tenantID, viewerUserID)
	s.mu.Unlock()
	if err != nil {
		return CollabDesktopViewResult{}, err
	}
	inv := findCollabInvite(rec, inviteID)
	if inv == nil || inv.Status != CollabAccepted || inv.FromUserID != viewerUserID {
		return CollabDesktopViewResult{}, ErrNotFound
	}
	if !collabHasBot(inv, botID) {
		return CollabDesktopViewResult{}, ErrNoSuchBot
	}
	bot, found := collabBotRecord(rec, botID)
	if !found || bot.OwnerUserID != inv.ToUserID {
		return CollabDesktopViewResult{}, ErrNoSuchBot
	}
	kind := collabDesktopKindOf(bot)
	repo := s.collabDesktopRepo()
	if repo == nil {
		return CollabDesktopViewResult{}, ErrSettingsUnavailable
	}
	grant, hasGrant, err := repo.GetGrant(ctx, tenantID, inv.ID, botID)
	if err != nil {
		return CollabDesktopViewResult{}, err
	}
	if !hasGrant || (grant.AccessLevel != CollabDesktopAccessView && grant.AccessLevel != CollabDesktopAccessTakeover) {
		s.appendCollabDesktopAudit(ctx, store.CollabDesktopAuditRow{
			TenantID:     tenantID,
			CollabID:     inv.ID,
			GuestBotID:   botID,
			OwnerUserID:  inv.ToUserID,
			ViewerUserID: viewerUserID,
			Action:       "view_start",
			DesktopKind:  kind,
			Result:       "denied",
			Reason:       "not_granted",
		})
		return CollabDesktopViewResult{}, ErrCollabDesktopForbidden
	}
	if botNone(bot) {
		return CollabDesktopViewResult{
			Status:      "unsupported",
			DesktopKind: kind,
			AccessLevel: grant.AccessLevel,
			Reason:      ErrCollabNoDesktop.Error(),
		}, nil
	}
	if !botIsolated(bot) {
		return CollabDesktopViewResult{}, ErrCollabSharedDesktopForbidden
	}

	dUser := desktopUserForBot(inv.ToUserID, bot)
	raw := s.peekDesktopView(ctx, tenantID, dUser)

	s.mu.Lock()
	lease := s.collabTakeovers[collabTakeoverKey(tenantID, botID)]
	var holder string
	var holderMe bool
	if lease != nil {
		holder = lease.ViewerContact
		if holder == "" {
			holder = lease.ViewerUserID
		}
		holderMe = lease.CollabID == inv.ID && lease.ViewerUserID == viewerUserID
	}
	s.mu.Unlock()

	canTakeover := grant.AccessLevel == CollabDesktopAccessTakeover
	if raw == "" {
		st := "sleeping"
		reason := "该协作 Bot 的桌面当前处于休眠状态，待有任务执行或主人唤醒后自动显示"
		if kind == CollabDesktopKindHostGUI {
			st = "offline"
			reason = "对方宿主机桌面当前不在线或未被该 Bot 占用"
		}
		return CollabDesktopViewResult{
			Status:           st,
			DesktopKind:      kind,
			AccessLevel:      grant.AccessLevel,
			CanTakeover:      canTakeover,
			TakeoverHolder:   holder,
			TakeoverHolderMe: holderMe,
			Reason:           reason,
		}, nil
	}
	viewerContact := strings.TrimSpace(inv.FromContact)
	if viewerContact == "" {
		viewerContact = viewerUserID
	}
	gatedURL, _, mintedNew := s.gateCollabDesktopHandoff(
		raw,
		dUser,
		store.NormalizeTenantID(tenantID),
		inv.ID,
		botID,
		viewerUserID,
		viewerContact,
		true, // T_view is always read-only
		collabViewTokenTTL,
		collabViewTokenTTL,
	)
	if gatedURL == "" {
		return CollabDesktopViewResult{
			Status:      "offline",
			DesktopKind: kind,
			AccessLevel: grant.AccessLevel,
			CanTakeover: canTakeover,
			Reason:      "桌面画面地址当前不可达",
		}, nil
	}
	if mintedNew {
		s.appendCollabDesktopAudit(ctx, store.CollabDesktopAuditRow{
			TenantID:     tenantID,
			CollabID:     inv.ID,
			GuestBotID:   botID,
			OwnerUserID:  inv.ToUserID,
			ViewerUserID: viewerUserID,
			Action:       "view_start",
			DesktopKind:  kind,
			Result:       "ok",
		})
	}
	return CollabDesktopViewResult{
		Status:           "ready",
		DesktopKind:      kind,
		AccessLevel:      grant.AccessLevel,
		NoVNCURL:         gatedURL,
		CanTakeover:      canTakeover,
		TakeoverHolder:   holder,
		TakeoverHolderMe: holderMe,
	}, nil
}

// CollabDesktopTakeover manages begin / heartbeat / end of a collaborator's
// single-writer takeover lease.
func (s *Service) CollabDesktopTakeover(ctx context.Context, tenantID, viewerUserID, viewerContact, inviteID, botID, action string) (CollabDesktopTakeoverResult, error) {
	if s == nil {
		return CollabDesktopTakeoverResult{}, ErrSettingsUnavailable
	}
	viewerUserID = strings.TrimSpace(viewerUserID)
	viewerContact = strings.TrimSpace(viewerContact)
	inviteID = strings.TrimSpace(inviteID)
	botID = strings.TrimSpace(botID)
	action = strings.ToLower(strings.TrimSpace(action))
	if viewerUserID == "" || inviteID == "" || botID == "" || (action != "begin" && action != "heartbeat" && action != "end") {
		return CollabDesktopTakeoverResult{}, ErrInvalidInput
	}
	s.mu.Lock()
	rec, err := s.loadForUser(ctx, tenantID, viewerUserID)
	s.mu.Unlock()
	if err != nil {
		return CollabDesktopTakeoverResult{}, err
	}
	inv := findCollabInvite(rec, inviteID)
	if inv == nil || inv.Status != CollabAccepted || inv.FromUserID != viewerUserID {
		return CollabDesktopTakeoverResult{}, ErrNotFound
	}
	if !collabHasBot(inv, botID) {
		return CollabDesktopTakeoverResult{}, ErrNoSuchBot
	}
	bot, found := collabBotRecord(rec, botID)
	if !found || bot.OwnerUserID != inv.ToUserID {
		return CollabDesktopTakeoverResult{}, ErrNoSuchBot
	}
	kind := collabDesktopKindOf(bot)
	if viewerContact == "" {
		viewerContact = strings.TrimSpace(inv.FromContact)
	}
	if viewerContact == "" {
		viewerContact = viewerUserID
	}
	key := collabTakeoverKey(tenantID, botID)
	now := s.now()

	if action == "end" {
		// Idempotent: always returns 200 OK even if already expired or preempted.
		var released *ActiveDesktopTakeover
		s.mu.Lock()
		if cur := s.collabTakeovers[key]; cur != nil && cur.CollabID == inv.ID && cur.ViewerUserID == viewerUserID {
			released = cur
			delete(s.collabTakeovers, key)
			s.revokeCollabHandoffsLocked(store.NormalizeTenantID(tenantID), inv.ID, botID, true)
		}
		s.mu.Unlock()
		if released != nil {
			s.releaseUpstreamTakeoverBestEffort(ctx, tenantID, inv.ToUserID, botID)
			s.appendCollabDesktopAudit(ctx, store.CollabDesktopAuditRow{
				TenantID:     tenantID,
				CollabID:     inv.ID,
				GuestBotID:   botID,
				OwnerUserID:  inv.ToUserID,
				ViewerUserID: viewerUserID,
				Action:       "takeover_end",
				DesktopKind:  kind,
				Result:       "ok",
			})
		}
		return CollabDesktopTakeoverResult{
			OK:          true,
			Action:      "end",
			DesktopKind: kind,
			Active:      false,
		}, nil
	}

	// begin & heartbeat require active takeover grant and isolated desktop.
	repo := s.collabDesktopRepo()
	if repo == nil {
		return CollabDesktopTakeoverResult{}, ErrSettingsUnavailable
	}
	grant, hasGrant, err := repo.GetGrant(ctx, tenantID, inv.ID, botID)
	if err != nil {
		return CollabDesktopTakeoverResult{}, err
	}
	if !hasGrant || grant.AccessLevel != CollabDesktopAccessTakeover {
		s.appendCollabDesktopAudit(ctx, store.CollabDesktopAuditRow{
			TenantID:     tenantID,
			CollabID:     inv.ID,
			GuestBotID:   botID,
			OwnerUserID:  inv.ToUserID,
			ViewerUserID: viewerUserID,
			Action:       "takeover_" + action,
			DesktopKind:  kind,
			Result:       "denied",
			Reason:       "not_granted",
		})
		return CollabDesktopTakeoverResult{}, ErrCollabDesktopForbidden
	}
	if botNone(bot) {
		return CollabDesktopTakeoverResult{}, ErrCollabNoDesktop
	}
	if !botIsolated(bot) {
		return CollabDesktopTakeoverResult{}, ErrCollabSharedDesktopForbidden
	}

	dUser := desktopUserForBot(inv.ToUserID, bot)

	if action == "heartbeat" {
		s.mu.Lock()
		cur := s.collabTakeovers[key]
		if cur == nil || cur.CollabID != inv.ID || cur.ViewerUserID != viewerUserID {
			s.mu.Unlock()
			return CollabDesktopTakeoverResult{}, ErrCollabTakeoverBusy
		}
		maxUntil := cur.StartedAt.Add(collabTakeoverMaxDuration)
		if !now.Before(maxUntil) {
			delete(s.collabTakeovers, key)
			s.revokeCollabHandoffsLocked(store.NormalizeTenantID(tenantID), inv.ID, botID, true)
			s.mu.Unlock()
			s.releaseUpstreamTakeoverBestEffort(ctx, tenantID, inv.ToUserID, botID)
			s.appendCollabDesktopAudit(ctx, store.CollabDesktopAuditRow{
				TenantID:     tenantID,
				CollabID:     inv.ID,
				GuestBotID:   botID,
				OwnerUserID:  inv.ToUserID,
				ViewerUserID: viewerUserID,
				Action:       "takeover_timeout",
				DesktopKind:  kind,
				Result:       "ok",
				Reason:       "max_duration_reached",
			})
			return CollabDesktopTakeoverResult{}, ErrCollabTakeoverBusy
		}
		cur.LastHeartbeat = now
		nextUntil := now.Add(collabTakeoverIdleTimeout)
		if nextUntil.After(maxUntil) {
			nextUntil = maxUntil
		}
		s.extendCollabControlHandoffLocked(store.NormalizeTenantID(tenantID), inv.ID, botID, viewerUserID, nextUntil)
		s.mu.Unlock()
		return CollabDesktopTakeoverResult{
			OK:             true,
			Action:         "heartbeat",
			DesktopKind:    kind,
			LeaseExpiresAt: nextUntil.UTC().Format(time.RFC3339),
			LeaseMaxUntil:  maxUntil.UTC().Format(time.RFC3339),
			Active:         true,
		}, nil
	}

	// action == "begin"
	s.startCollabDesktopSweeper()
	var isNewLease bool
	var startedAt time.Time
	s.mu.Lock()
	if s.collabTakeovers == nil {
		s.collabTakeovers = map[string]*ActiveDesktopTakeover{}
	}
	cur := s.collabTakeovers[key]
	if cur != nil {
		// Drop stale lease inline if already expired.
		if now.Sub(cur.LastHeartbeat) >= collabTakeoverIdleTimeout || now.Sub(cur.StartedAt) >= collabTakeoverMaxDuration {
			delete(s.collabTakeovers, key)
			s.revokeCollabHandoffsLocked(cur.TenantID, cur.CollabID, cur.GuestBotID, true)
			cur = nil
		}
	}
	if cur != nil {
		if cur.CollabID != inv.ID || cur.ViewerUserID != viewerUserID {
			holder := cur.ViewerContact
			s.mu.Unlock()
			return CollabDesktopTakeoverResult{}, fmt.Errorf("%w: 当前由 %s 接管中", ErrCollabTakeoverBusy, holder)
		}
		// Same holder: idempotent renew.
		cur.LastHeartbeat = now
		startedAt = cur.StartedAt
	} else {
		// Check if owner currently holds interactive desktop control.
		ownerViewKey := desktopViewKey(tenantID, dUser)
		if hold, ok := s.desktopControl[ownerViewKey]; ok && !hold.Until.IsZero() && now.Before(hold.Until) {
			s.mu.Unlock()
			return CollabDesktopTakeoverResult{}, fmt.Errorf("%w: Bot 主人正在操作桌面", ErrCollabTakeoverBusy)
		}
		startedAt = now
		s.collabTakeovers[key] = &ActiveDesktopTakeover{
			TenantID:      store.NormalizeTenantID(tenantID),
			CollabID:      inv.ID,
			GuestBotID:    botID,
			OwnerUserID:   inv.ToUserID,
			ViewerUserID:  viewerUserID,
			ViewerContact: viewerContact,
			DesktopKind:   kind,
			StartedAt:     now,
			LastHeartbeat: now,
		}
		isNewLease = true
	}
	s.mu.Unlock()

	// Notify upstream supervisor to pause bot mouse/keyboard input (without
	// calling NoteDesktopCtl so we never inject owner private-chat resumes).
	if kind != CollabDesktopKindAndroid {
		if ctl, ok := s.Desktop.(DesktopCtl); ok && ctl != nil {
			_, _ = ctl.Ctl(ctx, tenantID, dUser, map[string]any{"op": desktop.CtlTakeoverBegin})
		}
	}

	maxUntil := startedAt.Add(collabTakeoverMaxDuration)
	nextUntil := now.Add(collabTakeoverIdleTimeout)
	if nextUntil.After(maxUntil) {
		nextUntil = maxUntil
	}
	remainingMax := maxUntil.Sub(now)
	if remainingMax <= 0 {
		remainingMax = collabTakeoverIdleTimeout
	}
	remainingIdle := nextUntil.Sub(now)
	if remainingIdle <= 0 {
		remainingIdle = collabTakeoverIdleTimeout
	}

	var ctrlURL string
	if kind != CollabDesktopKindAndroid {
		if raw := s.peekDesktopView(ctx, tenantID, dUser); raw != "" {
			ctrlURL, _, _ = s.gateCollabDesktopHandoff(
				raw,
				dUser,
				store.NormalizeTenantID(tenantID),
				inv.ID,
				botID,
				viewerUserID,
				viewerContact,
				false, // T_ctrl
				remainingIdle,
				remainingMax,
			)
		}
	}

	if isNewLease {
		s.appendCollabDesktopAudit(ctx, store.CollabDesktopAuditRow{
			TenantID:     tenantID,
			CollabID:     inv.ID,
			GuestBotID:   botID,
			OwnerUserID:  inv.ToUserID,
			ViewerUserID: viewerUserID,
			Action:       "takeover_begin",
			DesktopKind:  kind,
			Result:       "ok",
		})
		s.emitCollabDesktopEvent(ctx, CollabDesktopEvent{
			TenantID:      tenantID,
			CollabID:      inv.ID,
			GuestBotID:    botID,
			BotName:       bot.Name,
			OwnerUserID:   inv.ToUserID,
			ViewerUserID:  viewerUserID,
			ViewerContact: viewerContact,
			Action:        "takeover_begin",
		})
	}

	return CollabDesktopTakeoverResult{
		OK:             true,
		Action:         "begin",
		DesktopKind:    kind,
		NoVNCURL:       ctrlURL,
		LeaseExpiresAt: nextUntil.UTC().Format(time.RFC3339),
		LeaseMaxUntil:  maxUntil.UTC().Format(time.RFC3339),
		Active:         true,
	}, nil
}

// DisconnectCollabDesktop disconnects all active desktop sessions (T_view + T_ctrl)
// and releases any takeover lease for one (collab_id, guest_bot_id). Either
// participant (owner or inviter) may call it.
func (s *Service) DisconnectCollabDesktop(ctx context.Context, tenantID, actorUserID, inviteID, botID string) error {
	if s == nil {
		return ErrSettingsUnavailable
	}
	actorUserID = strings.TrimSpace(actorUserID)
	inviteID = strings.TrimSpace(inviteID)
	botID = strings.TrimSpace(botID)
	if actorUserID == "" || inviteID == "" || botID == "" {
		return ErrInvalidInput
	}
	s.mu.Lock()
	rec, err := s.loadForUser(ctx, tenantID, actorUserID)
	s.mu.Unlock()
	if err != nil {
		return err
	}
	inv := findCollabInvite(rec, inviteID)
	if inv == nil || (inv.FromUserID != actorUserID && inv.ToUserID != actorUserID) {
		return ErrNotFound
	}
	action := "owner_disconnect"
	if actorUserID == inv.FromUserID {
		action = "takeover_end"
	}
	s.RevokeCollabDesktopAccess(ctx, tenantID, inv.ID, botID, action, false)
	if actorUserID == inv.ToUserID {
		botName := botID
		if b, ok := collabBotRecord(rec, botID); ok && b.Name != "" {
			botName = b.Name
		}
		s.emitCollabDesktopEvent(ctx, CollabDesktopEvent{
			TenantID:      tenantID,
			CollabID:      inv.ID,
			GuestBotID:    botID,
			BotName:       botName,
			OwnerUserID:   inv.ToUserID,
			ViewerUserID:  inv.FromUserID,
			ViewerContact: inv.FromContact,
			Action:        "owner_disconnect",
		})
	}
	return nil
}

// OwnerDisconnectAllCollabDesktops is the owner's one-click disconnect endpoint
// (POST /api/v1/bots/{id}/desktop/collab-disconnect). When collabID is empty,
// every active collaborator viewing or taking over botID is disconnected.
func (s *Service) OwnerDisconnectAllCollabDesktops(ctx context.Context, tenantID, ownerUserID, botID, collabID string) error {
	if s == nil {
		return ErrSettingsUnavailable
	}
	ownerUserID = strings.TrimSpace(ownerUserID)
	botID = strings.TrimSpace(botID)
	collabID = strings.TrimSpace(collabID)
	if ownerUserID == "" || botID == "" {
		return ErrInvalidInput
	}
	bot, ok := s.findOwnedBot(ctx, tenantID, ownerUserID, botID)
	if !ok {
		return ErrNotFound
	}
	s.RevokeCollabDesktopAccess(ctx, tenantID, collabID, botID, "owner_disconnect", false)
	s.emitCollabDesktopEvent(ctx, CollabDesktopEvent{
		TenantID:    tenantID,
		CollabID:    collabID,
		GuestBotID:  botID,
		BotName:     bot.Name,
		OwnerUserID: ownerUserID,
		Action:      "owner_disconnect",
	})
	return nil
}

// PreemptCollabDesktopTakeover immediately preempts any collaborator holding
// takeover on botID when the owner takes control (desktop/control or
// desktop/input). Only T_ctrl is closed; T_view remains intact if still granted.
func (s *Service) PreemptCollabDesktopTakeover(ctx context.Context, tenantID, botID, ownerUserID string) bool {
	if s == nil || strings.TrimSpace(botID) == "" {
		return false
	}
	key := collabTakeoverKey(tenantID, botID)
	s.mu.Lock()
	lease := s.collabTakeovers[key]
	if lease == nil {
		s.mu.Unlock()
		return false
	}
	delete(s.collabTakeovers, key)
	s.revokeCollabHandoffsLocked(lease.TenantID, lease.CollabID, lease.GuestBotID, true)
	s.mu.Unlock()

	s.appendCollabDesktopAudit(ctx, store.CollabDesktopAuditRow{
		TenantID:     tenantID,
		CollabID:     lease.CollabID,
		GuestBotID:   lease.GuestBotID,
		OwnerUserID:  ownerUserID,
		ViewerUserID: lease.ViewerUserID,
		Action:       "owner_preempted",
		DesktopKind:  lease.DesktopKind,
		Result:       "ok",
		Reason:       "owner took control",
	})
	s.emitCollabDesktopEvent(ctx, CollabDesktopEvent{
		TenantID:      tenantID,
		CollabID:      lease.CollabID,
		GuestBotID:    lease.GuestBotID,
		OwnerUserID:   ownerUserID,
		ViewerUserID:  lease.ViewerUserID,
		ViewerContact: lease.ViewerContact,
		Action:        "owner_preempted",
	})
	return true
}

// RevokeCollabDesktopAccess is the unified revocation hook for all 6 lifecycle
// triggers: grant downgrade/off, bot unshared, collab deleted, desktop_mode
// switched out of isolated, bot deleted/force-deleted, and owner disconnect.
func (s *Service) RevokeCollabDesktopAccess(ctx context.Context, tenantID, collabID, guestBotID, reason string, controlOnly bool) {
	if s == nil {
		return
	}
	collabID = strings.TrimSpace(collabID)
	guestBotID = strings.TrimSpace(guestBotID)
	var released []*ActiveDesktopTakeover

	s.mu.Lock()
	s.revokeCollabHandoffsLocked(store.NormalizeTenantID(tenantID), collabID, guestBotID, controlOnly)
	for key, lease := range s.collabTakeovers {
		if lease == nil {
			delete(s.collabTakeovers, key)
			continue
		}
		if store.NormalizeTenantID(lease.TenantID) != store.NormalizeTenantID(tenantID) {
			continue
		}
		if collabID != "" && lease.CollabID != collabID {
			continue
		}
		if guestBotID != "" && lease.GuestBotID != guestBotID {
			continue
		}
		released = append(released, lease)
		delete(s.collabTakeovers, key)
	}
	s.mu.Unlock()

	for _, lease := range released {
		s.releaseUpstreamTakeoverBestEffort(ctx, lease.TenantID, lease.OwnerUserID, lease.GuestBotID)
		action := "permission_revoked"
		if reason == "owner_disconnect" || reason == "takeover_end" {
			action = reason
		}
		s.appendCollabDesktopAudit(ctx, store.CollabDesktopAuditRow{
			TenantID:     lease.TenantID,
			CollabID:     lease.CollabID,
			GuestBotID:   lease.GuestBotID,
			OwnerUserID:  lease.OwnerUserID,
			ViewerUserID: lease.ViewerUserID,
			Action:       action,
			DesktopKind:  lease.DesktopKind,
			Result:       "ok",
			Reason:       reason,
		})
	}
}

// ClearCollabDesktopGrantsForBot deletes persisted grants and revokes all
// live connections for a bot (used when deleting a bot or switching its
// desktop_mode from isolated to shared/none).
func (s *Service) ClearCollabDesktopGrantsForBot(ctx context.Context, tenantID, guestBotID, reason string) {
	if s == nil || strings.TrimSpace(guestBotID) == "" {
		return
	}
	if repo := s.collabDesktopRepo(); repo != nil {
		_ = repo.DeleteGrantsByBot(ctx, tenantID, guestBotID)
	}
	s.RevokeCollabDesktopAccess(ctx, tenantID, "", guestBotID, reason, false)
}

// ClearCollabDesktopGrantsForCollab deletes persisted grants and revokes all
// live connections for a deleted collaboration.
func (s *Service) ClearCollabDesktopGrantsForCollab(ctx context.Context, tenantID, collabID, reason string) {
	if s == nil || strings.TrimSpace(collabID) == "" {
		return
	}
	if repo := s.collabDesktopRepo(); repo != nil {
		_ = repo.DeleteGrantsByCollab(ctx, tenantID, collabID)
	}
	s.RevokeCollabDesktopAccess(ctx, tenantID, collabID, "", reason, false)
}

// ClearCollabDesktopGrantForBotInCollab deletes persisted grant and revokes
// connections when one bot is removed from SharedBotIDs.
func (s *Service) ClearCollabDesktopGrantForBotInCollab(ctx context.Context, tenantID, collabID, guestBotID, reason string) {
	if s == nil || strings.TrimSpace(collabID) == "" || strings.TrimSpace(guestBotID) == "" {
		return
	}
	if repo := s.collabDesktopRepo(); repo != nil {
		_ = repo.DeleteGrant(ctx, tenantID, collabID, guestBotID)
	}
	s.RevokeCollabDesktopAccess(ctx, tenantID, collabID, guestBotID, reason, false)
}

// ActiveCollabDesktopViewers returns all currently active collaborators
// viewing or taking over botID, sorted with takeover holder first.
func (s *Service) ActiveCollabDesktopViewers(tenantID, botID string) []ActiveCollabDesktopViewer {
	if s == nil || strings.TrimSpace(botID) == "" {
		return nil
	}
	now := s.now()
	botID = strings.TrimSpace(botID)
	key := collabTakeoverKey(tenantID, botID)

	byCollab := map[string]ActiveCollabDesktopViewer{}
	s.mu.Lock()
	if lease := s.collabTakeovers[key]; lease != nil &&
		now.Sub(lease.LastHeartbeat) < collabTakeoverIdleTimeout &&
		now.Sub(lease.StartedAt) < collabTakeoverMaxDuration {
		contact := lease.ViewerContact
		if contact == "" {
			contact = lease.ViewerUserID
		}
		byCollab[lease.CollabID] = ActiveCollabDesktopViewer{
			ViewerContact: contact,
			ViewerUserID:  lease.ViewerUserID,
			Mode:          "takeover",
			CollabID:      lease.CollabID,
			Since:         lease.StartedAt.UTC().Format(time.RFC3339),
		}
	}
	normTenant := store.NormalizeTenantID(tenantID)
	for _, view := range s.handoff {
		if view.collabID == "" || view.guestBotID != botID {
			continue
		}
		if view.tenantID != "" && view.tenantID != normTenant {
			continue
		}
		if !now.Before(view.until) || (view.tracker != nil && view.tracker.IsClosed()) {
			continue
		}
		if existing, ok := byCollab[view.collabID]; ok && existing.Mode == "takeover" {
			continue
		}
		mode := "view"
		if !view.readOnly {
			mode = "takeover"
		}
		since := view.issuedAt
		if since.IsZero() {
			since = now
		}
		contact := strings.TrimSpace(view.viewerContact)
		if contact == "" {
			contact = view.viewerUserID
		}
		byCollab[view.collabID] = ActiveCollabDesktopViewer{
			ViewerContact: contact,
			ViewerUserID:  view.viewerUserID,
			Mode:          mode,
			CollabID:      view.collabID,
			Since:         since.UTC().Format(time.RFC3339),
		}
	}
	s.mu.Unlock()

	if len(byCollab) == 0 {
		return nil
	}
	out := make([]ActiveCollabDesktopViewer, 0, len(byCollab))
	for _, v := range byCollab {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Mode != out[j].Mode {
			return out[i].Mode == "takeover"
		}
		return out[i].Since < out[j].Since
	})
	return out
}

// ValidateCollabAndroidAccess verifies collaborator permission for Android
// desktop-frame (read-only) and desktop-input (takeover + active lease).
// On desktop-input it also refreshes the takeover lease heartbeat.
func (s *Service) ValidateCollabAndroidAccess(ctx context.Context, tenantID, viewerUserID, inviteID, botID string, requireTakeover bool) (ownerUserID, desktopUser string, err error) {
	if s == nil {
		return "", "", ErrSettingsUnavailable
	}
	viewerUserID = strings.TrimSpace(viewerUserID)
	inviteID = strings.TrimSpace(inviteID)
	botID = strings.TrimSpace(botID)
	if viewerUserID == "" || inviteID == "" || botID == "" {
		return "", "", ErrInvalidInput
	}
	s.mu.Lock()
	rec, err := s.loadForUser(ctx, tenantID, viewerUserID)
	s.mu.Unlock()
	if err != nil {
		return "", "", err
	}
	inv := findCollabInvite(rec, inviteID)
	if inv == nil || inv.Status != CollabAccepted || inv.FromUserID != viewerUserID {
		return "", "", ErrNotFound
	}
	if !collabHasBot(inv, botID) {
		return "", "", ErrNoSuchBot
	}
	bot, found := collabBotRecord(rec, botID)
	if !found || bot.OwnerUserID != inv.ToUserID {
		return "", "", ErrNoSuchBot
	}
	if !botIsolated(bot) {
		if botNone(bot) {
			return "", "", ErrCollabNoDesktop
		}
		return "", "", ErrCollabSharedDesktopForbidden
	}
	repo := s.collabDesktopRepo()
	if repo == nil {
		return "", "", ErrSettingsUnavailable
	}
	grant, hasGrant, err := repo.GetGrant(ctx, tenantID, inv.ID, botID)
	if err != nil {
		return "", "", err
	}
	if requireTakeover {
		if !hasGrant || grant.AccessLevel != CollabDesktopAccessTakeover {
			return "", "", ErrCollabDesktopForbidden
		}
		now := s.now()
		key := collabTakeoverKey(tenantID, botID)
		s.mu.Lock()
		cur := s.collabTakeovers[key]
		if cur == nil || cur.CollabID != inv.ID || cur.ViewerUserID != viewerUserID ||
			now.Sub(cur.LastHeartbeat) >= collabTakeoverIdleTimeout ||
			now.Sub(cur.StartedAt) >= collabTakeoverMaxDuration {
			s.mu.Unlock()
			return "", "", ErrCollabTakeoverBusy
		}
		cur.LastHeartbeat = now
		s.mu.Unlock()
	} else {
		if !hasGrant || (grant.AccessLevel != CollabDesktopAccessView && grant.AccessLevel != CollabDesktopAccessTakeover) {
			return "", "", ErrCollabDesktopForbidden
		}
	}
	return inv.ToUserID, desktopUserForBot(inv.ToUserID, bot), nil
}

// ListCollabDesktopAudit returns append-only desktop access audit records for
// one accepted collaboration (owner-only).
func (s *Service) ListCollabDesktopAudit(ctx context.Context, tenantID, ownerUserID, inviteID, botID string, limit int) ([]store.CollabDesktopAuditRow, error) {
	if s == nil {
		return nil, ErrSettingsUnavailable
	}
	ownerUserID = strings.TrimSpace(ownerUserID)
	inviteID = strings.TrimSpace(inviteID)
	botID = strings.TrimSpace(botID)
	if ownerUserID == "" || inviteID == "" {
		return nil, ErrInvalidInput
	}
	s.mu.Lock()
	rec, err := s.loadForUser(ctx, tenantID, ownerUserID)
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	inv := findCollabInvite(rec, inviteID)
	if inv == nil || inv.ToUserID != ownerUserID {
		return nil, ErrNotFound
	}
	if botID != "" && !collabHasBot(inv, botID) {
		return nil, ErrNoSuchBot
	}
	repo := s.collabDesktopRepo()
	if repo == nil {
		return nil, ErrSettingsUnavailable
	}
	return repo.ListAudit(ctx, tenantID, inv.ID, botID, limit)
}

// memCollabDesktopRepo is a thread-safe in-memory fallback used only in unit
// tests whose SystemSettingsRepository does not expose SQLite.
type memCollabDesktopRepo struct {
	mu     sync.Mutex
	grants map[string]store.CollabDesktopGrantRow
	audits []store.CollabDesktopAuditRow
	nextID int64
}

func newMemCollabDesktopRepo() *memCollabDesktopRepo {
	return &memCollabDesktopRepo{grants: map[string]store.CollabDesktopGrantRow{}}
}

func memGrantKey(tenantID, collabID, botID string) string {
	return store.NormalizeTenantID(tenantID) + "|" + strings.TrimSpace(collabID) + "|" + strings.TrimSpace(botID)
}

func (m *memCollabDesktopRepo) UpsertGrant(_ context.Context, row store.CollabDesktopGrantRow) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := memGrantKey(row.TenantID, row.CollabID, row.GuestBotID)
	if row.AccessLevel == "" || row.AccessLevel == store.CollabDesktopAccessNone {
		delete(m.grants, k)
		return nil
	}
	row.TenantID = store.NormalizeTenantID(row.TenantID)
	m.grants[k] = row
	return nil
}

func (m *memCollabDesktopRepo) DeleteGrant(_ context.Context, tenantID, collabID, guestBotID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.grants, memGrantKey(tenantID, collabID, guestBotID))
	return nil
}

func (m *memCollabDesktopRepo) DeleteGrantsByCollab(_ context.Context, tenantID, collabID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := store.NormalizeTenantID(tenantID)
	for k, v := range m.grants {
		if v.TenantID == t && v.CollabID == collabID {
			delete(m.grants, k)
		}
	}
	return nil
}

func (m *memCollabDesktopRepo) DeleteGrantsByBot(_ context.Context, tenantID, guestBotID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := store.NormalizeTenantID(tenantID)
	for k, v := range m.grants {
		if v.TenantID == t && v.GuestBotID == guestBotID {
			delete(m.grants, k)
		}
	}
	return nil
}

func (m *memCollabDesktopRepo) GetGrant(_ context.Context, tenantID, collabID, guestBotID string) (store.CollabDesktopGrantRow, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.grants[memGrantKey(tenantID, collabID, guestBotID)]
	return v, ok, nil
}

func (m *memCollabDesktopRepo) ListGrantsByCollabs(_ context.Context, tenantID string, collabIDs []string) ([]store.CollabDesktopGrantRow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := store.NormalizeTenantID(tenantID)
	set := make(map[string]struct{}, len(collabIDs))
	for _, id := range collabIDs {
		set[id] = struct{}{}
	}
	var out []store.CollabDesktopGrantRow
	for _, v := range m.grants {
		if v.TenantID == t {
			if _, ok := set[v.CollabID]; ok {
				out = append(out, v)
			}
		}
	}
	return out, nil
}

func (m *memCollabDesktopRepo) ListGrantsByBot(_ context.Context, tenantID, guestBotID string) ([]store.CollabDesktopGrantRow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := store.NormalizeTenantID(tenantID)
	var out []store.CollabDesktopGrantRow
	for _, v := range m.grants {
		if v.TenantID == t && v.GuestBotID == guestBotID {
			out = append(out, v)
		}
	}
	return out, nil
}

func (m *memCollabDesktopRepo) AppendAudit(_ context.Context, row store.CollabDesktopAuditRow) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextID++
	row.ID = m.nextID
	row.TenantID = store.NormalizeTenantID(row.TenantID)
	m.audits = append(m.audits, row)
	return nil
}

func (m *memCollabDesktopRepo) ListAudit(_ context.Context, tenantID, collabID, guestBotID string, limit int) ([]store.CollabDesktopAuditRow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	t := store.NormalizeTenantID(tenantID)
	var out []store.CollabDesktopAuditRow
	for i := len(m.audits) - 1; i >= 0 && len(out) < limit; i-- {
		a := m.audits[i]
		if a.TenantID != t || a.CollabID != collabID {
			continue
		}
		if guestBotID != "" && a.GuestBotID != guestBotID {
			continue
		}
		out = append(out, a)
	}
	return out, nil
}

func (m *memCollabDesktopRepo) PruneAuditBefore(_ context.Context, cutoffUnix int64, batchLimit int) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var kept []store.CollabDesktopAuditRow
	var pruned int64
	for _, a := range m.audits {
		if a.CreatedAt < cutoffUnix && (batchLimit <= 0 || pruned < int64(batchLimit)) {
			pruned++
			continue
		}
		kept = append(kept, a)
	}
	m.audits = kept
	return pruned, nil
}
