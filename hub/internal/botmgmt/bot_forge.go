package botmgmt

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/botforge"
)

// OwnerForgeView is the team-wide forge permission list. It contains no
// secret material; the token crosses only inside GrantOwnerForge's
// SyncRequest on its way to MaClawSrv.
func (s *Service) OwnerForgeView(ctx context.Context, tenantID, ownerUserID string) (botforge.View, error) {
	if s == nil || s.System == nil {
		return botforge.View{}, ErrSettingsUnavailable
	}
	ownerUserID = strings.TrimSpace(ownerUserID)
	if ownerUserID == "" {
		return botforge.View{}, fmt.Errorf("%w: user is required", ErrInvalidInput)
	}
	rec, err := s.loadForUser(ctx, tenantID, ownerUserID)
	if err != nil {
		return botforge.View{}, err
	}
	grants := rec.OwnerForgeGrants[ownerUserID]
	items := make([]botforge.Grant, 0, len(grants))
	for _, grant := range grants {
		items = append(items, grant)
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].Service < items[j].Service
	})
	return botforge.View{Items: items}, nil
}

// GrantOwnerForge stores the team-wide permission and immediately relays
// the credential to the owner's cloud MaClawSrv. The Hub keeps only the
// redacted grant row. A push failure is returned as Warning so the person
// can repair the synchronization without granting the credential again.
func (s *Service) GrantOwnerForge(ctx context.Context, tenantID, ownerUserID string, sync botforge.SyncRequest) (botforge.View, error) {
	if s == nil || s.System == nil {
		return botforge.View{}, ErrSettingsUnavailable
	}
	// The host is canonicalised once, before the row is stored and before the
	// credential is relayed. The runtime keeps the host it was given in its
	// own secret file, so both copies have to agree: a bare "github.com"
	// would otherwise reach the runtime as a host without a scheme.
	host, err := normalizeOwnerForgeHost(sync.Host)
	if err != nil {
		return botforge.View{}, err
	}
	sync.Host = host
	// The approved repository scope is checked before it is normalised: an
	// empty entry would otherwise be dropped and the scope would quietly
	// widen to the whole login.
	if err := validateOwnerForgeRepos(sync.Repos); err != nil {
		return botforge.View{}, err
	}
	// The scope is normalised once, before the row is stored and before the
	// credential is relayed, so both copies hold the same list the runtime
	// compares against.
	sync.Repos = botforge.NormalizeRepos(sync.Repos)
	view, err := s.grantOwnerForge(ctx, tenantID, ownerUserID, sync)
	if err != nil {
		return botforge.View{}, err
	}
	if pushErr := s.pushOwnerForgeGrant(ctx, tenantID, ownerUserID, sync); pushErr != nil {
		view.Warning = pushErr.Error()
	}
	return view, nil
}

func (s *Service) grantOwnerForge(ctx context.Context, tenantID, ownerUserID string, sync botforge.SyncRequest) (botforge.View, error) {
	if s == nil || s.System == nil {
		return botforge.View{}, ErrSettingsUnavailable
	}
	ownerUserID = strings.TrimSpace(ownerUserID)
	if ownerUserID == "" {
		return botforge.View{}, fmt.Errorf("%w: user is required", ErrInvalidInput)
	}
	if err := validateOwnerForgeSync(sync); err != nil {
		return botforge.View{}, err
	}
	host, err := normalizeOwnerForgeHost(sync.Host)
	if err != nil {
		return botforge.View{}, err
	}
	sync.Host = host
	now := s.now().UTC().Format(time.RFC3339)
	s.mu.Lock()
	rec, err := s.load(ctx, tenantID)
	if err != nil {
		s.mu.Unlock()
		return botforge.View{}, err
	}
	if rec.OwnerForgeGrants == nil {
		rec.OwnerForgeGrants = map[string]map[string]botforge.Grant{}
	}
	if rec.OwnerForgeGrants[ownerUserID] == nil {
		rec.OwnerForgeGrants[ownerUserID] = map[string]botforge.Grant{}
	}
	rec.OwnerForgeGrants[ownerUserID][strings.TrimSpace(sync.Service)] = botforge.GrantOf(sync, now)
	if err := s.save(ctx, tenantID, rec); err != nil {
		s.mu.Unlock()
		return botforge.View{}, err
	}
	s.mu.Unlock()
	return s.OwnerForgeView(ctx, tenantID, ownerUserID)
}

// validateOwnerForgeSync refuses a grant the runtime could not use. The
// token itself is never part of the error message: a secret must not travel
// back to the client inside an error.
func validateOwnerForgeSync(sync botforge.SyncRequest) error {
	if !botforge.ValidService(sync.Service) {
		return fmt.Errorf("%w: invalid forge service", ErrInvalidInput)
	}
	token := strings.TrimSpace(sync.Token)
	if token == "" || len(token) > 256<<10 {
		return fmt.Errorf("%w: invalid forge token", ErrInvalidInput)
	}
	if _, err := normalizeOwnerForgeHost(sync.Host); err != nil {
		return err
	}
	if err := validateOwnerForgeRepos(sync.Repos); err != nil {
		return err
	}
	return nil
}

// validateOwnerForgeRepos refuses an approved scope the runtime could not
// compare against. A broken entry would silently widen or narrow the range
// the team may work in, so the grant is refused instead.
func validateOwnerForgeRepos(repos []string) error {
	if len(repos) > botforge.MaxRepoScopeEntries {
		return fmt.Errorf("%w: too many approved repositories", ErrInvalidInput)
	}
	for _, repo := range repos {
		if !botforge.ValidRepoScope(repo) {
			return fmt.Errorf("%w: invalid approved repository", ErrInvalidInput)
		}
	}
	return nil
}

// normalizeOwnerForgeHost keeps the forge host an https origin. A self-hosted
// GitLab is the reason this field exists at all, so a plain http host or a
// host with a path would point the runtime at the wrong place. A bare host
// is accepted and canonicalised, so a caller that sends "github.com" still
// lands on a host the runtime can use.
func normalizeOwnerForgeHost(host string) (string, error) {
	host = strings.TrimSpace(host)
	if host == "" {
		return "", nil
	}
	if !strings.Contains(host, "://") {
		host = "https://" + host
	}
	parsed, err := url.Parse(host)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil {
		return "", fmt.Errorf("%w: invalid forge host", ErrInvalidInput)
	}
	if parsed.Path != "" && parsed.Path != "/" {
		return "", fmt.Errorf("%w: invalid forge host", ErrInvalidInput)
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", fmt.Errorf("%w: invalid forge host", ErrInvalidInput)
	}
	return "https://" + parsed.Host, nil
}

// RevokeOwnerForge removes the credential from the cloud runtime before
// removing the Hub permission row. If the runtime cannot be reached, the
// row stays so the person can see that revocation is still incomplete and
// retry it.
func (s *Service) RevokeOwnerForge(ctx context.Context, tenantID, ownerUserID, service string) (botforge.View, error) {
	if s == nil || s.System == nil {
		return botforge.View{}, ErrSettingsUnavailable
	}
	ownerUserID = strings.TrimSpace(ownerUserID)
	service = strings.TrimSpace(service)
	if ownerUserID == "" || !botforge.ValidService(service) {
		return botforge.View{}, fmt.Errorf("%w: invalid forge permission", ErrInvalidInput)
	}
	if err := s.deleteOwnerForgeOnSrv(ctx, tenantID, ownerUserID, service); err != nil {
		return botforge.View{}, err
	}
	s.mu.Lock()
	rec, err := s.load(ctx, tenantID)
	if err == nil && rec.OwnerForgeGrants != nil && rec.OwnerForgeGrants[ownerUserID] != nil {
		delete(rec.OwnerForgeGrants[ownerUserID], service)
		if len(rec.OwnerForgeGrants[ownerUserID]) == 0 {
			delete(rec.OwnerForgeGrants, ownerUserID)
		}
		err = s.save(ctx, tenantID, rec)
	}
	s.mu.Unlock()
	if err != nil {
		return botforge.View{}, err
	}
	return s.OwnerForgeView(ctx, tenantID, ownerUserID)
}

func (s *Service) pushOwnerForgeGrant(ctx context.Context, tenantID, ownerUserID string, sync botforge.SyncRequest) error {
	rec, principal, err := s.ownerForgeDestination(ctx, tenantID, ownerUserID)
	if err != nil {
		return err
	}
	// The runtime compares the service in the body with the service in
	// the path, so the relay carries the trimmed identifiers the row was
	// stored with. The token itself travels byte for byte.
	relay := sync
	relay.Service = strings.TrimSpace(sync.Service)
	relay.Host = strings.TrimSpace(sync.Host)
	relay.Login = strings.TrimSpace(sync.Login)
	path := ownerForgePath(principal, relay.Service)
	if err := s.doAdmin(ctx, rec, http.MethodPut, path, relay, nil); err != nil {
		return fmt.Errorf("%w: write bot forge grant: %s", ErrSrv, err.Error())
	}
	return nil
}

func (s *Service) deleteOwnerForgeOnSrv(ctx context.Context, tenantID, ownerUserID, service string) error {
	rec, principal, err := s.ownerForgeDestination(ctx, tenantID, ownerUserID)
	if err != nil {
		return err
	}
	if err := s.doAdmin(ctx, rec, http.MethodDelete, ownerForgePath(principal, service), nil, nil); err != nil {
		return fmt.Errorf("%w: delete bot forge grant: %s", ErrSrv, err.Error())
	}
	return nil
}

func ownerForgePath(principal *ownerPrincipal, service string) string {
	return "/api/v1/admin/tenants/" + url.PathEscape(principal.TenantID) + "/users/" + url.PathEscape(principal.UserID) + "/forge-secrets/" + url.PathEscape(strings.TrimSpace(service))
}

// ownerForgeDestination is the public cloud MaClawSrv account for this
// owner. The forge permission is team-wide like the mailbox one, so it
// targets the same public srv and does not follow a local desktop-node pin.
func (s *Service) ownerForgeDestination(ctx context.Context, tenantID, ownerUserID string) (record, *ownerPrincipal, error) {
	return s.ownerMailboxDestination(ctx, tenantID, ownerUserID)
}
