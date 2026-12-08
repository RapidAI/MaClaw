package botmgmt

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/hub/internal/upstream"
)

// The Hub identity of a maclawsrv: the Hub address it must call and the
// desktop API token that Hub issued for it. A srv that does not know these
// reports its own desktop as "not configured" even though the network is
// fine.
//
// A node that enrolls with this Hub learns the identity here, and the Hub
// hands it to the node's srv once the tunnel is up. An operator can also
// set it from the admin console.
//
// The desktop token is a secret. It lives in the settings record next to
// the admin secrets that are already there, and no view returns it: the
// admin sees only whether a token is set.

// srvHubIdentityPath is the srv route that takes the identity.
const srvHubIdentityPath = "/api/v1/admin/service-config/hub-identity"

// The delivery states of one srv identity.
const (
	// hubIdentityPending means the Hub knows the identity but the srv has
	// not taken it yet. The push is retried while it stays pending.
	hubIdentityPending = "pending"
	// hubIdentityDelivered means the srv took the identity.
	hubIdentityDelivered = "delivered"
	// hubIdentityFailed means the srv answered and refused. A human has to
	// read the reason.
	hubIdentityFailed = "failed"
)

// The keys of the srv targets one tenant can configure.
const (
	// srvHubIdentityPublicKey is the tenant's default maclawsrv.
	srvHubIdentityPublicKey = "public"
	// srvHubIdentityNodePrefix names a node's own srv, reached through the
	// edge tunnel.
	srvHubIdentityNodePrefix = "node-"
	// srvHubIdentityLinkPrefix names an extra srv the admin registered by
	// address.
	srvHubIdentityLinkPrefix = "link-"
)

// hubIdentityPushAttempts is how many times one registration keeps trying
// to hand the identity to its srv. The registration brings the tunnel up
// before the service is running, so the first attempts find nothing.
const hubIdentityPushAttempts = 30

// hubIdentityPushWait is the gap between two attempts.
const hubIdentityPushWait = 10 * time.Second

// hubIdentityPushTimeout bounds one attempt.
const hubIdentityPushTimeout = 30 * time.Second

// srvHubIdentity is the stored Hub identity of one srv.
type srvHubIdentity struct {
	// HubURL is the address this srv must call for its desktop services.
	HubURL string `json:"hub_url,omitempty"`
	// DesktopToken is the desktop API token this Hub issued. It never
	// leaves the store in a view.
	DesktopToken string `json:"desktop_api_token,omitempty"`
	// State is the delivery state: pending, delivered or failed.
	State string `json:"state,omitempty"`
	// DeliveredAt is when the srv took the identity.
	DeliveredAt string `json:"delivered_at,omitempty"`
	// LastError is why the last push did not work.
	LastError string `json:"last_error,omitempty"`
	// UpdatedAt is when the identity was last changed.
	UpdatedAt string `json:"updated_at,omitempty"`
	// ReportedHubURL is the Hub address the srv itself reported the last
	// time it took an identity. It is what the srv really has, not what
	// the Hub meant to give it.
	ReportedHubURL string `json:"reported_hub_url,omitempty"`
	// ReportedTokenSet says whether the srv reported a token of its own.
	ReportedTokenSet bool `json:"reported_token_set,omitempty"`
}

// SrvHubIdentityView is the admin payload for one srv. The desktop token
// is not part of it: the admin sees only whether one is set.
type SrvHubIdentityView struct {
	// Key names the target: public, node-&lt;id&gt; or link-&lt;id&gt;.
	Key string `json:"key"`
	// Kind is public, node or link.
	Kind string `json:"kind"`
	// ID is the node id or the link id. Empty for the public connection.
	ID string `json:"id"`
	// Name is the operator's name for this srv.
	Name string `json:"name"`
	// BaseURL is where the Hub reaches this srv.
	BaseURL string `json:"base_url"`
	// AdminSecretSet says whether the Hub can talk to this srv at all.
	AdminSecretSet bool `json:"admin_secret_set"`
	// HubURL is the Hub address this srv was told to use.
	HubURL string `json:"hub_url"`
	// DesktopTokenSet says whether a token is stored for this srv.
	DesktopTokenSet bool `json:"desktop_api_token_set"`
	// State is pending, delivered or failed. Empty means nothing was set.
	State string `json:"state"`
	// DeliveredAt is when the srv took the identity.
	DeliveredAt string `json:"delivered_at,omitempty"`
	// LastError is why the last push did not work.
	LastError string `json:"last_error,omitempty"`
	// UpdatedAt is when the identity was last changed.
	UpdatedAt string `json:"updated_at,omitempty"`
	// ReportedHubURL is the Hub address the srv itself reported the last
	// time it took an identity.
	ReportedHubURL string `json:"reported_hub_url,omitempty"`
	// ReportedTokenSet says whether the srv reported a token of its own.
	ReportedTokenSet bool `json:"reported_token_set"`
	// Reported is what the srv says about its pairing right now. It is
	// only filled after a live probe.
	Reported *SrvHubIdentityReport `json:"reported,omitempty"`
}

// SrvHubIdentityReport is what one srv says about its own pairing.
type SrvHubIdentityReport struct {
	HubURL             string `json:"hub_url"`
	DesktopAPITokenSet bool   `json:"desktop_api_token_set"`
	EnvFile            string `json:"env_file,omitempty"`
	Applied            bool   `json:"applied"`
	RestartScheduled   bool   `json:"restart_scheduled"`
}

// HubIdentityInput is the operator's change for one srv identity.
type HubIdentityInput struct {
	// Key names the srv target: public, node-&lt;id&gt; or link-&lt;id&gt;.
	Key string `json:"key"`
	// HubURL is the new Hub address. An empty value keeps the stored one.
	HubURL string `json:"hub_url"`
	// DesktopAPIToken is the new desktop token. A missing value keeps the
	// stored one.
	DesktopAPIToken *string `json:"desktop_api_token"`
	// CopyTokenFromNode takes the token of a node that already enrolled.
	// The token is copied on the Hub and never travels through the
	// browser.
	CopyTokenFromNode string `json:"copy_token_from_node"`
	// Restart asks the srv to reload its environment file after the write.
	Restart bool `json:"restart"`
}

// srvHubIdentityTarget is one srv the Hub can configure: where to reach it
// and which admin secret it answers to.
type srvHubIdentityTarget struct {
	Key         string
	Kind        string
	ID          string
	Name        string
	BaseURL     string
	AdminSecret string
	// Call is the record used for the call. Its BaseURL and AdminSecret
	// are the target, and a node target dials through the tunnel.
	Call record
}

// hubIdentityTargets lists the srv targets of one tenant.
func hubIdentityTargets(rec record) []srvHubIdentityTarget {
	out := []srvHubIdentityTarget{}
	if strings.TrimSpace(rec.BaseURL) != "" {
		out = append(out, srvHubIdentityTarget{
			Key:         srvHubIdentityPublicKey,
			Kind:        "public",
			BaseURL:     rec.BaseURL,
			AdminSecret: rec.AdminSecret,
			Call:        rec,
		})
	}
	for _, link := range rec.NodeLinks {
		if strings.TrimSpace(link.BaseURL) == "" {
			continue
		}
		view, ok := nodeView(rec, link.NodeID)
		if !ok {
			continue
		}
		out = append(out, srvHubIdentityTarget{
			Key:         srvHubIdentityNodePrefix + link.NodeID,
			Kind:        "node",
			ID:          link.NodeID,
			BaseURL:     link.BaseURL,
			AdminSecret: link.AdminSecret,
			Call:        view,
		})
	}
	for _, link := range rec.SrvLinks {
		if strings.TrimSpace(link.BaseURL) == "" {
			continue
		}
		out = append(out, srvHubIdentityTarget{
			Key:         srvHubIdentityLinkPrefix + link.ID,
			Kind:        "link",
			ID:          link.ID,
			Name:        link.Name,
			BaseURL:     link.BaseURL,
			AdminSecret: link.AdminSecret,
			Call:        record{BaseURL: link.BaseURL, AdminSecret: link.AdminSecret},
		})
	}
	return out
}

// findHubIdentityTarget is the target with this key.
func findHubIdentityTarget(rec record, key string) (srvHubIdentityTarget, bool) {
	for _, target := range hubIdentityTargets(rec) {
		if target.Key == key {
			return target, true
		}
	}
	return srvHubIdentityTarget{}, false
}

// hubIdentityViewOf builds the admin payload for one target.
func hubIdentityViewOf(rec record, target srvHubIdentityTarget) SrvHubIdentityView {
	identity := rec.HubIdentities[target.Key]
	return SrvHubIdentityView{
		Key:              target.Key,
		Kind:             target.Kind,
		ID:               target.ID,
		Name:             target.Name,
		BaseURL:          target.BaseURL,
		AdminSecretSet:   strings.TrimSpace(target.AdminSecret) != "",
		HubURL:           identity.HubURL,
		DesktopTokenSet:  strings.TrimSpace(identity.DesktopToken) != "",
		State:            identity.State,
		DeliveredAt:      identity.DeliveredAt,
		LastError:        identity.LastError,
		UpdatedAt:        identity.UpdatedAt,
		ReportedHubURL:   identity.ReportedHubURL,
		ReportedTokenSet: identity.ReportedTokenSet,
	}
}

// hubIdentityNow is the stamp of one identity change.
func hubIdentityNow() string {
	return time.Now().UTC().Format(time.RFC3339)
}

// validateHubIdentityURL checks the Hub address before it is stored.
func validateHubIdentityURL(raw string) error {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || parsed.User != nil {
		return fmt.Errorf("%w: hub_url is invalid", ErrInvalidInput)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return fmt.Errorf("%w: hub_url must be http or https", ErrInvalidInput)
	}
	return nil
}

// validateHubIdentityToken checks the desktop token before it is stored.
// The token is written into a systemd EnvironmentFile on the srv, so it may
// not carry a character that file would read back differently.
func validateHubIdentityToken(raw string) error {
	if len(raw) > 4096 {
		return fmt.Errorf("%w: the desktop token is too long", ErrInvalidInput)
	}
	for _, r := range raw {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case strings.ContainsRune("-_.:/@+,=~", r):
		default:
			return fmt.Errorf("%w: the desktop token has characters the srv environment file cannot carry", ErrInvalidInput)
		}
	}
	return nil
}

// hubIdentityErrorText is the short reason one push failed. It is shown to
// an operator, so it keeps the status code and the srv's own words.
func hubIdentityErrorText(err error) string {
	if err == nil {
		return ""
	}
	text := ""
	var statusErr *upstream.StatusError
	if errors.As(err, &statusErr) {
		text = strings.TrimSpace(statusErr.Detail)
		if text == "" {
			text = strings.TrimSpace(statusErr.Error())
		}
		text = fmt.Sprintf("HTTP %d: %s", statusErr.Status, text)
	} else {
		text = strings.TrimSpace(err.Error())
	}
	// Cut by rune, not by byte: a byte cut can split one character
	// into two and the page then shows a broken glyph.
	if runes := []rune(text); len(runes) > 300 {
		text = string(runes[:300])
	}
	return text
}

// hubIdentityUnreachable reports a failure that is worth another try. A srv
// that answered and refused is not: the reason needs a human.
func hubIdentityUnreachable(err error) bool {
	if err == nil {
		return false
	}
	var statusErr *upstream.StatusError
	if errors.As(err, &statusErr) {
		return false
	}
	return true
}

// HubIdentityViews lists the srv targets of this tenant and the Hub
// identity each one was given.
//
// A store that cannot be read is an error, not an empty list: an admin
// would read an empty list as "no srv is registered".
func (s *Service) HubIdentityViews(ctx context.Context, tenantID string) ([]SrvHubIdentityView, error) {
	out := []SrvHubIdentityView{}
	if s == nil {
		return out, ErrSettingsUnavailable
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.load(ctx, tenantID)
	if err != nil {
		return out, err
	}
	for _, target := range hubIdentityTargets(rec) {
		out = append(out, hubIdentityViewOf(rec, target))
	}
	return out, nil
}

// SetNodeHubIdentity records the Hub address and the desktop token a node's
// srv must use. The node enrolled with this Hub, so this Hub is the address
// the srv has to call back on.
//
// The identity stays pending until the srv takes it: the registration brings
// the tunnel up before the service is running, so the push happens later.
func (s *Service) SetNodeHubIdentity(ctx context.Context, tenantID, nodeID, hubURL, token string) error {
	nodeID = strings.TrimSpace(nodeID)
	hubURL = strings.TrimRight(strings.TrimSpace(hubURL), "/")
	if s == nil || nodeID == "" || hubURL == "" {
		return fmt.Errorf("%w: node hub identity is incomplete", ErrInvalidInput)
	}
	if err := validateHubIdentityURL(hubURL); err != nil {
		return err
	}
	token = strings.TrimSpace(token)
	if token != "" {
		if err := validateHubIdentityToken(token); err != nil {
			return err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.load(ctx, tenantID)
	if err != nil {
		return err
	}
	key := srvHubIdentityNodePrefix + nodeID
	identity := rec.HubIdentities[key]
	identity.HubURL = hubURL
	if token != "" {
		identity.DesktopToken = token
	}
	identity.State = hubIdentityPending
	identity.DeliveredAt = ""
	identity.LastError = ""
	identity.UpdatedAt = hubIdentityNow()
	if rec.HubIdentities == nil {
		rec.HubIdentities = map[string]srvHubIdentity{}
	}
	rec.HubIdentities[key] = identity
	return s.save(ctx, tenantID, rec)
}

// nodeHubToken is the desktop token a node enrolled with.
func (s *Service) nodeHubToken(ctx context.Context, tenantID, nodeID string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.load(ctx, tenantID)
	if err != nil {
		return "", err
	}
	identity := rec.HubIdentities[srvHubIdentityNodePrefix+strings.TrimSpace(nodeID)]
	token := strings.TrimSpace(identity.DesktopToken)
	if token == "" {
		return "", fmt.Errorf("%w: this node has no desktop token yet", ErrInvalidInput)
	}
	return token, nil
}

// SaveHubIdentity stores the operator's change and hands it to the srv.
// The srv is called right away: an admin who saves a new Hub address wants
// to see the result, not a stored value that waits for the next restart.
func (s *Service) SaveHubIdentity(ctx context.Context, tenantID, key string, in HubIdentityInput) (SrvHubIdentityView, error) {
	if s == nil {
		return SrvHubIdentityView{}, fmt.Errorf("%w: settings store is unavailable", ErrInvalidInput)
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return SrvHubIdentityView{}, fmt.Errorf("%w: srv key is required", ErrInvalidInput)
	}
	s.mu.Lock()
	rec, err := s.load(ctx, tenantID)
	s.mu.Unlock()
	if err != nil {
		return SrvHubIdentityView{}, err
	}
	target, ok := findHubIdentityTarget(rec, key)
	if !ok {
		return SrvHubIdentityView{}, fmt.Errorf("%w: unknown maclawsrv", ErrInvalidInput)
	}
	if strings.TrimSpace(target.AdminSecret) == "" {
		return SrvHubIdentityView{}, fmt.Errorf("%w: %s", ErrAdminSecretMissing, AdminSecretHint)
	}
	identity := rec.HubIdentities[key]
	if hubURL := strings.TrimRight(strings.TrimSpace(in.HubURL), "/"); hubURL != "" {
		if err := validateHubIdentityURL(hubURL); err != nil {
			return SrvHubIdentityView{}, err
		}
		identity.HubURL = hubURL
	}
	switch {
	case strings.TrimSpace(in.CopyTokenFromNode) != "":
		token, tokenErr := s.nodeHubToken(ctx, tenantID, in.CopyTokenFromNode)
		if tokenErr != nil {
			return SrvHubIdentityView{}, tokenErr
		}
		identity.DesktopToken = token
	case in.DesktopAPIToken != nil:
		token := strings.TrimSpace(*in.DesktopAPIToken)
		if token == "" {
			return SrvHubIdentityView{}, fmt.Errorf("%w: the desktop token cannot be empty", ErrInvalidInput)
		}
		if err := validateHubIdentityToken(token); err != nil {
			return SrvHubIdentityView{}, err
		}
		identity.DesktopToken = token
	}
	if strings.TrimSpace(identity.HubURL) == "" {
		return SrvHubIdentityView{}, fmt.Errorf("%w: this maclawsrv has no Hub address yet", ErrInvalidInput)
	}
	identity.State = hubIdentityPending
	identity.LastError = ""
	identity.UpdatedAt = hubIdentityNow()
	if rec.HubIdentities == nil {
		rec.HubIdentities = map[string]srvHubIdentity{}
	}
	rec.HubIdentities[key] = identity
	if err := s.save(ctx, tenantID, rec); err != nil {
		return SrvHubIdentityView{}, err
	}
	view, pushErr := s.pushHubIdentity(ctx, tenantID, key, in.Restart)
	if pushErr != nil && errors.Is(pushErr, ErrInvalidInput) {
		// The change could not even be turned into a request, so nothing
		// was handed to the srv and the operator has to fix the input.
		return view, pushErr
	}
	// The change is stored. When the srv could not be reached, or refused
	// it, the view says so: the state is pending or failed and last_error
	// carries the reason. Reporting that as a failed save would hide a
	// change that is already in place.
	return view, nil
}

// PushHubIdentity hands the stored Hub identity to one srv and records what
// happened. A srv that cannot be reached keeps the identity pending, so the
// push is tried again; a srv that answers and refuses is a failure a human
// has to read.
func (s *Service) PushHubIdentity(ctx context.Context, tenantID, key string) (SrvHubIdentityView, error) {
	return s.pushHubIdentity(ctx, tenantID, key, false)
}

// pushHubIdentity is the push with the restart flag. The registration does
// not restart the srv: the environment is read on every call, so the new
// pairing works at once. Only an operator who changed the rest of the
// environment file asks for a restart.
func (s *Service) pushHubIdentity(ctx context.Context, tenantID, key string, restart bool) (SrvHubIdentityView, error) {
	if s == nil {
		return SrvHubIdentityView{}, fmt.Errorf("%w: settings store is unavailable", ErrInvalidInput)
	}
	key = strings.TrimSpace(key)
	s.mu.Lock()
	rec, err := s.load(ctx, tenantID)
	s.mu.Unlock()
	if err != nil {
		return SrvHubIdentityView{}, err
	}
	target, ok := findHubIdentityTarget(rec, key)
	if !ok {
		return SrvHubIdentityView{}, fmt.Errorf("%w: unknown maclawsrv", ErrInvalidInput)
	}
	identity := rec.HubIdentities[key]
	if strings.TrimSpace(identity.HubURL) == "" {
		return SrvHubIdentityView{}, fmt.Errorf("%w: this maclawsrv has no Hub address yet", ErrInvalidInput)
	}
	body := map[string]any{"hub_url": identity.HubURL}
	if strings.TrimSpace(identity.DesktopToken) != "" {
		body["desktop_api_token"] = identity.DesktopToken
	}
	if restart {
		body["restart"] = true
	}
	var out SrvHubIdentityReport
	pushCtx, cancel := context.WithTimeout(ctx, hubIdentityPushTimeout)
	defer cancel()
	pushErr := s.doAdmin(pushCtx, target.Call, http.MethodPut, srvHubIdentityPath, body, &out)

	s.mu.Lock()
	defer s.mu.Unlock()
	fresh, loadErr := s.load(ctx, tenantID)
	if loadErr != nil {
		return SrvHubIdentityView{}, loadErr
	}
	// Only the delivery outcome is written back. The address and the
	// token are already stored, and copying the ones this call used
	// would undo a change another admin made while the call was out.
	stored := fresh.HubIdentities[key]
	switch {
	case pushErr == nil:
		stored.State = hubIdentityDelivered
		stored.DeliveredAt = hubIdentityNow()
		stored.LastError = ""
		// Keep what the srv reported: that is the pairing it really has.
		stored.ReportedHubURL = strings.TrimRight(strings.TrimSpace(out.HubURL), "/")
		stored.ReportedTokenSet = out.DesktopAPITokenSet
	case hubIdentityUnreachable(pushErr):
		stored.State = hubIdentityPending
		stored.LastError = hubIdentityErrorText(pushErr)
	default:
		stored.State = hubIdentityFailed
		stored.LastError = hubIdentityErrorText(pushErr)
	}
	if fresh.HubIdentities == nil {
		fresh.HubIdentities = map[string]srvHubIdentity{}
	}
	fresh.HubIdentities[key] = stored
	if err := s.save(ctx, tenantID, fresh); err != nil {
		return SrvHubIdentityView{}, err
	}
	view := hubIdentityViewOf(fresh, target)
	if pushErr == nil {
		report := out
		view.Reported = &report
	}
	return view, pushErr
}

// ReportHubIdentity asks one srv which Hub it is configured for. This is
// the srv's own answer, not the stored record.
func (s *Service) ReportHubIdentity(ctx context.Context, tenantID, key string) (SrvHubIdentityView, error) {
	if s == nil {
		return SrvHubIdentityView{}, fmt.Errorf("%w: settings store is unavailable", ErrInvalidInput)
	}
	key = strings.TrimSpace(key)
	s.mu.Lock()
	rec, err := s.load(ctx, tenantID)
	s.mu.Unlock()
	if err != nil {
		return SrvHubIdentityView{}, err
	}
	target, ok := findHubIdentityTarget(rec, key)
	if !ok {
		return SrvHubIdentityView{}, fmt.Errorf("%w: unknown maclawsrv", ErrInvalidInput)
	}
	var out SrvHubIdentityReport
	probeCtx, cancel := context.WithTimeout(ctx, hubIdentityPushTimeout)
	defer cancel()
	if err := s.doAdmin(probeCtx, target.Call, http.MethodGet, srvHubIdentityPath, nil, &out); err != nil {
		return hubIdentityViewOf(rec, target), err
	}
	view := hubIdentityViewOf(rec, target)
	report := out
	view.Reported = &report
	return view, nil
}

// hubIdentityStored is the identity the Hub holds for one srv. It is
// empty when the Hub never learned one, which is the case for a node that
// enrolled before this Hub could hand out identities.
func (s *Service) hubIdentityStored(ctx context.Context, tenantID, key string) (srvHubIdentity, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.load(ctx, tenantID)
	if err != nil {
		return srvHubIdentity{}, false
	}
	identity, ok := rec.HubIdentities[key]
	if !ok || strings.TrimSpace(identity.HubURL) == "" {
		return srvHubIdentity{}, false
	}
	return identity, true
}

// PushPendingHubIdentity hands the Hub identity to a node's srv and keeps
// trying while the srv is not answering yet. The registration brings the
// tunnel up before the service is running, so the first attempts find
// nothing listening.
func (s *Service) PushPendingHubIdentity(ctx context.Context, tenantID, nodeID string) {
	nodeID = strings.TrimSpace(nodeID)
	if s == nil || nodeID == "" {
		return
	}
	key := srvHubIdentityNodePrefix + nodeID
	identity, ok := s.hubIdentityStored(ctx, tenantID, key)
	if !ok {
		// This node did not enroll with this Hub, so the Hub has no
		// identity to hand it. Nothing is retried: a node that never
		// registered has no pairing to wait for.
		return
	}
	if identity.State == hubIdentityDelivered {
		// The srv already took this identity. A reconnect does not send it
		// again: the pairing is set by the registration, not corrected on
		// a timer.
		return
	}
	for attempt := 1; attempt <= hubIdentityPushAttempts; attempt++ {
		view, err := s.PushHubIdentity(ctx, tenantID, key)
		if err == nil {
			log.Printf("[botmgmt] hub identity delivered node=%s", nodeID)
			return
		}
		if view.State != hubIdentityPending {
			// The srv answered and refused. A human has to read it.
			log.Printf("[botmgmt] hub identity refused node=%s: %v", nodeID, err)
			return
		}
		log.Printf("[botmgmt] hub identity attempt=%d node=%s: %v", attempt, nodeID, err)
		wait := time.NewTimer(hubIdentityPushWait)
		select {
		case <-ctx.Done():
			wait.Stop()
			return
		case <-wait.C:
		}
	}
}
