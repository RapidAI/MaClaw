package botmgmt

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/knowledge"
)

const (
	// OnlineHelpEmployeeID is the stable digital-employee id for MaClaw Help.
	// One Hub tenant has one row with this id. It is not a MaClawSrv user id.
	OnlineHelpEmployeeID = "maclaw-help"
	// OnlineHelpDisplayName is the default public name of the help employee.
	// A tenant can rename its help employee on the online-help page; a blank
	// stored name falls back to this default.
	OnlineHelpDisplayName = "MaClaw Help"
	// OnlineHelpDisplayNameMaxRunes bounds a tenant-customized help name so
	// the digital-employee list and the chat header keep a workable width.
	OnlineHelpDisplayNameMaxRunes = 64
	// OnlineHelpDefaultServiceGroupID is Hub's reserved free group. A blank
	// or legacy ve-service choice uses it. Admins switch the group on the
	// online-help page; this value is not a secret.
	OnlineHelpDefaultServiceGroupID = "system-free"
)

// OnlineHelpDisplayNameOrDefault resolves the public name of a tenant's help
// employee: a blank stored name is the default, not an empty title.
func OnlineHelpDisplayNameOrDefault(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return OnlineHelpDisplayName
	}
	return name
}

// NormalizeOnlineHelpServiceGroup maps an empty, legacy ve-service, or
// differently cased system-free id onto the reserved free group. Any other
// id is kept so the caller can check that the tenant actually has that group.
func NormalizeOnlineHelpServiceGroup(id string) string {
	id = strings.TrimSpace(id)
	if id == "" || strings.EqualFold(id, "ve-service") || strings.EqualFold(id, OnlineHelpDefaultServiceGroupID) {
		return OnlineHelpDefaultServiceGroupID
	}
	return id
}

// OnlineHelpGateError is a connection gate failure. Callers answer HTTP 409
// MACLAWSRV_NOT_CONFIGURED. It must not wrap ErrSrv, or writeBotError maps
// the probe to 502.
type OnlineHelpGateError struct {
	Text string
}

func (e *OnlineHelpGateError) Error() string {
	if e == nil {
		return ""
	}
	return e.Text
}

// SanitizeHelpLocalPart keeps ASCII letters, digits, and hyphens. Every other
// rune becomes a hyphen. Consecutive hyphens are kept. An empty result is
// "tenant" so the email local-part is never blank.
func SanitizeHelpLocalPart(raw string) string {
	var b strings.Builder
	for _, r := range raw {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	if b.Len() == 0 {
		return "tenant"
	}
	return b.String()
}

// HelpUserEmail is the synthetic MaClawSrv user for one Hub tenant. Two Hub
// tenants on one MaClawSrv tenant get two emails and must not share a user.
func HelpUserEmail(hubTenantID string) string {
	return "maclaw-help+" + SanitizeHelpLocalPart(hubTenantID) + "@help.invalid"
}

// GateOnlineHelp requires a saved public MaClawSrv connection and a live
// TestConnection. URL missing and secret missing are distinguished here
// because configured reports both as ErrNotConfigured.
func (s *Service) GateOnlineHelp(ctx context.Context, tenantID string) error {
	if s == nil || s.System == nil {
		return ErrSettingsUnavailable
	}
	rec, err := s.load(ctx, tenantID)
	if err != nil {
		return err
	}
	if strings.TrimSpace(rec.BaseURL) == "" {
		return &OnlineHelpGateError{Text: "save the MaClawSrv URL and admin secret first"}
	}
	if strings.TrimSpace(rec.AccessToken) == "" && strings.TrimSpace(rec.AdminSecret) == "" && !connectionReady(rec.Connection) {
		return &OnlineHelpGateError{Text: AdminSecretHint}
	}
	if _, err := s.TestConnection(ctx, tenantID); err != nil {
		switch {
		case errors.Is(err, ErrAdminSecretMissing):
			return &OnlineHelpGateError{Text: AdminSecretHint}
		case errors.Is(err, ErrNotConfigured):
			return &OnlineHelpGateError{Text: "save the MaClawSrv URL and admin secret first"}
		default:
			return &OnlineHelpGateError{Text: SrvRejectionMessage(err)}
		}
	}
	return nil
}

// HelpConnectionRecorded reports whether this tenant has a MaClawSrv URL
// and a credential. It does not dial. The knowledge list uses it so opening
// the page before setup does not provision a user or toast a transport error.
func (s *Service) HelpConnectionRecorded(ctx context.Context, tenantID string) (bool, error) {
	if s == nil || s.System == nil {
		return false, ErrSettingsUnavailable
	}
	rec, err := s.load(ctx, tenantID)
	if err != nil {
		return false, err
	}
	if strings.TrimSpace(rec.BaseURL) == "" {
		return false, nil
	}
	if strings.TrimSpace(rec.AccessToken) == "" && strings.TrimSpace(rec.AdminSecret) == "" && !connectionReady(rec.Connection) {
		return false, nil
	}
	return true, nil
}

// HelpCredential is the help user's api key and secret. Admin GETs never
// return it. An empty secret is not a usable token and must be rotated.
type HelpCredential struct {
	APIKey    string
	APISecret string
}

// HelpUserResult is the MaClawSrv user that owns this Hub tenant's help library.
type HelpUserResult struct {
	SrvTenantID string
	UserID      string
	Email       string
	APIKey      string
	APISecret   string
	Created     bool
	BaseURL     string
}

// HelpInstanceResult is the help user's agent instance. Recreated is true
// only when a previously stored instance was gone and a new one was made.
type HelpInstanceResult struct {
	ID        string
	Recreated bool
	BaseURL   string
}

// HelpScheduleInput arms the MaClawSrv mirror timer. GitToken is sent once
// and must not be written into logs or the Hub settings JSON. The DocGit*
// fields configure the second read-only documentation mirror; an empty
// DocGitURL keeps the MaClawSrv deployment default.
type HelpScheduleInput struct {
	InstanceID   string
	GitURL       string
	GitBranch    string
	GitToken     string
	DocGitURL    string
	DocGitBranch string
	DocGitToken  string
	// WriteToken sends git_token even when it is empty, which deletes the
	// file on MaClawSrv. A false value still sends a non-empty token.
	WriteToken bool
	// WriteDocToken is WriteToken for the documentation remote.
	WriteDocToken bool
	// SkipSync writes the remote and token and does not fetch. Enable and
	// a missing schedule still fetch.
	SkipSync bool
}

// HelpSyncState is the mirror status MaClawSrv reports. SyncPending means
// the fetch is still running. The doc_* fields describe the second read-only
// documentation clone (help-docs); it publishes independently from the
// source mirror.
type HelpSyncState struct {
	OK                     bool   `json:"ok"`
	MirrorReady            bool   `json:"mirror_ready"`
	SyncPending            bool   `json:"sync_pending"`
	LastError              string `json:"last_error"`
	LastSuccessRevision    string `json:"last_success_revision"`
	LastSyncAt             string `json:"last_sync_at"`
	KeptPreviousTree       bool   `json:"kept_previous_tree"`
	DocOK                  bool   `json:"doc_ok"`
	DocMirrorReady         bool   `json:"doc_mirror_ready"`
	DocKeptPreviousTree    bool   `json:"doc_kept_previous_tree"`
	DocLastError           string `json:"doc_last_error"`
	DocLastSuccessRevision string `json:"doc_last_success_revision"`
	DocLastSyncAt          string `json:"doc_last_sync_at"`
}

// EnsureHelpUser creates or reuses the synthetic user for hubTenantID.
// storedUserID is reused only when that user still exists. The email is
// never used as a lookup, so another Hub tenant's user is not adopted.
func (s *Service) EnsureHelpUser(ctx context.Context, hubTenantID, storedUserID string, cred HelpCredential) (HelpUserResult, error) {
	rec, err := s.load(ctx, hubTenantID)
	if err != nil {
		return HelpUserResult{}, err
	}
	srvTenant, rec, err := s.helpSrvTenant(ctx, hubTenantID, rec)
	if err != nil {
		return HelpUserResult{}, err
	}
	email := HelpUserEmail(hubTenantID)
	userID := strings.TrimSpace(storedUserID)
	created := false
	if userID != "" {
		var existing struct {
			ID string `json:"id"`
		}
		err := s.doAdmin(ctx, rec, http.MethodGet, helpUserItemPath(srvTenant, userID), nil, &existing)
		switch {
		case errors.Is(err, ErrSrvNotFound):
			userID = ""
		case err != nil:
			return HelpUserResult{}, err
		default:
			if id := strings.TrimSpace(existing.ID); id != "" {
				userID = id
			}
		}
	}
	if userID == "" {
		var createdUser struct {
			ID string `json:"id"`
		}
		body := map[string]string{"name": OnlineHelpDisplayName, "email": email}
		if err := s.doAdmin(ctx, rec, http.MethodPost, helpUsersPath(srvTenant), body, &createdUser); err != nil {
			return HelpUserResult{}, err
		}
		userID = strings.TrimSpace(createdUser.ID)
		if userID == "" {
			return HelpUserResult{}, fmt.Errorf("%w: maclawsrv user id missing", ErrSrv)
		}
		created = true
		cred = HelpCredential{}
	}
	if strings.TrimSpace(cred.APIKey) == "" || strings.TrimSpace(cred.APISecret) == "" {
		var issued struct {
			APIKey    string `json:"api_key"`
			APISecret string `json:"api_secret"`
		}
		path := helpUserItemPath(srvTenant, userID) + "/credentials"
		partial := HelpUserResult{
			SrvTenantID: srvTenant,
			UserID:      userID,
			Email:       email,
			Created:     created,
			BaseURL:     strings.TrimRight(strings.TrimSpace(rec.BaseURL), "/"),
		}
		if err := s.doAdmin(ctx, rec, http.MethodPost, path, map[string]string{"name": OnlineHelpEmployeeID}, &issued); err != nil {
			// The user exists. Return its id so the caller can store it and
			// a retry rotates the credential instead of minting another user.
			return partial, err
		}
		if strings.TrimSpace(issued.APIKey) == "" || strings.TrimSpace(issued.APISecret) == "" {
			return partial, fmt.Errorf("%w: maclawsrv credential missing", ErrSrv)
		}
		cred.APIKey = strings.TrimSpace(issued.APIKey)
		cred.APISecret = strings.TrimSpace(issued.APISecret)
	}
	return HelpUserResult{
		SrvTenantID: srvTenant,
		UserID:      userID,
		Email:       email,
		APIKey:      cred.APIKey,
		APISecret:   cred.APISecret,
		Created:     created,
		BaseURL:     strings.TrimRight(strings.TrimSpace(rec.BaseURL), "/"),
	}, nil
}

// EnsureHelpInstance creates the instance as the help user. The admin secret
// is not sent. Metadata carries the VE id so the runtime report includes it
// even though the platform registrar did not create it.
func (s *Service) EnsureHelpInstance(ctx context.Context, hubTenantID string, user HelpUserResult, existingInstanceID, serviceGroupID string) (HelpInstanceResult, error) {
	rec, err := s.load(ctx, hubTenantID)
	if err != nil {
		return HelpInstanceResult{}, err
	}
	token, _, err := s.exchangeToken(ctx, rec, user.APIKey, user.APISecret, user.UserID)
	if err != nil {
		return HelpInstanceResult{}, err
	}
	groupID := NormalizeOnlineHelpServiceGroup(serviceGroupID)
	existingInstanceID = strings.TrimSpace(existingInstanceID)
	if existingInstanceID != "" {
		var found struct {
			ID       string          `json:"id"`
			Metadata json.RawMessage `json:"metadata"`
		}
		path := "/api/v1/instances/" + url.PathEscape(existingInstanceID)
		err := s.doAuth(ctx, rec, token, http.MethodGet, path, nil, &found)
		switch {
		case err == nil:
			id := strings.TrimSpace(found.ID)
			if id == "" {
				id = existingInstanceID
			}
			if err := syncHelpInstanceServiceGroup(ctx, s, rec, token, id, found.Metadata, groupID); err != nil {
				return HelpInstanceResult{}, err
			}
			return HelpInstanceResult{ID: id, BaseURL: strings.TrimRight(strings.TrimSpace(rec.BaseURL), "/")}, nil
		case errors.Is(err, ErrSrvNotFound):
		default:
			return HelpInstanceResult{}, err
		}
	}
	body := map[string]any{
		"name":                 OnlineHelpEmployeeID,
		"description":          "MaClaw Help read-only source mirror",
		"allow_invalid_config": true,
		"metadata": map[string]string{
			"ve_employee_id":       OnlineHelpEmployeeID,
			"ve_hub_tenant_id":     hubTenantID,
			"hub_tenant_id":        hubTenantID,
			"hub_user_id":          user.UserID,
			"hub_bot":              OnlineHelpEmployeeID,
			"llm_service_group_id": groupID,
		},
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := s.doAuth(ctx, rec, token, http.MethodPost, "/api/v1/instances", body, &created); err != nil {
		return HelpInstanceResult{}, err
	}
	if strings.TrimSpace(created.ID) == "" {
		return HelpInstanceResult{}, fmt.Errorf("%w: instance id missing", ErrSrv)
	}
	return HelpInstanceResult{
		ID:        strings.TrimSpace(created.ID),
		Recreated: existingInstanceID != "",
		BaseURL:   strings.TrimRight(strings.TrimSpace(rec.BaseURL), "/"),
	}, nil
}

// PatchHelpInstanceServiceGroup writes llm_service_group_id onto an existing
// help instance. A GET that omits metadata is left untouched so a partial
// payload cannot wipe ve_* fields. A missing instance is not an error: the
// next enable creates one with the chosen group.
func (s *Service) PatchHelpInstanceServiceGroup(ctx context.Context, hubTenantID string, user HelpUserResult, instanceID, groupID string) error {
	instanceID = strings.TrimSpace(instanceID)
	if s == nil || instanceID == "" {
		return nil
	}
	rec, err := s.load(ctx, hubTenantID)
	if err != nil {
		return err
	}
	token, _, err := s.exchangeToken(ctx, rec, user.APIKey, user.APISecret, user.UserID)
	if err != nil {
		return err
	}
	var found struct {
		ID       string          `json:"id"`
		Metadata json.RawMessage `json:"metadata"`
	}
	path := "/api/v1/instances/" + url.PathEscape(instanceID)
	err = s.doAuth(ctx, rec, token, http.MethodGet, path, nil, &found)
	if errors.Is(err, ErrSrvNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	id := strings.TrimSpace(found.ID)
	if id == "" {
		id = instanceID
	}
	return syncHelpInstanceServiceGroup(ctx, s, rec, token, id, found.Metadata, groupID)
}

func syncHelpInstanceServiceGroup(ctx context.Context, s *Service, rec record, token, instanceID string, raw json.RawMessage, groupID string) error {
	merged, ok := mergeHelpInstanceServiceGroup(raw, groupID)
	if !ok || s == nil {
		return nil
	}
	path := "/api/v1/instances/" + url.PathEscape(instanceID)
	return s.doAuth(ctx, rec, token, http.MethodPatch, path, map[string]any{"metadata": merged}, nil)
}

// mergeHelpInstanceServiceGroup returns the full metadata map when the stored
// group differs. A missing or null metadata key returns ok=false so the caller
// does not replace an unknown map with only the group.
func mergeHelpInstanceServiceGroup(raw json.RawMessage, groupID string) (map[string]string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, false
	}
	var meta map[string]string
	if err := json.Unmarshal(trimmed, &meta); err != nil {
		return nil, false
	}
	if meta == nil {
		meta = map[string]string{}
	}
	groupID = NormalizeOnlineHelpServiceGroup(groupID)
	if strings.TrimSpace(meta["llm_service_group_id"]) == groupID {
		return nil, false
	}
	meta["llm_service_group_id"] = groupID
	return meta, true
}

// OnlineHelpSrvTenantID is the MaClawSrv tenant stored on this Hub tenant's
// bot record. It is empty until the connection has one. The id is safe to log.
func (s *Service) OnlineHelpSrvTenantID(ctx context.Context, hubTenantID string) string {
	if s == nil {
		return ""
	}
	rec, err := s.load(ctx, hubTenantID)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(rec.MaClawTenantID)
}

// HelpUserExists reports whether the stored help user is still on MaClawSrv.
// A missing user means that user's knowledge is gone.
func (s *Service) HelpUserExists(ctx context.Context, hubTenantID, userID string) (bool, error) {
	userID = strings.TrimSpace(userID)
	if s == nil || userID == "" {
		return false, nil
	}
	rec, err := s.load(ctx, hubTenantID)
	if err != nil {
		return false, err
	}
	srvTenant := strings.TrimSpace(rec.MaClawTenantID)
	if srvTenant == "" || strings.TrimSpace(rec.BaseURL) == "" || strings.TrimSpace(rec.AdminSecret) == "" {
		return false, nil
	}
	var existing struct {
		ID string `json:"id"`
	}
	err = s.doAdmin(ctx, rec, http.MethodGet, helpUserItemPath(srvTenant, userID), nil, &existing)
	if errors.Is(err, ErrSrvNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(existing.ID) != "", nil
}

// PutHelpSchedule publishes the one shared mirror on this tenant's
// MaClawSrv. A second tenant on the same server does not write another
// clone when the published remotes already match. A schedule failure does
// not roll back the help user or the registry row.
func (s *Service) PutHelpSchedule(ctx context.Context, hubTenantID string, in HelpScheduleInput) (HelpSyncState, error) {
	rec, err := s.load(ctx, hubTenantID)
	if err != nil {
		return HelpSyncState{}, err
	}
	var current sharedHelpSchedule
	getErr := s.doAdmin(ctx, rec, http.MethodGet, helpSharedMirrorPath(), nil, &current)
	if getErr == nil && sharedHelpAlreadyPublished(current, in) {
		return current.HelpSyncState, nil
	}
	if getErr != nil && !errors.Is(getErr, ErrSrvNotFound) {
		return HelpSyncState{}, getErr
	}
	body := map[string]any{
		"git_url":        strings.TrimSpace(in.GitURL),
		"git_branch":     strings.TrimSpace(in.GitBranch),
		"doc_git_url":    strings.TrimSpace(in.DocGitURL),
		"doc_git_branch": strings.TrimSpace(in.DocGitBranch),
		"armed":          true,
	}
	if in.WriteToken {
		body["git_token"] = strings.TrimSpace(in.GitToken)
	} else if token := strings.TrimSpace(in.GitToken); token != "" {
		body["git_token"] = token
	}
	if in.WriteDocToken {
		body["doc_git_token"] = strings.TrimSpace(in.DocGitToken)
	} else if token := strings.TrimSpace(in.DocGitToken); token != "" {
		body["doc_git_token"] = token
	}
	if in.SkipSync {
		body["sync"] = false
	}
	var state HelpSyncState
	if err := s.doAdmin(ctx, rec, http.MethodPut, helpSharedMirrorPath(), body, &state); err != nil {
		return HelpSyncState{}, err
	}
	return state, nil
}

// GetHelpSync reads the schedule status used to wait out an in-flight fetch.
func (s *Service) GetHelpSync(ctx context.Context, hubTenantID string) (HelpSyncState, error) {
	rec, err := s.load(ctx, hubTenantID)
	if err != nil {
		return HelpSyncState{}, err
	}
	var state HelpSyncState
	if err := s.doAdmin(ctx, rec, http.MethodGet, helpSharedMirrorPath(), nil, &state); err != nil {
		return HelpSyncState{}, err
	}
	return state, nil
}

// DeleteHelpSchedule used to disarm one Hub tenant's timer. The mirror is
// one tree for the whole MaClawSrv, so turning help off for one tenant
// leaves that tree armed.
func (s *Service) DeleteHelpSchedule(ctx context.Context, hubTenantID string) error {
	return nil
}

// SyncHelpMirror asks MaClawSrv to fetch now. A missing route is "sync never
// started" and must not clear a published tree.
func (s *Service) SyncHelpMirror(ctx context.Context, hubTenantID string) (HelpSyncState, error) {
	rec, err := s.load(ctx, hubTenantID)
	if err != nil {
		return HelpSyncState{}, err
	}
	var state HelpSyncState
	path := helpSharedMirrorPath() + "/sync"
	if err := s.doAdmin(ctx, rec, http.MethodPost, path, map[string]any{}, &state); err != nil {
		return HelpSyncState{}, err
	}
	return state, nil
}

// OnlineHelpToolsReady is true only when MaClawSrv reports both the mirror
// worker and the read-only tool profile. A missing route or a dead server
// is not ready.
func (s *Service) OnlineHelpToolsReady(ctx context.Context, tenantID string) (bool, error) {
	if s == nil {
		return false, nil
	}
	rec, err := s.load(ctx, tenantID)
	if err != nil {
		return false, err
	}
	if strings.TrimSpace(rec.BaseURL) == "" || strings.TrimSpace(rec.AdminSecret) == "" {
		return false, nil
	}
	var out struct {
		ToolsReady bool `json:"tools_ready"`
		Worker     bool `json:"worker"`
	}
	if err := s.doAdmin(ctx, rec, http.MethodGet, "/api/v1/admin/help-source/ready", nil, &out); err != nil {
		return false, nil
	}
	return out.ToolsReady && out.Worker, nil
}

const (
	helpLLMProviderName = "hub-llm"
	helpLLMModel        = "auto"
)

// PushHelpUserLLM writes the Hub LLM endpoint and service-group key into the
// help user's MaClawSrv config. The help user has no other providers. An
// empty endpoint or key is a no-op so a missing issuer does not block enable.
func (s *Service) PushHelpUserLLM(ctx context.Context, hubTenantID string, user HelpUserResult, endpoint, apiKey string) error {
	endpoint = strings.TrimSpace(endpoint)
	apiKey = strings.TrimSpace(apiKey)
	if s == nil || endpoint == "" || apiKey == "" || strings.TrimSpace(user.UserID) == "" {
		return nil
	}
	rec, err := s.load(ctx, hubTenantID)
	if err != nil {
		return err
	}
	srvTenant := strings.TrimSpace(user.SrvTenantID)
	if srvTenant == "" {
		srvTenant, rec, err = s.helpSrvTenant(ctx, hubTenantID, rec)
		if err != nil {
			return err
		}
	}
	path := helpUserItemPath(srvTenant, user.UserID) + "/config"
	var current struct {
		AppConfig map[string]any `json:"app_config"`
	}
	if err := s.doAdmin(ctx, rec, http.MethodGet, path, nil, &current); err != nil {
		return fmt.Errorf("%w: read help llm config: %s", ErrSrv, err.Error())
	}
	if current.AppConfig == nil {
		current.AppConfig = map[string]any{}
	}
	current.AppConfig["maclaw_llm_url"] = endpoint
	current.AppConfig["maclaw_llm_key"] = apiKey
	current.AppConfig["maclaw_llm_model"] = helpLLMModel
	current.AppConfig["maclaw_llm_current_provider"] = helpLLMProviderName
	current.AppConfig["maclaw_llm_providers"] = []map[string]any{{
		"name":           helpLLMProviderName,
		"url":            endpoint,
		"key":            apiKey,
		"model":          helpLLMModel,
		"is_hub_service": true,
	}}
	if err := s.doAdmin(ctx, rec, http.MethodPut, path, map[string]any{"app_config": current.AppConfig}, nil); err != nil {
		return fmt.Errorf("%w: write help llm config: %s", ErrSrv, err.Error())
	}
	return nil
}

func (s *Service) helpSrvTenant(ctx context.Context, hubTenantID string, rec record) (string, record, error) {
	if id := strings.TrimSpace(rec.MaClawTenantID); id != "" {
		return id, rec, nil
	}
	id, err := s.discoverHelpSrvTenant(ctx, rec)
	if err != nil {
		return "", rec, err
	}
	fresh, err := s.rememberHelpSrvTenant(ctx, hubTenantID, id)
	if err != nil {
		return "", rec, err
	}
	return strings.TrimSpace(fresh.MaClawTenantID), fresh, nil
}

// discoverHelpSrvTenant names the MaClawSrv tenant before a help user exists.
// A saved bearer uses /api/v1/me. An admin secret alone has no bearer:
// TestConnection already skips that unauthenticated call, and /me would 401
// before the handler runs. The admin tenant list is the same first-tenant
// choice provisionConnectionUser makes for the shared connection.
func (s *Service) discoverHelpSrvTenant(ctx context.Context, rec record) (string, error) {
	if bearer := strings.TrimSpace(s.sharedBearer(ctx, rec)); bearer != "" {
		var me struct {
			TenantID string `json:"tenant_id"`
		}
		if err := s.call(ctx, rec, bearer, "", http.MethodGet, "/api/v1/me", nil, &me); err != nil {
			return "", err
		}
		if id := strings.TrimSpace(me.TenantID); id != "" {
			return id, nil
		}
		return "", fmt.Errorf("%w: maclawsrv tenant missing", ErrSrv)
	}
	if strings.TrimSpace(rec.AdminSecret) == "" {
		return "", fmt.Errorf("%w: maclawsrv tenant missing", ErrSrv)
	}
	var listed struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	if err := s.doAdmin(ctx, rec, http.MethodGet, "/api/v1/admin/tenants", nil, &listed); err != nil {
		return "", err
	}
	if len(listed.Items) == 0 {
		return "", fmt.Errorf("%w: maclawsrv tenant missing", ErrSrv)
	}
	id := strings.TrimSpace(listed.Items[0].ID)
	if id == "" {
		return "", fmt.Errorf("%w: maclawsrv tenant missing", ErrSrv)
	}
	return id, nil
}

// rememberHelpSrvTenant stores the discovered tenant without writing back a
// stale copy of the bot record. A connection probe can mint the credential
// while this request is still reading tenants.
func (s *Service) rememberHelpSrvTenant(ctx context.Context, hubTenantID, id string) (record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fresh, err := s.load(ctx, hubTenantID)
	if err != nil {
		return record{}, err
	}
	if strings.TrimSpace(fresh.MaClawTenantID) == "" {
		fresh.MaClawTenantID = id
		if err := s.save(ctx, hubTenantID, fresh); err != nil {
			return record{}, err
		}
	}
	return fresh, nil
}

func helpUsersPath(srvTenantID string) string {
	return "/api/v1/admin/tenants/" + url.PathEscape(srvTenantID) + "/users"
}

func helpUserItemPath(srvTenantID, userID string) string {
	return helpUsersPath(srvTenantID) + "/" + url.PathEscape(userID)
}

func helpSharedMirrorPath() string {
	return "/api/v1/admin/help-source/shared"
}

// sharedHelpSchedule is the shared mirror pointer MaClawSrv returns. The
// git fields are how a later tenant decides the tree is already published.
type sharedHelpSchedule struct {
	HelpSyncState
	Armed          bool   `json:"armed"`
	GitURL         string `json:"git_url"`
	GitBranch      string `json:"git_branch"`
	DocGitURL      string `json:"doc_git_url"`
	DocGitBranch   string `json:"doc_git_branch"`
	GitTokenSet    bool   `json:"git_token_set"`
	DocGitTokenSet bool   `json:"doc_git_token_set"`
}

func sharedHelpAlreadyPublished(cur sharedHelpSchedule, in HelpScheduleInput) bool {
	if !cur.Armed {
		return false
	}
	if strings.TrimSpace(cur.GitURL) != strings.TrimSpace(in.GitURL) || strings.TrimSpace(cur.GitBranch) != strings.TrimSpace(in.GitBranch) {
		return false
	}
	if strings.TrimSpace(cur.DocGitURL) != strings.TrimSpace(in.DocGitURL) || strings.TrimSpace(cur.DocGitBranch) != strings.TrimSpace(in.DocGitBranch) {
		return false
	}
	if in.WriteToken || in.WriteDocToken {
		return false
	}
	if strings.TrimSpace(in.GitToken) != "" && !cur.GitTokenSet {
		return false
	}
	if strings.TrimSpace(in.DocGitToken) != "" && !cur.DocGitTokenSet {
		return false
	}
	return true
}

// HelpKnowledgeItem is one row of the help user's library. Kind is text or
// file. Filename is empty for a text note. Bytes is zero when MaClawSrv does
// not report a size. The owner is the help user id, never the string
// maclaw-help.
type HelpKnowledgeItem struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Kind      string `json:"kind"`
	Filename  string `json:"filename"`
	Bytes     int64  `json:"bytes"`
	UpdatedAt string `json:"updated_at"`
	OwnerID   string `json:"owner_id"`
}

// HelpKnowledgeText is a finished text import. SourceID is the stored row.
type HelpKnowledgeText struct {
	SourceID string `json:"source_id"`
	Title    string `json:"title"`
	Kind     string `json:"kind"`
}

// HelpKnowledgeFile is the accepted file-import job. The browser upload hits
// POST /api/v1/knowledge/import/file, which answers 202 before the job ends.
type HelpKnowledgeFile struct {
	JobID     string `json:"job_id"`
	Filename  string `json:"filename"`
	FileCount int    `json:"file_count"`
	Status    string `json:"status"`
}

// HelpKnowledgeExtensionAllowed reports whether a browser upload may be sent.
// The check uses the ingest whitelist. Images and a missing extension are out.
func HelpKnowledgeExtensionAllowed(filename string) bool {
	ext := strings.ToLower(path.Ext(strings.TrimSpace(filename)))
	if ext == "" {
		return false
	}
	for _, allowed := range knowledge.DefaultIncludeExts {
		if ext == strings.ToLower(allowed) {
			return true
		}
	}
	return false
}

// ListHelpKnowledge reads the help user's own sources. The bearer is that
// user's exchanged token. The admin secret and the connection user are not sent.
func (s *Service) ListHelpKnowledge(ctx context.Context, hubTenantID string, user HelpUserResult) ([]HelpKnowledgeItem, error) {
	var listed struct {
		Sources []helpKnowledgeSource `json:"sources"`
	}
	if err := s.helpUserJSON(ctx, hubTenantID, user, http.MethodGet, "/api/v1/knowledge/sources", nil, &listed); err != nil {
		return nil, err
	}
	items := make([]HelpKnowledgeItem, 0, len(listed.Sources))
	for _, source := range listed.Sources {
		items = append(items, source.item())
	}
	return items, nil
}

// SaveHelpKnowledgeText writes one note as the help user.
func (s *Service) SaveHelpKnowledgeText(ctx context.Context, hubTenantID string, user HelpUserResult, title, text string) (HelpKnowledgeText, error) {
	var saved struct {
		SourceID string `json:"source_id"`
		Title    string `json:"title"`
		Kind     string `json:"kind"`
	}
	body := map[string]string{"title": title, "text": text, "kind": knowledge.SourceKindText}
	if err := s.helpUserJSON(ctx, hubTenantID, user, http.MethodPost, "/api/v1/knowledge/import/text", body, &saved); err != nil {
		return HelpKnowledgeText{}, err
	}
	return HelpKnowledgeText{SourceID: saved.SourceID, Title: saved.Title, Kind: helpKnowledgeKind(saved.Kind)}, nil
}

// ImportHelpKnowledgeFile posts one browser file to the file-import route.
// The caller has already rejected an extension outside the ingest whitelist.
func (s *Service) ImportHelpKnowledgeFile(ctx context.Context, hubTenantID string, user HelpUserResult, filename string, content []byte, title string) (HelpKnowledgeFile, error) {
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	part, err := writer.CreateFormFile("file", filename)
	if err != nil {
		return HelpKnowledgeFile{}, err
	}
	if _, err := part.Write(content); err != nil {
		return HelpKnowledgeFile{}, err
	}
	if strings.TrimSpace(title) != "" {
		if err := writer.WriteField("title", title); err != nil {
			return HelpKnowledgeFile{}, err
		}
	}
	if err := writer.Close(); err != nil {
		return HelpKnowledgeFile{}, err
	}
	var accepted struct {
		JobID     string `json:"job_id"`
		Filename  string `json:"filename"`
		FileCount int    `json:"file_count"`
		Status    string `json:"status"`
	}
	if err := s.helpUserReader(ctx, hubTenantID, user, http.MethodPost, "/api/v1/knowledge/import/file", &buf, writer.FormDataContentType(), &accepted); err != nil {
		return HelpKnowledgeFile{}, err
	}
	return HelpKnowledgeFile{JobID: accepted.JobID, Filename: accepted.Filename, FileCount: accepted.FileCount, Status: accepted.Status}, nil
}

// DeleteHelpKnowledge removes one source owned by this help user. MaClawSrv
// answers 404 when the row belongs to someone else, so a foreign id cannot
// delete another tenant's document.
func (s *Service) DeleteHelpKnowledge(ctx context.Context, hubTenantID string, user HelpUserResult, sourceID string) error {
	path := "/api/v1/knowledge/sources/" + url.PathEscape(strings.TrimSpace(sourceID))
	return s.helpUserJSON(ctx, hubTenantID, user, http.MethodDelete, path, nil, nil)
}

func (s *Service) helpUserJSON(ctx context.Context, hubTenantID string, user HelpUserResult, method, path string, body, dest any) error {
	rec, err := s.load(ctx, hubTenantID)
	if err != nil {
		return err
	}
	token, _, err := s.exchangeToken(ctx, rec, user.APIKey, user.APISecret, user.UserID)
	if err != nil {
		return err
	}
	return s.doAuth(ctx, rec, token, method, path, body, dest)
}

func (s *Service) helpUserReader(ctx context.Context, hubTenantID string, user HelpUserResult, method, path string, raw io.Reader, contentType string, dest any) error {
	rec, err := s.load(ctx, hubTenantID)
	if err != nil {
		return err
	}
	token, _, err := s.exchangeToken(ctx, rec, user.APIKey, user.APISecret, user.UserID)
	if err != nil {
		return err
	}
	return s.callReader(ctx, rec, token, "", method, path, raw, 0, contentType, dest)
}

type helpKnowledgeSource struct {
	ID           string    `json:"id"`
	Kind         string    `json:"kind"`
	Title        string    `json:"title"`
	URI          string    `json:"uri"`
	RelativePath string    `json:"relative_path"`
	UpdatedAt    time.Time `json:"updated_at"`
	OwnerID      string    `json:"owner_id"`
}

func (source helpKnowledgeSource) item() HelpKnowledgeItem {
	filename := ""
	if source.Kind != knowledge.SourceKindText {
		filename = helpKnowledgeFilename(source.RelativePath, source.URI)
	}
	updated := ""
	if !source.UpdatedAt.IsZero() {
		updated = source.UpdatedAt.UTC().Format(time.RFC3339Nano)
	}
	return HelpKnowledgeItem{
		ID:        source.ID,
		Title:     source.Title,
		Kind:      helpKnowledgeKind(source.Kind),
		Filename:  filename,
		Bytes:     0,
		UpdatedAt: updated,
		OwnerID:   source.OwnerID,
	}
}

func helpKnowledgeKind(kind string) string {
	if strings.EqualFold(strings.TrimSpace(kind), knowledge.SourceKindText) {
		return "text"
	}
	return "file"
}

func helpKnowledgeFilename(relativePath, uri string) string {
	name := path.Base(strings.TrimSpace(relativePath))
	if name == "." || name == "/" || name == "" {
		name = path.Base(strings.TrimSpace(uri))
	}
	if name == "." || name == "/" || strings.HasPrefix(name, "knowledge:") {
		return ""
	}
	return name
}
