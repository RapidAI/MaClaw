package botmgmt

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/botmailbox"
	"github.com/RapidAI/CodeClaw/corelib/mailbox"
)

// OwnerMailboxView is the team-wide mailbox permission list. It contains no
// secret material; secrets cross only inside GrantOwnerMailbox's SyncRequest
// on their way to MaClawSrv.
func (s *Service) OwnerMailboxView(ctx context.Context, tenantID, ownerUserID string) (botmailbox.View, error) {
	if s == nil || s.System == nil {
		return botmailbox.View{}, ErrSettingsUnavailable
	}
	ownerUserID = strings.TrimSpace(ownerUserID)
	if ownerUserID == "" {
		return botmailbox.View{}, fmt.Errorf("%w: user is required", ErrInvalidInput)
	}
	rec, err := s.loadForUser(ctx, tenantID, ownerUserID)
	if err != nil {
		return botmailbox.View{}, err
	}
	grants := rec.OwnerMailboxGrants[ownerUserID]
	items := make([]botmailbox.Grant, 0, len(grants))
	for _, grant := range grants {
		items = append(items, grant)
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Name == items[j].Name {
			return items[i].ID < items[j].ID
		}
		return items[i].Name < items[j].Name
	})
	return botmailbox.View{Items: items}, nil
}

// GrantOwnerMailbox stores the team-wide permission and immediately relays
// the account plus its secrets to the owner's cloud MaClawSrv. The Hub keeps
// only the redacted grant row. A push failure is returned as Warning so the
// person can repair the synchronization without granting the mailbox again.
func (s *Service) GrantOwnerMailbox(ctx context.Context, tenantID, ownerUserID string, sync botmailbox.SyncRequest) (botmailbox.View, error) {
	view, superseded, err := s.grantOwnerMailbox(ctx, tenantID, ownerUserID, sync)
	if err != nil {
		return botmailbox.View{}, err
	}
	// Push first so newer MaClawSrv instances atomically replace superseded
	// same-name+same-address accounts without any zero-mailbox window. Only if
	// push fails (e.g. older MaClawSrv rejecting duplicate_name) delete the
	// superseded IDs and retry once.
	if pushErr := s.pushOwnerMailboxGrant(ctx, tenantID, ownerUserID, sync); pushErr != nil {
		if len(superseded) > 0 {
			for _, oldID := range superseded {
				_ = s.deleteOwnerMailboxOnSrv(ctx, tenantID, ownerUserID, oldID)
			}
			if retryErr := s.pushOwnerMailboxGrant(ctx, tenantID, ownerUserID, sync); retryErr != nil {
				view.Warning = retryErr.Error()
			}
		} else {
			view.Warning = pushErr.Error()
		}
	}
	return view, nil
}

func (s *Service) grantOwnerMailbox(ctx context.Context, tenantID, ownerUserID string, sync botmailbox.SyncRequest) (botmailbox.View, []string, error) {
	if s == nil || s.System == nil {
		return botmailbox.View{}, nil, ErrSettingsUnavailable
	}
	ownerUserID = strings.TrimSpace(ownerUserID)
	if ownerUserID == "" {
		return botmailbox.View{}, nil, fmt.Errorf("%w: user is required", ErrInvalidInput)
	}
	if err := validateOwnerMailboxSync(sync); err != nil {
		return botmailbox.View{}, nil, err
	}
	now := s.now().UTC().Format(time.RFC3339)
	s.mu.Lock()
	rec, err := s.load(ctx, tenantID)
	if err != nil {
		s.mu.Unlock()
		return botmailbox.View{}, nil, err
	}
	if rec.OwnerMailboxGrants == nil {
		rec.OwnerMailboxGrants = map[string]map[string]botmailbox.Grant{}
	}
	if rec.OwnerMailboxGrants[ownerUserID] == nil {
		rec.OwnerMailboxGrants[ownerUserID] = map[string]botmailbox.Grant{}
	}
	// Prune any superseded grant for the same mailbox (same name + address,
	// different ID) so re-adding a local mailbox does not leave a stale twin
	// that blocks MaClawSrv upsert with duplicate_name.
	inName := strings.TrimSpace(sync.Account.Name)
	inAddr := strings.TrimSpace(sync.Account.Address)
	var superseded []string
	for id, existing := range rec.OwnerMailboxGrants[ownerUserID] {
		if id == sync.Account.ID {
			continue
		}
		if strings.TrimSpace(existing.Name) == inName && strings.EqualFold(strings.TrimSpace(existing.Address), inAddr) {
			superseded = append(superseded, id)
			delete(rec.OwnerMailboxGrants[ownerUserID], id)
		}
	}
	rec.OwnerMailboxGrants[ownerUserID][sync.Account.ID] = botmailbox.GrantOf(sync.Account, now)
	if err := s.save(ctx, tenantID, rec); err != nil {
		s.mu.Unlock()
		return botmailbox.View{}, nil, err
	}
	s.mu.Unlock()
	view, err := s.OwnerMailboxView(ctx, tenantID, ownerUserID)
	return view, superseded, err
}

func validateOwnerMailboxSync(sync botmailbox.SyncRequest) error {
	account := sync.Account
	if !mailbox.ValidID(strings.TrimSpace(account.ID)) {
		return fmt.Errorf("%w: invalid mailbox id", ErrInvalidInput)
	}
	if strings.TrimSpace(account.Name) == "" || strings.TrimSpace(account.Address) == "" || (account.Inbound == nil && account.Outbound == nil) {
		return fmt.Errorf("%w: incomplete mailbox account", ErrInvalidInput)
	}
	seen := map[string]bool{}
	for _, sec := range sync.Secrets {
		side := strings.TrimSpace(sec.Side)
		if !botmailbox.ValidSecretSide(side) || seen[side] || strings.TrimSpace(sec.Secret) == "" || len(sec.Secret) > 256<<10 {
			return fmt.Errorf("%w: invalid mailbox secret", ErrInvalidInput)
		}
		seen[side] = true
		if side == mailbox.SideInbound && account.Inbound == nil {
			return fmt.Errorf("%w: inbound secret without inbound endpoint", ErrInvalidInput)
		}
		if side == mailbox.SideOutbound && account.Outbound == nil {
			return fmt.Errorf("%w: outbound secret without outbound endpoint", ErrInvalidInput)
		}
	}
	if account.Inbound != nil && !seen[mailbox.SideInbound] {
		return fmt.Errorf("%w: mailbox inbound secret is required", ErrInvalidInput)
	}
	if account.Outbound != nil && !seen[mailbox.SideOutbound] {
		return fmt.Errorf("%w: mailbox outbound secret is required", ErrInvalidInput)
	}
	return nil
}

// RepairOwnerMailbox grants the same mailbox again. The GUI supplies the
// locally held secret; Hub remains a relay rather than a mailbox-secret store.
func (s *Service) RepairOwnerMailbox(ctx context.Context, tenantID, ownerUserID string, sync botmailbox.SyncRequest) (botmailbox.View, error) {
	return s.GrantOwnerMailbox(ctx, tenantID, ownerUserID, sync)
}

// RevokeOwnerMailbox removes the account and both secret files from the cloud
// runtime before removing the Hub permission row. If the runtime cannot be
// reached, the row stays so the person can see that revocation is still
// incomplete and retry it.
func (s *Service) RevokeOwnerMailbox(ctx context.Context, tenantID, ownerUserID, accountID string) (botmailbox.View, error) {
	if s == nil || s.System == nil {
		return botmailbox.View{}, ErrSettingsUnavailable
	}
	ownerUserID = strings.TrimSpace(ownerUserID)
	accountID = strings.TrimSpace(accountID)
	if ownerUserID == "" || !mailbox.ValidID(accountID) {
		return botmailbox.View{}, fmt.Errorf("%w: invalid mailbox permission", ErrInvalidInput)
	}
	if err := s.deleteOwnerMailboxOnSrv(ctx, tenantID, ownerUserID, accountID); err != nil {
		return botmailbox.View{}, err
	}
	s.mu.Lock()
	rec, err := s.load(ctx, tenantID)
	if err == nil && rec.OwnerMailboxGrants != nil && rec.OwnerMailboxGrants[ownerUserID] != nil {
		delete(rec.OwnerMailboxGrants[ownerUserID], accountID)
		if len(rec.OwnerMailboxGrants[ownerUserID]) == 0 {
			delete(rec.OwnerMailboxGrants, ownerUserID)
		}
		err = s.save(ctx, tenantID, rec)
	}
	s.mu.Unlock()
	if err != nil {
		return botmailbox.View{}, err
	}
	return s.OwnerMailboxView(ctx, tenantID, ownerUserID)
}

func (s *Service) pushOwnerMailboxGrant(ctx context.Context, tenantID, ownerUserID string, sync botmailbox.SyncRequest) error {
	rec, principal, err := s.ownerMailboxDestination(ctx, tenantID, ownerUserID)
	if err != nil {
		return err
	}
	path := ownerMailboxPath(principal, sync.Account.ID)
	if err := s.doAdmin(ctx, rec, http.MethodPut, path, sync, nil); err != nil {
		return fmt.Errorf("%w: write bot mailbox: %s", ErrSrv, err.Error())
	}
	return nil
}

func (s *Service) deleteOwnerMailboxOnSrv(ctx context.Context, tenantID, ownerUserID, accountID string) error {
	rec, principal, err := s.ownerMailboxDestination(ctx, tenantID, ownerUserID)
	if err != nil {
		return err
	}
	if err := s.doAdmin(ctx, rec, http.MethodDelete, ownerMailboxPath(principal, accountID), nil, nil); err != nil {
		return fmt.Errorf("%w: delete bot mailbox: %s", ErrSrv, err.Error())
	}
	return nil
}

func ownerMailboxPath(principal *ownerPrincipal, accountID string) string {
	return "/api/v1/admin/tenants/" + url.PathEscape(principal.TenantID) + "/users/" + url.PathEscape(principal.UserID) + "/mailbox-accounts/" + url.PathEscape(accountID)
}

// ownerMailboxDestination is the public cloud MaClawSrv account for this
// owner. Team-wide cloud permissions deliberately do not follow a local
// desktop-node pin; cloud bots continue to run on the public srv.
func (s *Service) ownerMailboxDestination(ctx context.Context, tenantID, ownerUserID string) (record, *ownerPrincipal, error) {
	// ownerTokenPublic provisions the owner when needed. The bearer itself is
	// not used because this control-plane endpoint requires the admin secret.
	rec, _, err := s.ownerTokenPublic(ctx, tenantID, ownerUserID)
	if err != nil {
		return record{}, nil, err
	}
	if strings.TrimSpace(rec.AdminSecret) == "" {
		return record{}, nil, fmt.Errorf("%w: %s", ErrAdminSecretMissing, AdminSecretHint)
	}
	principal := findPrincipal(rec.Principals, ownerUserID)
	if principal == nil {
		return record{}, nil, fmt.Errorf("%w: MBot account is not provisioned yet", ErrSrv)
	}
	return rec, principal, nil
}
